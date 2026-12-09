//go:build linux

package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chunkKindUpdate        = 0x24
	updateStagingDirName   = "update-staging"
	stagedManifestFileName = "staged.manifest.json"
	stagedImageFileName    = "staged.img"
	updateMinBatteryPct    = 30
	maxUpdateImageBytes    = 64 * 1024 * 1024 // 64 MiB (matches PW3 boot_a/boot_b partition size)
)

// SignedUpdateManifest describes an offline SpellboundOS release package verified
// locally on the watch via Ed25519 + SHA-256 (Section 30).
type SignedUpdateManifest struct {
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	VersionCode   uint32 `json:"version_code"`
	Board         string `json:"board"`          // e.g. "sol", "helios", "selene", "luna"
	MinBootloader string `json:"min_bootloader"` // e.g. "seluna-5.28-15165501"
	ImageSHA256   string `json:"image_sha256"`
	ImageSize     int64  `json:"image_size"`
	ReleaseNotes  string `json:"release_notes,omitempty"`
	SignatureHex  string `json:"signature_hex"`
}

func (m SignedUpdateManifest) canonicalSignBytes() []byte {
	return []byte(fmt.Sprintf("spellbound-update-v%d|%s|%d|%s|%s|%s|%d",
		m.SchemaVersion,
		strings.TrimSpace(m.Version),
		m.VersionCode,
		strings.ToLower(strings.TrimSpace(m.Board)),
		strings.TrimSpace(m.MinBootloader),
		strings.ToLower(strings.TrimSpace(m.ImageSHA256)),
		m.ImageSize,
	))
}

// SignUpdateManifest signs a manifest with an Ed25519 private key for release packaging/testing.
func SignUpdateManifest(m SignedUpdateManifest, priv ed25519.PrivateKey) SignedUpdateManifest {
	sig := ed25519.Sign(priv, m.canonicalSignBytes())
	m.SignatureHex = hex.EncodeToString(sig)
	return m
}

// VerifyUpdateManifestSignature verifies the Ed25519 signature over canonical manifest fields.
func VerifyUpdateManifestSignature(m SignedUpdateManifest, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 public key length")
	}
	if m.SchemaVersion != 1 || strings.TrimSpace(m.Version) == "" || m.VersionCode == 0 ||
		strings.TrimSpace(m.Board) == "" || len(m.ImageSHA256) != 64 ||
		m.ImageSize <= 0 || m.ImageSize > maxUpdateImageBytes {
		return errors.New("malformed update manifest fields")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(m.SignatureHex))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 signature encoding")
	}
	if !ed25519.Verify(pub, m.canonicalSignBytes(), sig) {
		return errors.New("Ed25519 update manifest signature verification failed")
	}
	return nil
}

// compareBootloaderVersion compares Pixel Watch bootloader strings like "seluna-5.28-15165501".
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

// UpdateStatus summarizes offline update staging and Gate-E safety state.
type UpdateStatus struct {
	Board              string                `json:"board"`
	Bootloader         string                `json:"bootloader"`
	CurrentVersion     string                `json:"current_version"`
	CurrentVersionCode uint32                `json:"current_version_code"`
	PersistentFlashOK  bool                  `json:"persistent_flash_authorized"`
	Staged             *SignedUpdateManifest `json:"staged,omitempty"`
	StagedAt           time.Time             `json:"staged_at,omitempty"`
	Confirmed          bool                  `json:"confirmed"`
	RollbackAvailable  bool                  `json:"rollback_available"`
}

// UpdateManager validates, stages, and tracks offline signed updates without ever
// performing unauthorized persistent partition writes (Gate E safety invariant).
type UpdateManager struct {
	mu                 sync.Mutex
	rt                 *osRuntime
	stagingDir         string
	board              string
	bootloader         string
	currentVersion     string
	currentVersionCode uint32
	trustedPubKey      ed25519.PublicKey
	staged             *SignedUpdateManifest
	stagedAt           time.Time
	confirmed          bool
	rollbackAvailable  bool
}

func newUpdateManager(rt *osRuntime, stagingDir, board, bootloader, currentVer string, currentCode uint32, pub ed25519.PublicKey) *UpdateManager {
	if board == "" {
		board = "sol"
	}
	if bootloader == "" {
		bootloader = "seluna-5.28-15165501"
	}
	if currentVer == "" {
		currentVer = "0.3.0-ram"
	}
	if currentCode == 0 {
		currentCode = 30
	}
	u := &UpdateManager{
		rt:                 rt,
		stagingDir:         stagingDir,
		board:              strings.ToLower(board),
		bootloader:         bootloader,
		currentVersion:     currentVer,
		currentVersionCode: currentCode,
		trustedPubKey:      append(ed25519.PublicKey(nil), pub...),
	}
	u.loadStaged()
	return u
}

func (u *UpdateManager) loadStaged() {
	if u.stagingDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(u.stagingDir, stagedManifestFileName))
	if err != nil {
		return
	}
	var m SignedUpdateManifest
	if json.Unmarshal(raw, &m) == nil && m.SchemaVersion == 1 {
		u.staged = &m
	}
}

