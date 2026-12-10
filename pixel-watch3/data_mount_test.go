//go:build linux

package main

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeExt4(label string) *bytes.Reader {
	img := make([]byte, 4096)
	img[1024+56], img[1024+57] = 0x53, 0xEF
	copy(img[1024+120:], label)
	return bytes.NewReader(img)
}

func TestExt4Label(t *testing.T) {
	got, err := ext4Label(fakeExt4(userdataLabel))
	if err != nil || got != userdataLabel {
		t.Fatalf("label=%q err=%v", got, err)
	}
	if got, _ := ext4Label(fakeExt4("")); got != "" {
		t.Fatalf("empty label read as %q", got)
	}
	if _, err := ext4Label(bytes.NewReader(make([]byte, 4096))); err == nil {
		t.Fatal("non-ext4 superblock accepted")
	}
}

func TestLoadOrCreateBLEPSKPersists(t *testing.T) {
	dir := t.TempDir()
	k1, created, err := loadOrCreateBLEPSK(dir)
	if err != nil || !created || len(k1) != vaultKey {
		t.Fatalf("create: %v created=%v len=%d", err, created, len(k1))
	}
	st, err := os.Stat(filepath.Join(dir, blePSKFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("psk file mode %v err %v", st.Mode().Perm(), err)
	}
	k2, created, err := loadOrCreateBLEPSK(dir)
	if err != nil || created || hex.EncodeToString(k1) != hex.EncodeToString(k2) {
		t.Fatalf("reload changed key: err=%v created=%v", err, created)
	}
	k3, err := rotateBLEPSK(dir)
	if err != nil || hex.EncodeToString(k3) == hex.EncodeToString(k1) {
		t.Fatalf("rotate kept the old key: %v", err)
	}
	k4, _, err := loadOrCreateBLEPSK(dir)
	if err != nil || hex.EncodeToString(k4) != hex.EncodeToString(k3) {
		t.Fatalf("rotated key not persisted: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, blePSKFile), []byte("zz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadOrCreateBLEPSK(dir); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("corrupt key accepted: %v", err)
	}
}
