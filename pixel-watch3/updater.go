//go:build linux

package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dev.spellboundfit/watch/updatesig"
)

// Updates over Bluetooth. The phone finds a release, and on the owner's tap
// sends its signed description and the image, packed. The watch trusts neither
// the phone nor the release page, only the signature (update_key.pub): it
// checks everything itself and then writes one partition, the boot partition
// it is running from. docs/UPDATES.md has the whole path.

const (
	updateStagingDirName  = "update-staging"
	updateOfferFile       = "offer.json"
	updatePackedFile      = "image.gz"
	updateImageFile       = "image.img"
	updatePreviousFile    = "previous.img"
	updatePendingFile     = "pending.json"
	updateMinBatteryPct   = 30
	updateFreeSpaceNeeded = 256 << 20
	updateLockTTL         = 3 * time.Minute
)

//go:embed update_key.pub
var updateKeyText string

// osVersion is the name of the image, "v90", set by tools/build_image.sh.
var osVersion = "dev"

var versionCodeRE = regexp.MustCompile(`^v([0-9]{1,6})`)

// osVersionCode is the number in the image's name; 0 for a build without one.
func osVersionCode(version string) uint32 {
	m := versionCodeRE.FindStringSubmatch(version)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return uint32(n)
}

type updateState byte

const (
	updIdle updateState = iota
	updReceiving
	updChecking
	updWriting
	updRestarting
	updFailed
)

// updateReason is why an update is refused or failed. The phone has a text
// for each: the numbers are part of the protocol.
type updateReason byte

const (
	updReasonNone       updateReason = iota
	updReasonNoKey                   // this build takes no updates
	updReasonSignature               // not signed with the owner's key
	updReasonBoard                   // for another watch model, or an older bootloader
	updReasonOlder                   // not newer than what runs
	updReasonBattery                 // below 30% and not charging
	updReasonSpace                   // no room to keep the image
	updReasonDamaged                 // the file is not the signed one
	updReasonNotFlashed              // what runs was not started from the partition
	updReasonRestored                // the write failed, the old system is back
	updReasonBroken                  // the write failed and so did putting the old one back
	updReasonBusy                    // already at work
)

type updateError struct {
	reason updateReason
	err    error
}

func (e *updateError) Error() string { return e.err.Error() }

func refuse(reason updateReason, format string, args ...any) error {
	return &updateError{reason, fmt.Errorf(format, args...)}
}

func reasonOf(err error) updateReason {
	var e *updateError
	if errors.As(err, &e) {
		return e.reason
	}
	return updReasonDamaged
}

// bootloaderMeetsMinimum compares Pixel Watch bootloader strings like "seluna-5.28-15165501".
func bootloaderMeetsMinimum(actual, minimum string) bool {
	if strings.TrimSpace(minimum) == "" {
		return true
	}
	if strings.TrimSpace(actual) == "" {
		return false
	}
	parseParts := func(s string) (prefix string, major, minor, build int, ok bool) {
		parts := strings.Split(strings.TrimSpace(s), "-")
		if len(parts) < 3 {
			return "", 0, 0, 0, false
		}
		prefix = strings.ToLower(parts[0])
		ver := strings.Split(parts[1], ".")
		if len(ver) != 2 {
			return "", 0, 0, 0, false
		}
		maj, err1 := strconv.Atoi(ver[0])
		minV, err2 := strconv.Atoi(ver[1])
		bld, err3 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil || err3 != nil {
			return "", 0, 0, 0, false
		}
		return prefix, maj, minV, bld, true
	}
	ap, aMaj, aMin, aBld, okA := parseParts(actual)
	mp, mMaj, mMin, mBld, okM := parseParts(minimum)
	if !okA || !okM || ap != mp {
		return strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(minimum))
	}
	if aMaj != mMaj {
		return aMaj > mMaj
	}
	if aMin != mMin {
		return aMin > mMin
	}
	return aBld >= mBld
}

