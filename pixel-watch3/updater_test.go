//go:build linux

package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/updatesig"
)

const testBanner = "Linux version 6.6.118 (spellbound@spellboundos) (clang) #1 SMP PREEMPT"

// memTarget is a boot partition in memory. failWrites makes that many writes
// go wrong without saying so, as a worn chip does.
type memTarget struct {
	data    []byte
	corrupt int
	refuse  bool
	log     []int64
}

func (m *memTarget) Size() int64   { return int64(len(m.data)) }
func (m *memTarget) Settle() error { return nil }
func (m *memTarget) Close() error  { return nil }
func (m *memTarget) ReadAt(p []byte, off int64) (int, error) {
	return bytes.NewReader(m.data).ReadAt(p, off)
}
func (m *memTarget) WriteAt(p []byte, off int64) (int, error) {
	if m.refuse {
		return 0, errors.New("write error")
	}
	m.log = append(m.log, off)
	n := copy(m.data[off:], p)
	if m.corrupt > 0 && off > 0 {
		m.corrupt--
		m.data[off] ^= 1
	}
	return n, nil
}

type updFix struct {
	t      *testing.T
	u      *UpdateManager
	priv   ed25519.PrivateKey
	target *memTarget
	image  []byte
	packed []byte
	offer  updateOffer
	reboot chan bool
	bat    BatteryInfo
}

func newUpdFix(t *testing.T) *updFix {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	updateRestartDelay = 0
	f := &updFix{t: t, priv: priv, reboot: make(chan bool, 1), bat: BatteryInfo{Present: true, Capacity: 80}}
	f.target = &memTarget{data: make([]byte, 6<<20)}
	_, _ = rand.Read(f.target.data[:5<<20])
	copy(f.target.data, "ANDROID!")
	copy(f.target.data[(1<<20)-20:], testBanner) // across a read boundary
	f.image = make([]byte, 3<<20+777)
	_, _ = rand.Read(f.image[:1<<20])
	copy(f.image, "ANDROID!")
	f.u = newUpdateManager(nil, filepath.Join(t.TempDir(), "staging"), "sol", "seluna-5.28-15165501", "v90", 90, pub)
	f.wire(f.u)
	f.offer = f.signed(func(*updatesig.Manifest) {})
	return f
}

func (f *updFix) wire(u *UpdateManager) {
	u.openTarget = func() (bootTarget, error) { return f.target, nil }
	u.banner = func() (string, error) { return testBanner, nil }
	u.battery = func() (BatteryInfo, bool) { return f.bat, f.bat.Present }
	u.restart = func() error { f.reboot <- true; return nil }
}

func (f *updFix) signed(change func(*updatesig.Manifest)) updateOffer {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write(f.image)
	_ = w.Close()
	f.packed = z.Bytes()
	sum, packedSum := sha256.Sum256(f.image), sha256.Sum256(f.packed)
	m := updatesig.Manifest{SchemaVersion: 1, Version: "v91", VersionCode: 91, Board: "sol", MinBootloader: "seluna-5.28-15165501",
		ImageSHA256: hex.EncodeToString(sum[:]), ImageSize: int64(len(f.image))}
	change(&m)
	return updateOffer{Manifest: updatesig.Sign(m, f.priv), PackedSize: int64(len(f.packed)), PackedSHA: hex.EncodeToString(packedSum[:])}
}

func (f *updFix) send(from int64) {
	f.t.Helper()
	for off := from; off < int64(len(f.packed)); {
		end := min(off+200, int64(len(f.packed)))
		next, ok := f.u.Data(off, f.packed[off:end])
		if !ok || next != end {
			f.t.Fatalf("at %d: next %d %v", off, next, ok)
		}
		off = next
	}
}

