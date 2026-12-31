//go:build linux

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testBTPower(t *testing.T) (*btPower, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "rfkill", "rfkill0")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"type": "bluetooth\n", "state": "1\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &btPower{rfkill: filepath.Join(root, "rfkill"), stateDir: filepath.Join(root, "state")}, filepath.Join(dir, "state")
}

func TestBluetoothOffLastsOneBoot(t *testing.T) {
	b, state := testBTPower(t)
	if skip, err := b.skipBoot(); skip || err != nil || readTrim(state) != "1" {
		t.Fatalf("no request: skip=%v err=%v state=%s", skip, err, readTrim(state))
	}
	if err := runPowerBluetoothCommand(io.Discard, []string{"off-once"}, b, false); err == nil {
		t.Fatal("accepted without userdata")
	}
	var out strings.Builder
	if err := runPowerBluetoothCommand(&out, []string{"off-once"}, b, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "power on") || !strings.Contains(out.String(), "next boot runs without") {
		t.Fatalf("status %q", out.String())
	}
	if skip, err := b.skipBoot(); !skip || err != nil || readTrim(state) != "0" || !b.off.Load() {
		t.Fatalf("requested: skip=%v err=%v state=%s", skip, err, readTrim(state))
	}
	next := &btPower{rfkill: b.rfkill, stateDir: b.stateDir}
	if skip, _ := next.skipBoot(); skip {
		t.Fatal("Bluetooth stayed off for a second boot")
	}
}

func TestBluetoothOffCancel(t *testing.T) {
	b, _ := testBTPower(t)
	for _, verb := range []string{"off-once", "cancel", "cancel"} {
		if err := runPowerBluetoothCommand(io.Discard, []string{verb}, b, true); err != nil {
			t.Fatal(verb, err)
		}
	}
	if skip, _ := b.skipBoot(); skip {
		t.Fatal("cancelled request still used")
	}
	if runPowerBluetoothCommand(io.Discard, []string{"off"}, b, true) == nil {
		t.Fatal("unknown verb accepted")
	}
}