// updateOffer is one image on its way: its signed description, and the size and
// digest of the gzip file the phone sends.
type updateOffer struct {
	Manifest   updatesig.Manifest `json:"manifest"`
	PackedSize int64              `json:"packed_size"`
	PackedSHA  string             `json:"packed_sha256"`
}

// bootTarget is the partition an update is written to.
type bootTarget interface {
	io.ReaderAt
	io.WriterAt
	Size() int64
	// Settle writes everything out and forgets the cached copy, so that the
	// next read comes from the memory chip.
	Settle() error
	Close() error
}

// UpdateManager receives, checks and installs signed updates.
type UpdateManager struct {
	rt         *osRuntime
	dir        string
	board      string
	bootloader string
	version    string
	code       uint32
	key        ed25519.PublicKey

	openTarget func() (bootTarget, error)
	banner     func() (string, error) // the running kernel's version line
	restart    func() error
	battery    func() (BatteryInfo, bool)

	mu       sync.Mutex
	state    updateState
	reason   updateReason
	offer    *updateOffer
	received int64
	file     *os.File
	lock     string
	lockAt   time.Time
}

func newUpdateManager(rt *osRuntime, dir, board, bootloader, version string, code uint32, key ed25519.PublicKey) *UpdateManager {
	u := &UpdateManager{
		rt: rt, dir: dir, board: strings.ToLower(board), bootloader: bootloader,
		version: version, code: code, key: key,
		openTarget: openRunningBootPartition,
		banner: func() (string, error) {
			raw, err := os.ReadFile("/proc/version")
			return strings.TrimSpace(string(raw)), err
		},
	}
	u.battery = func() (BatteryInfo, bool) {
		if rt == nil || rt.power == nil {
			return BatteryInfo{}, false
		}
		bat := rt.power.Snapshot().Battery
		return bat, bat.Present
	}
	return u
}

// updateKey is the owner's public key built into the image, nil if none.
func updateKey(logs *RingLog) ed25519.PublicKey {
	key, err := updatesig.ParsePublicKey(updateKeyText)
	if err != nil && logs != nil {
		logs.Log("err", "update", "%v", err)
	}
	return key
}

// updateBoard is the model this watch is, "" if it cannot tell.
func updateBoard() string {
	raw, err := os.ReadFile("/proc/device-tree/model")
	if err != nil {
		return ""
	}
	board, _ := classifyPixelWatchBoard(strings.TrimRight(string(raw), "\x00"), nil)
	return board
}

func (u *UpdateManager) logf(level, format string, args ...any) {
	if u.rt != nil && u.rt.logs != nil {
		u.rt.logs.Log(level, "update", format, args...)
	}
}

func (u *UpdateManager) path(name string) string { return filepath.Join(u.dir, name) }

func (u *UpdateManager) powerOK() bool {
	bat, known := u.battery()
	return !known || bat.Charging || bat.Capacity >= updateMinBatteryPct
}

// check applies the owner's signature and every rule that does not need the
// image itself.
func (u *UpdateManager) check(m updatesig.Manifest) error {
	if len(u.key) != ed25519.PublicKeySize {
		return refuse(updReasonNoKey, "this build has no update key")
	}
	if err := updatesig.Verify(m, u.key); err != nil {
		return refuse(updReasonSignature, "%w", err)
	}
	if u.board == "" || !strings.EqualFold(strings.TrimSpace(m.Board), u.board) {
		return refuse(updReasonBoard, "the image is for board %q, this is %q", m.Board, u.board)
	}
	if !bootloaderMeetsMinimum(u.bootloader, m.MinBootloader) {
		return refuse(updReasonBoard, "bootloader %q is older than %q", u.bootloader, m.MinBootloader)
	}
	if m.VersionCode <= u.code {
		return refuse(updReasonOlder, "version %d is not newer than %d", m.VersionCode, u.code)
	}
	if !u.powerOK() {
		return refuse(updReasonBattery, "battery below %d%% and not charging", updateMinBatteryPct)
	}
	return nil
}