func (f *updFix) wait(want updateState) updateReason {
	f.t.Helper()
	for i := 0; i < 500; i++ {
		f.u.mu.Lock()
		s, r := f.u.state, f.u.reason
		f.u.mu.Unlock()
		if s == want {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatalf("state %d never came", want)
	return 0
}

func (f *updFix) run() {
	f.t.Helper()
	if err := f.u.Begin(f.offer); err != nil {
		f.t.Fatal(err)
	}
	f.send(0)
	if err := f.u.Apply(); err != nil {
		f.t.Fatal(err)
	}
}

func TestUpdateIsWrittenAndVerified(t *testing.T) {
	f := newUpdFix(t)
	before := append([]byte(nil), f.target.data...)
	f.run()
	select {
	case <-f.reboot:
	case <-time.After(10 * time.Second):
		t.Fatal("no restart")
	}
	if !bytes.Equal(f.target.data[:len(f.image)], f.image) || !bytes.Equal(f.target.data[len(f.image):], before[len(f.image):]) {
		t.Fatal("the partition does not hold the image and its old tail")
	}
	// The header is wiped first and written last.
	if l := f.target.log; l[0] != 0 || l[len(l)-1] != 0 || len(l) < 4 {
		t.Fatalf("write order %v", l)
	}
	kept, _ := os.ReadFile(f.u.path(updatePreviousFile))
	if !bytes.Equal(kept, before) {
		t.Fatal("the previous system was not kept")
	}
	// The new system starts: its record is closed and the transfer removed.
	next := newUpdateManager(nil, f.u.dir, "sol", "", "v91", 91, f.u.key)
	next.AfterBoot()
	for _, name := range []string{updatePendingFile, updateImageFile, updatePackedFile, updateOfferFile} {
		if regularFile(next.path(name)) {
			t.Errorf("%s left behind", name)
		}
	}
	if !regularFile(next.path(updatePreviousFile)) {
		t.Error("the previous system was removed")
	}
}

func TestUpdateRefusals(t *testing.T) {
	f := newUpdFix(t)
	tampered := f.offer
	tampered.Manifest.Version = "v92"
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	foreign := f.offer
	foreign.Manifest = updatesig.Sign(f.offer.Manifest, stranger)
	for name, c := range map[string]struct {
		offer updateOffer
		want  updateReason
	}{
		"tampered":       {tampered, updReasonSignature},
		"another key":    {foreign, updReasonSignature},
		"another board":  {f.signed(func(m *updatesig.Manifest) { m.Board = "helios" }), updReasonBoard},
		"new bootloader": {f.signed(func(m *updatesig.Manifest) { m.MinBootloader = "seluna-6.00-99999999" }), updReasonBoard},
		"same version":   {f.signed(func(m *updatesig.Manifest) { m.VersionCode = 90 }), updReasonOlder},
		"too big":        {f.signed(func(m *updatesig.Manifest) { m.ImageSize = 65 << 20 }), updReasonSignature},
		"bar in a field": {f.signed(func(m *updatesig.Manifest) { m.Version = "v91|91" }), updReasonSignature},
	} {
		if err := f.u.Begin(c.offer); err == nil || reasonOf(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.bat.Capacity = 18
	if err := f.u.Begin(f.offer); reasonOf(err) != updReasonBattery {
		t.Errorf("low battery: %v", err)
	}
	f.bat.Charging = true
	if err := f.u.Begin(f.offer); err != nil {
		t.Errorf("low but charging: %v", err)
	}
	f.u.key = nil
	if err := f.u.Begin(f.offer); reasonOf(err) != updReasonNoKey {
		t.Errorf("no key: %v", err)
	}
	if len(f.target.log) != 0 {
		t.Fatal("something was written")
	}
}

func TestUpdateNeverWritesWhatItShouldNot(t *testing.T) {
	for name, c := range map[string]struct {
		break_ func(f *updFix)
		want   updateReason
	}{
		"damaged on the way": {func(f *updFix) { f.packed[1000] ^= 1 }, updReasonDamaged},
		"another image inside": {func(f *updFix) {
			o := f.offer
			f.image[5000] ^= 1
			again := f.signed(func(*updatesig.Manifest) {})
			o.PackedSize, o.PackedSHA = again.PackedSize, again.PackedSHA // the signature still names the first image
			f.offer = o
		}, updReasonDamaged},
		"started from memory": {func(f *updFix) {
			f.u.banner = func() (string, error) { return strings.Replace(testBanner, "#1", "#2", 1), nil }
		}, updReasonNotFlashed},
		"no partition": {func(f *updFix) {
			f.u.openTarget = func() (bootTarget, error) { return nil, errors.New("none") }
		}, updReasonNotFlashed},
	} {
		f := newUpdFix(t)
		c.break_(f)
		f.run()
		if got := f.wait(updFailed); got != c.want {
			t.Errorf("%s: reason %d, want %d", name, got, c.want)
		}
		if len(f.target.log) != 0 {
			t.Errorf("%s: the partition was written", name)
		}
		if len(f.reboot) != 0 {
			t.Errorf("%s: restarted", name)
		}
		if err := f.u.Begin(f.offer); err != nil {
			t.Errorf("%s: a new try is refused: %v", name, err)
		}
	}
}

func TestUpdatePutsTheOldSystemBack(t *testing.T) {
	f := newUpdFix(t)
	before := append([]byte(nil), f.target.data...)
	f.target.corrupt = 4 // both writes of the new image go wrong, then the chip behaves
	f.run()
	if got := f.wait(updFailed); got != updReasonRestored {
		t.Fatalf("reason %d", got)
	}
	if !bytes.Equal(f.target.data, before) {
		t.Fatal("the old system is not back")
	}
	if regularFile(f.u.path(updatePendingFile)) || len(f.reboot) != 0 {
		t.Fatal("it went on as if the update was in")
	}

	f = newUpdFix(t)
	f.target.refuse = true
	f.run()
	if got := f.wait(updFailed); got != updReasonBroken || len(f.reboot) != 0 {
		t.Fatalf("dead chip: reason %d, restarts %d", got, len(f.reboot))
	}
}

func TestUpdateTransferGoesOnAfterABreak(t *testing.T) {
	f := newUpdFix(t)
	if err := f.u.Begin(f.offer); err != nil {
		t.Fatal(err)
	}
	if next, ok := f.u.Data(0, f.packed[:1000]); !ok || next != 1000 {
		t.Fatal(next, ok)
	}
	if next, ok := f.u.Data(2000, f.packed[2000:2200]); !ok || next != 1000 { // a gap
		t.Fatal(next, ok)
	}
	if next, ok := f.u.Data(0, f.packed[:200]); !ok || next != 1000 { // a repeat
		t.Fatal(next, ok)
	}
	if next, ok := f.u.Data(1000, nil); !ok || next != 1000 { // a question
		t.Fatal(next, ok)
	}
	if f.u.Apply() == nil {
		t.Fatal("applied half an image")
	}
	again := newUpdateManager(nil, f.u.dir, "sol", "seluna-5.28-15165501", "v90", 90, f.u.key) // the watch restarted
	f.wire(again)
	f.u = again
	if err := f.u.Begin(f.offer); err != nil || f.u.received != 1000 {
		t.Fatalf("%v, %d bytes", err, f.u.received)
	}
	f.send(1000)
	if next, ok := f.u.Data(int64(len(f.packed)), []byte{1}); !ok || next != int64(len(f.packed)) {
		t.Fatal("bytes past the end were taken")
	}
	if err := f.u.Apply(); err != nil {
		t.Fatal(err)
	}
	<-f.reboot
	// Another image starts from nothing.
	f = newUpdFix(t)
	if err := f.u.Begin(f.offer); err != nil {
		t.Fatal(err)
	}
	f.send(0)
	f.image[9999] ^= 1
	if err := f.u.Begin(f.signed(func(*updatesig.Manifest) {})); err != nil || f.u.received != 0 {
		t.Fatalf("%v, %d bytes of the old one", err, f.u.received)
	}
	f.u.Cancel()
	if regularFile(f.u.path(updatePackedFile)) {
		t.Fatal("cancelled, but the file is there")
	}
}

// beginMessage is what the phone sends (UpdateLink.java).
func beginMessage(t *testing.T, o updateOffer) []byte {
	b := binary.LittleEndian.AppendUint32(nil, o.Manifest.VersionCode)
	b = binary.LittleEndian.AppendUint32(b, uint32(o.Manifest.ImageSize))
	b = binary.LittleEndian.AppendUint32(b, uint32(o.PackedSize))
	b = append(b, hexBytes(t, o.Manifest.ImageSHA256+o.PackedSHA+o.Manifest.SignatureHex)...)
	for _, s := range []string{o.Manifest.Version, o.Manifest.Board, o.Manifest.MinBootloader} {
		b = append(append(b, byte(len(s))), s...)
	}
	return b
}

func TestUpdateOverTheLink(t *testing.T) {
	f := newUpdFix(t)
	fx := newUIFixture(t, 456)
	fx.rt.updater = f.u
	bridge := &osWatchBridge{rt: fx.rt}
	ask := func(kind byte, payload []byte) controlFrame {
		return dispatchControl(bridge, controlFrame{kind: kind, seq: 7, payload: payload})
	}
	info := ask(msgUpdateQuery, nil)
	if info.kind != msgUpdateInfo || info.payload[2] != 3 || binary.LittleEndian.Uint32(info.payload[3:]) != 90 || string(info.payload[20:]) != "v90" {
		t.Fatalf("info %x", info.payload)
	}
	begin := beginMessage(t, f.offer)
	if len(begin) > maxPayload {
		t.Fatalf("the offer takes %d bytes", len(begin))
	}
	for i := 0; i < len(begin); i++ {
		if ask(msgUpdateBegin, begin[:i]).kind != msgNack {
			t.Fatalf("an offer cut at %d was read", i)
		}
	}
	if r := ask(msgUpdateBegin, begin); r.kind != msgUpdateInfo || updateState(r.payload[0]) != updReceiving {
		t.Fatalf("begin: %x", r.payload)
	}
	for off := 0; off < len(f.packed); off += 200 {
		want := byte(off / 200 % 16 / 15)
		msg := append(append(binary.LittleEndian.AppendUint32(nil, uint32(off)), want), f.packed[off:min(off+200, len(f.packed))]...)
		r := ask(msgUpdateData, msg)
		if (r.kind == 0) != (want == 0) {
			t.Fatalf("at %d: answer %#x, wanted one: %d", off, r.kind, want)
		}
	}
	r := ask(msgUpdateData, append(binary.LittleEndian.AppendUint32(nil, 0), 1))
	if r.kind != msgUpdateAck || binary.LittleEndian.Uint32(r.payload) != uint32(len(f.packed)) || r.payload[4] != 1 {
		t.Fatalf("ack %x", r.payload)
	}
	if r := ask(msgUpdateApply, nil); updateReason(r.payload[1]) != updReasonNone {
		t.Fatalf("apply: %x", r.payload)
	}
	<-f.reboot
}

// The same bytes as in the phone's self-test (SpellboundFitSelfTest.runUpdateChecks).
func TestUpdateMessagesArePinned(t *testing.T) {
	o := updateOffer{Manifest: updatesig.Manifest{SchemaVersion: 1, Version: "v91", VersionCode: 91, Board: "sol", MinBootloader: "seluna-5.28-15165501",
		ImageSHA256: strings.Repeat("a1", 32), ImageSize: 3_146_505, SignatureHex: strings.Repeat("c3", 64)},
		PackedSize: 1_050_000, PackedSHA: strings.Repeat("b2", 32)}
	msg := beginMessage(t, o)
	if crc := crc32.ChecksumIEEE(msg); crc != 0xA863CED2 {
		t.Fatalf("offer CRC %08X", crc)
	}
	if back, err := decodeUpdateBegin(msg); err != nil || back != o {
		t.Fatalf("%+v %v", back, err)
	}
	card, err := decodeCardSet(cardSetMessage(t, "Daily", "lnurlw://wallet.example/x"))
	if err != nil || card.Name != "Daily" || card.UID != boltUID || card.K1 != boltK1 || card.K2 != boltK2 {
		t.Fatalf("%+v %v", card, err)
	}
}

func TestUpdateKeyFileAndVersion(t *testing.T) {
	if _, err := updatesig.ParsePublicKey(updateKeyText); err != nil {
		t.Fatal(err)
	}
	if _, err := updatesig.ParsePublicKey("# x\nnot a key\n"); err == nil {
		t.Fatal("nonsense taken for a key")
	}
	for v, want := range map[string]uint32{"v90": 90, "v91b": 91, "dev": 0, "": 0} {
		if got := osVersionCode(v); got != want {
			t.Errorf("%q: %d", v, got)
		}
	}
}

func TestBootloaderMinimum(t *testing.T) {
	for _, c := range []struct {
		actual, minimum string
		ok              bool
	}{
		{"seluna-5.28-15165501", "seluna-5.28-15165501", true},
		{"seluna-6.08-1", "seluna-5.28-15165501", true},
		{"seluna-5.28-15165500", "seluna-5.28-15165501", false},
		{"other-9.00-1", "seluna-5.28-15165501", false},
		{"", "seluna-5.28-15165501", false},
		{"", "", true},
	} {
		if bootloaderMeetsMinimum(c.actual, c.minimum) != c.ok {
			t.Errorf("%q against %q", c.actual, c.minimum)
		}
	}
}
