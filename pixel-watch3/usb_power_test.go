//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAttr(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUSBRoleFollowsCable(t *testing.T) {
	supply, mode := t.TempDir(), filepath.Join(t.TempDir(), "mode")
	online := filepath.Join(supply, "usb", "online")
	writeAttr(t, filepath.Join(supply, "usb", "type"), "USB")
	writeAttr(t, online, "1")
	writeAttr(t, mode, "peripheral")
	s := &usbRoleSwitch{supplyDir: supply, modePath: mode}
	step := func(want string) {
		t.Helper()
		got, err := s.step()
		if err != nil || got != want {
			t.Fatalf("step = %q, %v; want %q", got, err, want)
		}
	}

	step("") // on the cradle, already peripheral
	writeAttr(t, online, "0")
	step("") // one offline reading is not enough
	step("none")
	step("") // already none
	writeAttr(t, online, "1")
	step("peripheral")
}

func TestUSBRoleUntouchedWithoutChargerSupply(t *testing.T) {
	supply, mode := t.TempDir(), filepath.Join(t.TempDir(), "mode")
	writeAttr(t, filepath.Join(supply, "battery", "type"), "Battery")
	writeAttr(t, mode, "peripheral")
	s := &usbRoleSwitch{supplyDir: supply, modePath: mode}
	for range 3 {
		if got, err := s.step(); got != "" || err != nil {
			t.Fatalf("step = %q, %v", got, err)
		}
	}
	if got := readTrim(mode); got != "peripheral" {
		t.Fatalf("mode %q", got)
	}
}

func TestSetCPUGovernor(t *testing.T) {
	dir := t.TempDir()
	if err := setCPUGovernor(dir, "schedutil"); err == nil {
		t.Fatal("no policy should be an error")
	}
	gov := filepath.Join(dir, "policy0", "scaling_governor")
	writeAttr(t, gov, "performance")
	if err := setCPUGovernor(dir, "schedutil"); err != nil {
		t.Fatal(err)
	}
	if got := readTrim(gov); got != "schedutil" {
		t.Fatalf("governor %q", got)
	}
}

func TestReleaseUARTForSuspend(t *testing.T) {
	dir := t.TempDir()
	control := filepath.Join(dir, "control")
	writeAttr(t, control, "on")
	writeAttr(t, filepath.Join(dir, "runtime_status"), "suspended")
	restore := releaseUARTForSuspend(dir, time.Second)
	if got := readTrim(control); got != "auto" {
		t.Fatalf("during sleep control=%q", got)
	}
	restore()
	if got := readTrim(control); got != "on" {
		t.Fatalf("after resume control=%q", got)
	}
}

func TestReleaseUARTLeavesUnpinnedPortAlone(t *testing.T) {
	dir := t.TempDir()
	control := filepath.Join(dir, "control")
	writeAttr(t, control, "auto")
	releaseUARTForSuspend(dir, time.Second)()
	if got := readTrim(control); got != "auto" {
		t.Fatalf("control=%q", got)
	}
}

func TestEnableBluetoothHostWake(t *testing.T) {
	dir := t.TempDir()
	lpm := filepath.Join(dir, "lpm")
	if err := enableBluetoothHostWake(dir, lpm); err != nil {
		t.Fatal(err)
	}
	if readTrim(filepath.Join(dir, "control")) != "on" || readTrim(lpm) != "1" {
		t.Fatal("driver not pinned or LPM not enabled")
	}
}