// Begin accepts an offer. The same one offered again goes on from where it
// stopped, also after a restart of the watch.
func (u *UpdateManager) Begin(offer updateOffer) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busyLocked() {
		return refuse(updReasonBusy, "an update is being installed")
	}
	if err := u.check(offer.Manifest); err != nil {
		return err
	}
	if offer.PackedSize <= 0 || offer.PackedSize > updatesig.MaxImageBytes+1<<20 || len(offer.PackedSHA) != 64 {
		return refuse(updReasonDamaged, "bad packed size or digest")
	}
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return refuse(updReasonSpace, "%w", err)
	}
	u.closeFileLocked()
	var old updateOffer
	raw, err := os.ReadFile(u.path(updateOfferFile))
	same := err == nil && json.Unmarshal(raw, &old) == nil && old == offer
	if !same {
		u.cleanLocked()
		var fs syscall.Statfs_t
		if syscall.Statfs(u.dir, &fs) == nil && uint64(fs.Bavail)*uint64(fs.Bsize) < updateFreeSpaceNeeded {
			return refuse(updReasonSpace, "less than %d MiB free", updateFreeSpaceNeeded>>20)
		}
		raw, err := json.Marshal(offer)
		if err == nil {
			err = atomicWriteFile(u.path(updateOfferFile), raw, 0o600)
		}
		if err != nil {
			return refuse(updReasonSpace, "%w", err)
		}
	}
	f, err := os.OpenFile(u.path(updatePackedFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return refuse(updReasonSpace, "%w", err)
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err == nil && size > offer.PackedSize {
		size, err = 0, f.Truncate(0)
	}
	if err != nil {
		f.Close()
		return refuse(updReasonSpace, "%w", err)
	}
	u.file, u.received, u.offer = f, size, &offer
	u.state, u.reason = updReceiving, updReasonNone
	u.holdLocked()
	u.logf("notice", "receiving %s: %d of %d bytes there", offer.Manifest.Version, size, offer.PackedSize)
	return nil
}

// Data stores a piece at its place and returns what is expected next. A piece
// that does not continue the file changes nothing: the answer says where to go
// on, so a lost piece only costs the ones after it.
func (u *UpdateManager) Data(offset int64, data []byte) (next int64, ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state != updReceiving || u.file == nil {
		return u.received, false
	}
	if offset == u.received && len(data) > 0 && offset+int64(len(data)) <= u.offer.PackedSize {
		if _, err := u.file.WriteAt(data, offset); err != nil {
			u.failLocked(refuse(updReasonSpace, "%w", err))
			return u.received, false
		}
		u.received += int64(len(data))
	}
	if time.Since(u.lockAt) > updateLockTTL/3 {
		u.holdLocked()
	}
	return u.received, true
}

// Cancel forgets a transfer. What is being written is not stopped.
func (u *UpdateManager) Cancel() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busyLocked() {
		return
	}
	u.closeFileLocked()
	u.cleanLocked()
	u.releaseLocked()
	u.offer, u.received, u.state, u.reason = nil, 0, updIdle, updReasonNone
}

func (u *UpdateManager) busyLocked() bool {
	return u.state == updChecking || u.state == updWriting || u.state == updRestarting
}

func (u *UpdateManager) holdLocked() {
	if u.rt == nil || u.rt.power == nil {
		return
	}
	old := u.lock
	u.lock, u.lockAt = u.rt.power.AcquireWakeLock("update", "receiving or installing an update", updateLockTTL), time.Now()
	if old != "" {
		u.rt.power.ReleaseWakeLock(old)
	}
}

func (u *UpdateManager) releaseLocked() {
	if u.lock != "" && u.rt != nil && u.rt.power != nil {
		u.rt.power.ReleaseWakeLock(u.lock)
	}
	u.lock = ""
}

func (u *UpdateManager) closeFileLocked() {
	if u.file != nil {
		_ = u.file.Close()
		u.file = nil
	}
}

