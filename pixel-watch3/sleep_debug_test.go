//go:build linux

package main

import (
	"path/filepath"
	"testing"
)

func TestSleepStatsSummary(t *testing.T) {
	dir := t.TempDir()
	writeSysfsFile(t, filepath.Join(dir, "vlow"), "Count: 0\nLast Entered At: 0\nAccumulated Duration: 0\nClient Votes: 0x5010501\n")
	writeSysfsFile(t, filepath.Join(dir, "apss"), "Count: 10\nLast Entered At: 99699908330\nAccumulated Duration: 1306092808\n")
	writeSysfsFile(t, filepath.Join(dir, "modem"), "\n")
	if got, want := sleepStats(dir), "vlow=0/0s apss=10/68s"; got != want {
		t.Fatalf("sleepStats = %q, want %q", got, want)
	}
}

func TestWindowedSysfsRead(t *testing.T) {
	raw := []byte("abcdef")
	for _, c := range []struct {
		offset int
		want   string
	}{{0, "abcd"}, {4, "ef"}, {6, ""}, {100, ""}} {
		if got := string(window(raw, c.offset, 4)); got != c.want {
			t.Fatalf("window(%d) = %q, want %q", c.offset, got, c.want)
		}
	}
}
