//go:build linux

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Persistent state on the userdata partition (owner approval, 2026-12-10).
//
// The host formats userdata once as ext4 with the label below. Init only
// mounts it: if the partition is not ext4 or carries another label (for
// example Wear OS's f2fs userdata), it is left alone and state stays in RAM.
// Init never formats anything.
const (
	userdataPartName    = "userdata"
	userdataLabel       = "spellbound-data"
	userdataWaitTimeout = 15 * time.Second
	blePSKFile          = "ble/psk"
)

var userdataMounted bool

// ext4Label reads the volume label from an ext4 superblock (1024 bytes in,
// magic 0xEF53 at +56, label at +120).
func ext4Label(r io.ReaderAt) (string, error) {
	sb := make([]byte, 1024)
	if _, err := r.ReadAt(sb, 1024); err != nil {
		return "", err
	}
	if sb[56] != 0x53 || sb[57] != 0xEF {
		return "", errors.New("not an ext2/3/4 filesystem")
	}
	return string(bytes.TrimRight(sb[120:136], "\x00")), nil
}

// mountUserdataState loads the eMMC driver early, waits for the userdata
// partition and mounts it on the state directory when it carries the
// SpellboundOS label.
func mountUserdataState(mountPoint string, logf func(string, ...any)) error {
	loaded, failed := loadVendorTargetsWithParams("/lib/modules", []string{"rtc-pm8xxx.ko", "cqhci.ko", "sdhci-msm.ko"}, nil, func(msg string) {
		logf("module: %s", msg)
	})
	logf("eMMC/RTC modules loaded=%d failed=%d", loaded, failed)
	var dev string
	for deadline := time.Now().Add(userdataWaitTimeout); ; time.Sleep(200 * time.Millisecond) {
		if dev = findBlockDeviceByPartname(userdataPartName); dev != "" || time.Now().After(deadline) {
			break
		}
	}
	if dev == "" {
		return errors.New("userdata partition not found")
	}
	f, err := os.Open(dev)
	if err != nil {
		return err
	}
	label, err := ext4Label(f)
	f.Close()
	if err != nil {
		return fmt.Errorf("%s: %w; leaving it untouched", dev, err)
	}
	if label != userdataLabel {
		return fmt.Errorf("%s: ext4 label %q is not %q; leaving it untouched", dev, label, userdataLabel)
	}
	if err := os.MkdirAll(mountPoint, 0o700); err != nil {
		return err
	}
	flags := uintptr(syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC | syscall.MS_NOATIME)
	if err := syscall.Mount(dev, mountPoint, "ext4", flags, "errors=remount-ro"); err != nil {
		return fmt.Errorf("mount %s on %s: %w", dev, mountPoint, err)
	}
	userdataMounted = true
	logf("mounted %s (%s) on %s", dev, userdataLabel, mountPoint)
	return nil
}

// loadOrCreateBLEPSK returns the stored 32-byte pairing key, creating it
// (mode 0600) on first use.
func loadOrCreateBLEPSK(stateDir string) ([]byte, bool, error) {
	path := filepath.Join(stateDir, blePSKFile)
	if raw, err := os.ReadFile(path); err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != vaultKey {
			return nil, false, fmt.Errorf("%s is corrupt", path)
		}
		return key, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	key, err := writeNewBLEPSK(path)
	if err != nil {
		return nil, false, err
	}
	return key, true, nil
}

// rotateBLEPSK replaces the stored pairing key with a fresh random one.
func rotateBLEPSK(stateDir string) ([]byte, error) {
	return writeNewBLEPSK(filepath.Join(stateDir, blePSKFile))
}

// writeNewBLEPSK writes a fresh random key atomically (0600, fsync'd).
func writeNewBLEPSK(path string) ([]byte, error) {
	key := make([]byte, vaultKey)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := writeBLEPSK(path, key); err != nil {
		return nil, err
	}
	return key, nil
}

// storeBLEPSK keeps a key made by pairing a phone, replacing the old one.
func storeBLEPSK(stateDir string, key []byte) error {
	if len(key) != vaultKey {
		return errors.New("pairing key must be 32 bytes")
	}
	return writeBLEPSK(filepath.Join(stateDir, blePSKFile), key)
}

// writeBLEPSK writes key to path atomically: temp file, fsync, rename, fsync of
// the directory.
func writeBLEPSK(path string, key []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(hex.EncodeToString(key) + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