// cleanLocked removes a transfer; the previous system is kept.
func (u *UpdateManager) cleanLocked() {
	for _, name := range []string{updateOfferFile, updatePackedFile, updateImageFile} {
		_ = os.Remove(u.path(name))
	}
}

func (u *UpdateManager) failLocked(err error) {
	u.state, u.reason = updFailed, reasonOf(err)
	u.closeFileLocked()
	u.releaseLocked()
	u.logf("err", "update stopped: %v", err)
}

func (u *UpdateManager) setState(s updateState) {
	u.mu.Lock()
	u.state = s
	u.holdLocked()
	u.mu.Unlock()
}

// Apply installs the received image. It answers at once; the state tells how
// it goes, and the watch restarts at the end.
func (u *UpdateManager) Apply() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busyLocked() {
		return nil
	}
	if u.state != updReceiving || u.offer == nil || u.received != u.offer.PackedSize {
		return refuse(updReasonDamaged, "the image is not complete")
	}
	if err := u.check(u.offer.Manifest); err != nil {
		return err
	}
	if err := u.file.Sync(); err != nil {
		u.failLocked(refuse(updReasonSpace, "%w", err))
		return refuse(updReasonSpace, "%w", err)
	}
	u.closeFileLocked()
	u.state = updChecking
	u.holdLocked()
	offer := *u.offer
	go func() {
		err := u.install(offer)
		if err != nil {
			u.mu.Lock()
			u.failLocked(err)
			if u.reason == updReasonDamaged {
				u.cleanLocked() // going on from a bad file would never end
			}
			u.mu.Unlock()
			u.tell("update.failed", true)
			return
		}
		u.setState(updRestarting)
		time.Sleep(updateRestartDelay) // the phone reads the state once more
		if u.restart != nil {
			if err := u.restart(); err != nil {
				u.logf("err", "restart: %v", err)
			}
		}
	}()
	return nil
}

var updateRestartDelay = 3 * time.Second

func (u *UpdateManager) tell(key string, danger bool) {
	if u.rt == nil || u.rt.ui == nil {
		return
	}
	if u.rt.power != nil {
		u.rt.power.NotifyActivity("update")
	}
	u.rt.ui.with(func() { u.rt.ui.toastLocked(tr(u.rt.ui.langLocked(), key), danger) })
}

// unpack checks the packed file, unpacks it and checks the image: from here on
// it is the one the owner signed.
func (u *UpdateManager) unpack(offer updateOffer) error {
	packed, err := os.Open(u.path(updatePackedFile))
	if err != nil {
		return refuse(updReasonDamaged, "%w", err)
	}
	defer packed.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, packed); err != nil {
		return refuse(updReasonDamaged, "%w", err)
	}
	if !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), offer.PackedSHA) {
		return refuse(updReasonDamaged, "the packed file is damaged")
	}
	if _, err := packed.Seek(0, io.SeekStart); err != nil {
		return refuse(updReasonDamaged, "%w", err)
	}
	zr, err := gzip.NewReader(packed)
	if err != nil {
		return refuse(updReasonDamaged, "%w", err)
	}
	out, err := os.OpenFile(u.path(updateImageFile), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return refuse(updReasonSpace, "%w", err)
	}
	sum.Reset()
	n, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(zr, offer.Manifest.ImageSize+1))
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return refuse(updReasonDamaged, "unpack: %w", err)
	}
	if n != offer.Manifest.ImageSize || !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), offer.Manifest.ImageSHA256) {
		return refuse(updReasonDamaged, "the image is not the signed one (%d bytes)", n)
	}
	return nil
}

