//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadRTCOffset(t *testing.T) {
	c := newClockManager("/nonexistent-rtc", "", false, nil)
	if _, ok := c.loadRTCOffset(); ok {
		t.Fatal("offset loaded without a file configured")
	}
	path := filepath.Join(t.TempDir(), "clock", "rtc_offset.json")
	c.SetRTCOffsetFile(path)
	if _, ok := c.loadRTCOffset(); ok {
		t.Fatal("offset loaded from a missing file")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"offset_ns":1700000000000000000,"tz_offset_min":60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, ok := c.loadRTCOffset()
	if !ok || rec.OffsetNS != 1700000000000000000 || rec.TZOffsetMin != 60 {
		t.Fatalf("got %+v ok=%v", rec, ok)
	}
	for _, bad := range []string{`{"offset_ns":1,"tz_offset_min":9999}`, `not json`} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := c.loadRTCOffset(); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	// Without an RTC device the save is a no-op and must not create files.
	os.Remove(path)
	c.saveRTCOffset(time.Now())
	if _, err := os.Stat(path); err == nil {
		t.Fatal("offset saved without a readable RTC")
	}
}

func TestRestoredTimeFloor(t *testing.T) {
	rtc := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	off := 8 * 24 * time.Hour
	floor := time.Date(2026, 1, 10, 7, 20, 0, 0, time.UTC)

	// The RTC restarted: rtc+offset lands before the last saved time.
	got, src, behind := restoredTime(rtc, off, true, floor)
	if !got.Equal(floor) || src != "rtc+offset+floor" || behind != floor.Sub(rtc.Add(off)) {
		t.Fatalf("got %s %s %s", got, src, behind)
	}
	// A clock ahead of the floor is kept as it is.
	got, src, behind = restoredTime(rtc, 10*24*time.Hour, true, floor)
	if !got.Equal(rtc.Add(10*24*time.Hour)) || src != "rtc+offset" || behind != 0 {
		t.Fatalf("got %s %s %s", got, src, behind)
	}
	// No floor, no offset: the bare RTC.
	got, src, _ = restoredTime(rtc, 0, false, time.Time{})
	if !got.Equal(rtc) || src != "rtc" {
		t.Fatalf("got %s %s", got, src)
	}
}

func TestWallFloorIsNewestFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	older := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 19, 8, 19, 0, 0, time.UTC)
	_ = os.Chtimes(a, older, older)
	_ = os.Chtimes(b, newer, newer)
	c := newClockManager("/nonexistent-rtc", "", false, nil)
	if !c.wallFloor().IsZero() {
		t.Fatal("floor without files")
	}
	c.SetWallFloorFiles(a, filepath.Join(dir, "missing"), b)
	if got := c.wallFloor(); !got.Equal(newer) {
		t.Fatalf("floor %s, want %s", got, newer)
	}
}
