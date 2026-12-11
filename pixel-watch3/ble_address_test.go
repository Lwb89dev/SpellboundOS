//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBLEAddressesAreRandomLocalAndUnicast(t *testing.T) {
	seen := map[bleAddress]bool{}
	for range 500 {
		a, err := newBLEAddress()
		if err != nil {
			t.Fatal(err)
		}
		if !a.valid() {
			t.Fatalf("%s is not a locally administered unicast address", a)
		}
		if a[0]&0x01 != 0 {
			t.Fatalf("%s has the multicast bit set", a)
		}
		seen[a] = true
	}
	if len(seen) != 500 {
		t.Fatalf("only %d distinct addresses in 500 draws", len(seen))
	}
}

func TestBLEAddressRoundTripAndControllerOrder(t *testing.T) {
	a, err := parseBLEAddress("02:53:42:57:03:01")
	if err != nil {
		t.Fatal(err)
	}
	if a.String() != "02:53:42:57:03:01" {
		t.Fatalf("String() = %s", a)
	}
	// The order that was hard-coded before this became per watch.
	if want := []byte{0x01, 0x03, 0x57, 0x42, 0x53, 0x02}; !bytes.Equal(a.controllerBytes(), want) {
		t.Fatalf("controller bytes = % x, want % x", a.controllerBytes(), want)
	}
	for _, bad := range []string{
		"", "02:53:42:57:03", "02:53:42:57:03:01:00", "zz:53:42:57:03:01", "2:53:42:57:03:01",
		"00:53:42:57:03:01", // public-looking, not locally administered
		"03:53:42:57:03:01", // multicast bit
		"02-53-42-57-03-01",
	} {
		if _, err := parseBLEAddress(bad); err == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
	if got, err := parseBLEAddress(" 0a:bc:de:f0:12:34\n"); err != nil || got.String() != "0A:BC:DE:F0:12:34" {
		t.Fatalf("lower case with whitespace: %v %v", got, err)
	}
}

func TestBLEAddressIsDrawnOnceAndKept(t *testing.T) {
	dir := t.TempDir()
	first, created, err := loadOrCreateBLEAddress(dir)
	if err != nil || !created {
		t.Fatalf("first call: %v created=%v", err, created)
	}
	again, created, err := loadOrCreateBLEAddress(dir)
	if err != nil || created || again != first {
		t.Fatalf("second call changed the address: %v -> %v (created=%v, %v)", first, again, created, err)
	}
	info, err := os.Stat(filepath.Join(dir, bleAddrFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("address file: %v %v", info, err)
	}
	// Another watch (another state directory) gets another address.
	other, _, err := loadOrCreateBLEAddress(t.TempDir())
	if err != nil || other == first {
		t.Fatalf("two watches share %s", first)
	}
}

func TestBLEAddressReplacesADamagedRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, bleAddrFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, junk := range []string{"", "not an address", "00:00:00:00:00:00", strings.Repeat("A", 4096)} {
		if err := os.WriteFile(path, []byte(junk), 0o600); err != nil {
			t.Fatal(err)
		}
		a, created, err := loadOrCreateBLEAddress(dir)
		if err != nil || !created || !a.valid() {
			t.Fatalf("junk %q: %v created=%v valid=%v", junk, err, created, a.valid())
		}
	}
}

func TestBLEAddressRotationChangesIt(t *testing.T) {
	dir := t.TempDir()
	first, _, _ := loadOrCreateBLEAddress(dir)
	next, err := rotateBLEAddress(dir)
	if err != nil || next == first {
		t.Fatalf("rotation kept %s (%v)", first, err)
	}
	if got, _, _ := loadOrCreateBLEAddress(dir); got != next {
		t.Fatalf("rotated address was not stored: %v vs %v", got, next)
	}
}