// keepPrevious copies the partition to a file and makes sure that it holds the
// very system that is running. After a start from memory (fastboot boot), or
// on a watch whose partition is still the stock one, it does not, and nothing
// is written.
func (u *UpdateManager) keepPrevious(target bootTarget) (string, error) {
	banner, err := u.banner()
	if err != nil || len(banner) < 40 {
		return "", refuse(updReasonNotFlashed, "the running kernel has no version line: %v", err)
	}
	out, err := os.OpenFile(u.path(updatePreviousFile), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", refuse(updReasonSpace, "%w", err)
	}
	sum := sha256.New()
	find := &finder{want: []byte(banner)}
	_, err = io.Copy(io.MultiWriter(out, sum, find), io.NewSectionReader(target, 0, target.Size()))
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return "", refuse(updReasonSpace, "keeping the old system: %w", err)
	}
	if !find.found {
		return "", refuse(updReasonNotFlashed, "the boot partition does not hold the running system")
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// finder looks for some bytes in a stream.
type finder struct {
	want, tail []byte
	found      bool
}

func (f *finder) Write(p []byte) (int, error) {
	if !f.found {
		f.tail = append(f.tail, p...)
		f.found = bytes.Contains(f.tail, f.want)
		if keep := len(f.want) - 1; len(f.tail) > keep {
			f.tail = append(f.tail[:0], f.tail[len(f.tail)-keep:]...)
		}
	}
	return len(p), nil
}

// writeImage writes a file to the start of the partition and reads it back.
// The first block goes last: a write cut short leaves a partition without a
// header, which the bootloader does not start, instead of half a system.
func writeImage(target bootTarget, path string, size int64, want string) error {
	const head = 4096
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	if size < head || size > target.Size() {
		return fmt.Errorf("image of %d bytes for a partition of %d", size, target.Size())
	}
	if _, err := target.WriteAt(make([]byte, head), 0); err != nil {
		return err
	}
	if err := target.Settle(); err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	for off := int64(head); off < size; {
		n, err := in.ReadAt(buf[:min(int64(len(buf)), size-off)], off)
		if n == 0 {
			return fmt.Errorf("read image at %d: %w", off, err)
		}
		if _, err := target.WriteAt(buf[:n], off); err != nil {
			return err
		}
		off += int64(n)
	}
	if err := target.Settle(); err != nil {
		return err
	}
	if _, err := in.ReadAt(buf[:head], 0); err != nil {
		return err
	}
	if _, err := target.WriteAt(buf[:head], 0); err != nil {
		return err
	}
	if err := target.Settle(); err != nil {
		return err
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, io.NewSectionReader(target, 0, size)); err != nil {
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); !strings.EqualFold(got, want) {
		return fmt.Errorf("read back %s, want %s", got[:12], want[:12])
	}
	return nil
}

func (u *UpdateManager) install(offer updateOffer) error {
	if err := u.unpack(offer); err != nil {
		return err
	}
	target, err := u.openTarget()
	if err != nil {
		return refuse(updReasonNotFlashed, "%w", err)
	}
	defer target.Close()
	if offer.Manifest.ImageSize > target.Size() {
		return refuse(updReasonBoard, "the image does not fit the partition")
	}
	oldSum, err := u.keepPrevious(target)
	if err != nil {
		return err
	}
	if !u.powerOK() {
		return refuse(updReasonBattery, "battery below %d%% and not charging", updateMinBatteryPct)
	}
	pending, _ := json.Marshal(map[string]any{"from": u.version, "to": offer.Manifest.Version, "code": offer.Manifest.VersionCode})
	if err := atomicWriteFile(u.path(updatePendingFile), pending, 0o600); err != nil {
		return refuse(updReasonSpace, "%w", err)
	}
	u.setState(updWriting)
	u.tell("update.installing", false)
	u.logf("notice", "writing %s over %s", offer.Manifest.Version, u.version)
	for try := 1; try <= 2; try++ {
		if err = writeImage(target, u.path(updateImageFile), offer.Manifest.ImageSize, offer.Manifest.ImageSHA256); err == nil {
			u.logf("notice", "%s written and read back: restarting", offer.Manifest.Version)
			return nil
		}
		u.logf("err", "write %d: %v", try, err)
	}
	for try := 1; try <= 3; try++ {
		back := writeImage(target, u.path(updatePreviousFile), target.Size(), oldSum)
		if back == nil {
			_ = os.Remove(u.path(updatePendingFile))
			return refuse(updReasonRestored, "the write failed (%w), the old system is back in place", err)
		}
		u.logf("err", "putting the old system back, try %d: %v", try, back)
	}
	return refuse(updReasonBroken, "the boot partition is damaged: do not restart, write it over USB: %w", err)
}

// awaitWrite holds a restart or power-off back while the partition is written:
// it takes a few seconds, and cut short it would leave no system.
func (u *UpdateManager) awaitWrite(limit time.Duration) {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		u.mu.Lock()
		writing := u.state == updWriting
		u.mu.Unlock()
		if !writing {
			return
		}
	}
}

