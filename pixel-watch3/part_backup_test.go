//go:build linux

package main

import "testing"

func TestPartBackupRejectsBadInput(t *testing.T) {
	for _, args := range [][]string{
		{"../boot_b", "0", "16"},
		{"boot_b", "-1", "16"},
		{"boot_b", "0", "0"},
		{"boot_b", "0", "134217728"},
		{"boot_b"},
	} {
		if err := runDiagPartDump(new(discardWriter), args); err == nil {
			t.Errorf("%v: expected error", args)
		}
	}
	if _, _, err := openPartitionRO("BOOT B"); err == nil {
		t.Error("invalid partition name accepted")
	}
}
