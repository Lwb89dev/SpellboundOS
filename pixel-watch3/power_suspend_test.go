//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSleptFor(t *testing.T) {
	// 30 s of boottime, of which 4 s awake (monotonic): 26 s suspended.
	if got := sleptFor(0, 0, int64(30*time.Second), int64(4*time.Second)); got != 26*time.Second {
		t.Fatalf("slept %s", got)
	}
	if got := sleptFor(0, 0, 10, 20); got != 0 {
		t.Fatalf("negative sleep %s", got)
	}
}

func TestReadFileTimeoutGivesUpOnBlockingRead(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "blocking")
	if err := mkfifo(fifo); err != nil {
		t.Skip(err)
	}
	start := time.Now()
	if _, err := readFileTimeout(fifo, 100*time.Millisecond); err == nil {
		t.Fatal("blocking read returned data")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("timeout not honoured")
	}
	// Unblock the leftover reader.
	if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
		f.Close()
	}
}

func TestAppendRotatingLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "power", "battery.log")
	appendRotatingLog(path, 10, "first line")
	appendRotatingLog(path, 10, "second")
	cur, _ := os.ReadFile(path)
	old, _ := os.ReadFile(path + ".1")
	if strings.TrimSpace(string(cur)) != "second" || strings.TrimSpace(string(old)) != "first line" {
		t.Fatalf("cur=%q old=%q", cur, old)
	}
}

func mkfifo(path string) error { return syscall.Mkfifo(path, 0o600) }