// AfterBoot closes the story of an update once the new system runs.
func (u *UpdateManager) AfterBoot() {
	u.mu.Lock()
	defer u.mu.Unlock()
	raw, err := os.ReadFile(u.path(updatePendingFile))
	if err != nil {
		return
	}
	var p struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.To == u.version {
		u.logf("notice", "updated from %s to %s", p.From, p.To)
	} else {
		u.logf("warn", "an update to %s was written, but %s is running", p.To, u.version)
	}
	u.cleanLocked()
	_ = os.Remove(u.path(updatePendingFile))
}

// ---- the running boot partition ----------------------------------------------

type partitionTarget struct {
	*os.File
	size int64
}

func (p *partitionTarget) Size() int64 { return p.size }

func (p *partitionTarget) Settle() error {
	if err := p.Sync(); err != nil {
		return err
	}
	const blkFlushBuffers = 0x1261 // BLKFLSBUF
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, p.Fd(), blkFlushBuffers, 0); errno != 0 {
		return fmt.Errorf("flush %s: %w", p.Name(), errno)
	}
	return nil
}

// openRunningBootPartition opens boot_a or boot_b, whichever the watch started
// from. No other partition can be opened for writing.
func openRunningBootPartition() (bootTarget, error) {
	slot := activeSlotSuffix()
	if slot != "_a" && slot != "_b" {
		return nil, fmt.Errorf("odd boot slot %q", slot)
	}
	dev := findBlockDeviceByPartname("boot" + slot)
	if dev == "" {
		return nil, fmt.Errorf("partition boot%s not found", slot)
	}
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err == nil && (size < 1<<20 || size > updatesig.MaxImageBytes) {
		err = fmt.Errorf("boot%s has %d bytes", slot, size)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &partitionTarget{f, size}, nil
}

// ---- messages ------------------------------------------------------------------

const (
	msgUpdateQuery  = 0x72 // phone to watch, empty: what runs, and how an update is going
	msgUpdateInfo   = 0x73 // the answer to query, begin, apply and cancel
	msgUpdateBegin  = 0x74
	msgUpdateData   = 0x75 // u32 offset, u8 1 if an answer is wanted, data
	msgUpdateAck    = 0x76 // u32 what comes next, u8 0 if the transfer is over
	msgUpdateApply  = 0x77
	msgUpdateCancel = 0x78
)

type watchUpdateSink interface {
	updateMessage(kind byte, payload []byte) (reply byte, out []byte)
}

// decodeUpdateBegin: u32 version code, u32 image size, u32 packed size, image
// SHA-256 (32), packed SHA-256 (32), signature (64), then version, board and
// minimum bootloader, each with its length in front (u8).
func decodeUpdateBegin(b []byte) (updateOffer, error) {
	var o updateOffer
	if len(b) < 140 {
		return o, errors.New("update offer too short")
	}
	o.Manifest = updatesig.Manifest{
		SchemaVersion: 1,
		VersionCode:   binary.LittleEndian.Uint32(b),
		ImageSize:     int64(binary.LittleEndian.Uint32(b[4:])),
		ImageSHA256:   hex.EncodeToString(b[12:44]),
		SignatureHex:  hex.EncodeToString(b[76:140]),
	}
	o.PackedSize = int64(binary.LittleEndian.Uint32(b[8:]))
	o.PackedSHA = hex.EncodeToString(b[44:76])
	rest, ok := b[140:], true
	for _, field := range []*string{&o.Manifest.Version, &o.Manifest.Board, &o.Manifest.MinBootloader} {
		if *field, rest, ok = takeShort(rest); !ok {
			return o, errors.New("malformed update offer")
		}
	}
	if len(rest) != 0 {
		return o, errors.New("malformed update offer")
	}
	return o, nil
}

// info: u8 state, u8 reason, u8 flags (1: takes updates, 2: enough power), u32
// running version code, u32 offered one, u32 received, u32 packed size, then
// the running version's name with its length in front.
func (u *UpdateManager) info(refused error) []byte {
	u.mu.Lock()
	defer u.mu.Unlock()
	reason := u.reason
	if refused != nil {
		reason = reasonOf(refused)
	}
	var flags byte
	if len(u.key) == ed25519.PublicKeySize && u.board != "" {
		flags |= 1
	}
	if u.powerOK() {
		flags |= 2
	}
	var offered, packed uint32
	if u.offer != nil {
		offered, packed = u.offer.Manifest.VersionCode, uint32(u.offer.PackedSize)
	}
	out := []byte{byte(u.state), byte(reason), flags}
	for _, v := range []uint32{u.code, offered, uint32(u.received), packed} {
		out = binary.LittleEndian.AppendUint32(out, v)
	}
	name := truncateUTF8(u.version, 32)
	return append(append(out, byte(len(name))), name...)
}

// handle answers one message; a zero kind is no answer at all.
func (u *UpdateManager) handle(kind byte, payload []byte) (byte, []byte) {
	var refused error
	switch kind {
	case msgUpdateData:
		if len(payload) < 5 {
			return msgNack, nil
		}
		next, ok := u.Data(int64(binary.LittleEndian.Uint32(payload)), payload[5:])
		if payload[4] == 0 {
			return 0, nil
		}
		out := binary.LittleEndian.AppendUint32(nil, uint32(next))
		if ok {
			return msgUpdateAck, append(out, 1)
		}
		return msgUpdateAck, append(out, 0)
	case msgUpdateBegin:
		offer, err := decodeUpdateBegin(payload)
		if err != nil {
			return msgNack, nil
		}
		refused = u.Begin(offer)
	case msgUpdateApply:
		refused = u.Apply()
	case msgUpdateCancel:
		u.Cancel()
	}
	if refused != nil {
		u.logf("warn", "refused: %v", refused)
	}
	return msgUpdateInfo, u.info(refused)
}

func (b *osWatchBridge) updateMessage(kind byte, payload []byte) (byte, []byte) {
	b.rt.touchLink()
	if b.rt == nil || b.rt.updater == nil {
		return msgNack, nil
	}
	return b.rt.updater.handle(kind, payload)
}

func runUpdateCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.updater == nil {
		return errors.New("update manager unavailable")
	}
	u := rt.updater
	switch {
	case len(args) == 0 || (len(args) == 1 && args[0] == "status"):
		u.mu.Lock()
		defer u.mu.Unlock()
		offered := "none"
		if u.offer != nil {
			offered = fmt.Sprintf("%s, %d of %d bytes", u.offer.Manifest.Version, u.received, u.offer.PackedSize)
		}
		fmt.Fprintf(out, "Running %s (%d) on board %q. Update key: %v. State %d, reason %d. Offered: %s. Previous system kept: %v\n",
			u.version, u.code, u.board, len(u.key) == ed25519.PublicKeySize, u.state, u.reason, offered, regularFile(u.path(updatePreviousFile)))
		return nil
	case len(args) == 1 && args[0] == "abort":
		u.Cancel()
		fmt.Fprintln(out, "Transfer forgotten.")
		return nil
	}
	return errors.New("usage: update status | abort")
}

func regularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}
