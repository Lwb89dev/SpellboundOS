//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineSignedUpdateVerificationAndFailureInjection(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	img := bytes.Repeat([]byte{0xA5, 0x5A, 0x11, 0x22}, 1024) // 4 KiB synthetic boot payload
	sum := sha256.Sum256(img)
	sumHex := hex.EncodeToString(sum[:])

	baseManifest := SignedUpdateManifest{
		SchemaVersion: 1,
		Version:       "0.4.0",
		VersionCode:   40,
		Board:         "sol",
		MinBootloader: "seluna-5.28-15165501",
		ImageSHA256:   sumHex,
		ImageSize:     int64(len(img)),
		ReleaseNotes:  "M11 signed offline release",
	}

	psDir, blDir := makeFakeSysfsPower(t, "18", "Discharging", "0") // Low battery 18%
	rt := newOSRuntime(context.Background(), "")
	rt.power = newPowerManager(defaultOSConfig().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	staging := filepath.Join(t.TempDir(), "staging")
	rt.updater = newUpdateManager(rt, staging, "sol", "seluna-5.28-15165501", "0.3.0", 30, pub)

	// 1. Tampered signature rejected.
	badSig := SignUpdateManifest(baseManifest, priv)
	badSig.Version = "0.4.1"
	if err := rt.updater.StageUpdate(badSig, img); err == nil {
		t.Fatal("expected tampered signature to fail")
	}

	// 2. Wrong board rejected.
	wrongBoard := baseManifest
	wrongBoard.Board = "helios"
	if err := rt.updater.StageUpdate(SignUpdateManifest(wrongBoard, priv), img); err == nil {
		t.Fatal("expected wrong board to fail")
	}

	// 3. Newer min bootloader rejected.
	highBL := baseManifest
	highBL.MinBootloader = "seluna-6.00-99999999"
	if err := rt.updater.StageUpdate(SignUpdateManifest(highBL, priv), img); err == nil {
		t.Fatal("expected incompatible bootloader requirement to fail")
	}

	// 4. Anti-rollback version downgrade rejected.
	downgrade := baseManifest
	downgrade.VersionCode = 30
	if err := rt.updater.StageUpdate(SignUpdateManifest(downgrade, priv), img); err == nil {
		t.Fatal("expected version downgrade to fail")
	}

	// 5. Low battery (18% discharging) rejected.
	goodManifest := SignUpdateManifest(baseManifest, priv)
	if err := rt.updater.StageUpdate(goodManifest, img); err == nil {
		t.Fatal("expected low battery discharging check to fail")
	}

	// 6. Same 18% while charging passes power check, but corrupted image fails SHA-256 and cleans staging!
	psDirChg, blDirChg := makeFakeSysfsPower(t, "18", "Charging", "1")
	rt.power = newPowerManager(defaultOSConfig().toPowerConfig(), psDirChg, blDirChg, &fakeSuspendBackend{}, rt.logs)
	corrupt := append([]byte(nil), img...)
	corrupt[10] ^= 0xFF
	if err := rt.updater.StageUpdate(goodManifest, corrupt); err == nil {
		t.Fatal("expected corrupted image SHA-256 mismatch to fail")
	}
	if _, err := os.Stat(filepath.Join(staging, stagedImageFileName)); !os.IsNotExist(err) {
		t.Fatal("corrupted image must not remain in staging directory")
	}

	// 7. Valid signed update stages cleanly, requires explicit confirmation, and keeps persistent_flash_authorized=false.
	if err := rt.updater.StageUpdate(goodManifest, img); err != nil {
		t.Fatalf("expected valid update to stage cleanly: %v", err)
	}
	if err := rt.updater.ConfirmUpdate(false); err == nil {
		t.Fatal("unconfirmed update must be rejected")
	}
	if err := rt.updater.ConfirmUpdate(true); err != nil {
		t.Fatalf("expected confirmed update to succeed: %v", err)
	}
	st := rt.updater.Status()
	if st.Staged == nil || !st.Confirmed || st.PersistentFlashOK {
		t.Fatalf("unexpected update status: %+v", st)
	}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"update", "status"}, rt); err != nil ||
		!strings.Contains(out.String(), "persistent_flash_authorized=false") {
		t.Fatalf("unexpected update status CLI: err=%v out=%s", err, out.String())
	}
	rt.updater.AbortAndCleanup()
	if rt.updater.Status().Staged != nil {
		t.Fatal("AbortAndCleanup did not clear staged update")
	}
}
