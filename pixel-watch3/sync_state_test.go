//go:build linux

package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSyncStateApplyAllKeepsCPUDomain(t *testing.T) {
	dir := t.TempDir()
	for name, synced := range map[string]string{"gcc": "0\n", "soc:psci": "0\n", "done": "1\n"} {
		writeSysfsFile(t, filepath.Join(dir, name, "state_synced"), synced)
	}
	if got := pendingSyncState(dir); !slices.Equal(got, []string{"gcc", "soc:psci"}) {
		t.Fatalf("pending = %v", got)
	}
	if err := runPowerSyncStateCommand(io.Discard, []string{"apply", "all"}, dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"gcc": "1", "soc:psci": "0\n", "done": "1\n"} {
		raw, err := os.ReadFile(filepath.Join(dir, name, "state_synced"))
		if err != nil || string(raw) != want {
			t.Fatalf("%s = %q (%v), want %q", name, raw, err, want)
		}
	}
}

func TestSyncStateRejectsDeviceWithoutVotes(t *testing.T) {
	dir := t.TempDir()
	writeSysfsFile(t, filepath.Join(dir, "done", "state_synced"), "1\n")
	if err := runPowerSyncStateCommand(io.Discard, []string{"apply", "done"}, dir); err == nil {
		t.Fatal("applied to an already synced device")
	}
}

func writeSysfsFile(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}
