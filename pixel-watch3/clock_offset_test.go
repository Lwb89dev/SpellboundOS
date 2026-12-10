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