// StageUpdate verifies signature, board, bootloader, anti-rollback, power budget, and
// SHA-256 digest before atomically staging the offline update package.
func (u *UpdateManager) StageUpdate(manifest SignedUpdateManifest, image []byte) error {
	u.mu.Lock()
	defer u.mu.Unlock()

	if len(u.trustedPubKey) != ed25519.PublicKeySize {
		return errors.New("no trusted release Ed25519 public key configured")
	}
	if err := VerifyUpdateManifestSignature(manifest, u.trustedPubKey); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(manifest.Board), u.board) {
		return fmt.Errorf("board mismatch: package targets %q, device is %q", manifest.Board, u.board)
	}
	if !bootloaderMeetsMinimum(u.bootloader, manifest.MinBootloader) {
		return fmt.Errorf("bootloader %q does not meet minimum %q", u.bootloader, manifest.MinBootloader)
	}
	if manifest.VersionCode <= u.currentVersionCode {
		return fmt.Errorf("refusing version downgrade (%d <= current %d)", manifest.VersionCode, u.currentVersionCode)
	}
	// Power check: require >= 30% battery or active charging when battery telemetry is present.
	if u.rt != nil && u.rt.power != nil {
		bat := u.rt.power.Snapshot().Battery
		if bat.Present && !bat.Charging && bat.Capacity < updateMinBatteryPct {
			return fmt.Errorf("battery too low for update staging (%d%% < %d%%, not charging)",
				bat.Capacity, updateMinBatteryPct)
		}
	}
	if int64(len(image)) != manifest.ImageSize {
		u.cleanupStagingLocked()
		return fmt.Errorf("staged image size mismatch: got %d want %d", len(image), manifest.ImageSize)
	}
	sum := sha256.Sum256(image)
	gotHex := hex.EncodeToString(sum[:])
	if !strings.EqualFold(gotHex, manifest.ImageSHA256) {
		u.cleanupStagingLocked()
		return fmt.Errorf("staged image SHA-256 mismatch: got %s want %s", gotHex[:12], manifest.ImageSHA256[:12])
	}

	if u.stagingDir != "" {
		if err := os.MkdirAll(u.stagingDir, 0o700); err != nil {
			return err
		}
		if err := atomicWriteFile(filepath.Join(u.stagingDir, stagedImageFileName), image, 0o600); err != nil {
			u.cleanupStagingLocked()
			return err
		}
		mBytes, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			u.cleanupStagingLocked()
			return err
		}
		if err := atomicWriteFile(filepath.Join(u.stagingDir, stagedManifestFileName), mBytes, 0o600); err != nil {
			u.cleanupStagingLocked()
			return err
		}
	}
	cp := manifest
	u.staged = &cp
	u.stagedAt = time.Now().UTC()
	u.confirmed = false
	u.rollbackAvailable = true
	return nil
}

// ConfirmUpdate records explicit user confirmation after staging verification.
// Actual persistent partition flashing remains gated behind Gate E owner approval.
func (u *UpdateManager) ConfirmUpdate(userConfirmed bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !userConfirmed {
		return errors.New("explicit user confirmation required before applying update")
	}
	if u.staged == nil {
		return errors.New("no verified update staged")
	}
	u.confirmed = true
	return nil
}

// AbortAndCleanup discards any staged or incomplete update artifacts cleanly.
func (u *UpdateManager) AbortAndCleanup() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.cleanupStagingLocked()
	u.staged = nil
	u.confirmed = false
}

func (u *UpdateManager) cleanupStagingLocked() {
	if u.stagingDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(u.stagingDir, stagedImageFileName))
	_ = os.Remove(filepath.Join(u.stagingDir, stagedManifestFileName))
}

func (u *UpdateManager) Status() UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := UpdateStatus{
		Board:              u.board,
		Bootloader:         u.bootloader,
		CurrentVersion:     u.currentVersion,
		CurrentVersionCode: u.currentVersionCode,
		PersistentFlashOK:  false, // Gate E hard safety lock in RAM-boot/dev builds
		StagedAt:           u.stagedAt,
		Confirmed:          u.confirmed,
		RollbackAvailable:  u.rollbackAvailable,
	}
	if u.staged != nil {
		cp := *u.staged
		st.Staged = &cp
	}
	return st
}

func runUpdateCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.updater == nil {
		return errors.New("update manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.updater.Status()
		stagedVer := "none"
		if st.Staged != nil {
			stagedVer = fmt.Sprintf("%s (code=%d)", st.Staged.Version, st.Staged.VersionCode)
		}
		fmt.Fprintf(out, "Updater: board=%s bl=%s current=%s(%d) staged=%s confirmed=%v persistent_flash_authorized=%v\n",
			st.Board, st.Bootloader, st.CurrentVersion, st.CurrentVersionCode, stagedVer, st.Confirmed, st.PersistentFlashOK)
		return nil
	}
	switch args[0] {
	case "abort", "clean":
		rt.updater.AbortAndCleanup()
		fmt.Fprintln(out, "Cleared staged update artifacts.")
		return nil
	default:
		return errors.New("usage: update status | update abort")
	}
}
