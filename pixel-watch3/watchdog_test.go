//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeWatchdogDev struct {
	timeout  int
	pets     int
	disarmed bool
}

func (f *fakeWatchdogDev) Name() string { return "fake-hw-wdt" }
func (f *fakeWatchdogDev) SetTimeout(s int) (int, error) {
	f.timeout = s
	return s, nil
}
func (f *fakeWatchdogDev) Pet() error {
	f.pets++
	return nil
}
func (f *fakeWatchdogDev) DisarmAndClose() error {
	f.disarmed = true
	return nil
}

func TestBootHealthSafeModeAndPstoreCrashArchive(t *testing.T) {
	stateDir := t.TempDir()
	pstoreDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pstoreDir, "console-ramoops-0"), []byte("Kernel panic - test"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(stateDir, "", rt.logs)
	wm := newWatchdogManager(rt, pstoreDir, false)
	fakeDev := &fakeWatchdogDev{}
	wm.dev = fakeDev
	wm.armed = true
	rt.watchdog = wm

	// Boot 1..3 without marking healthy -> enters safe mode on boot 3.
	st1 := wm.RecordBootStart()
	if st1.BootCount != 1 || st1.ConsecutiveUnhealthy != 1 || st1.SafeMode || st1.ArchivedCrashes != 1 {
		t.Fatalf("unexpected boot 1 state: %+v", st1)
	}
	if len(wm.ArchivedCrashes()) != 1 {
		t.Fatalf("expected 1 archived pstore crash, got %v", wm.ArchivedCrashes())
	}

	_ = wm.RecordBootStart()
	st3 := wm.RecordBootStart()
	if st3.ConsecutiveUnhealthy != 3 || !st3.SafeMode {
		t.Fatalf("expected safe mode after 3 unhealthy boots: %+v", st3)
	}

	// Reload from disk and mark healthy via CLI -> clears safe mode & streak.
	reloaded := newWatchdogManager(rt, pstoreDir, false)
	if !reloaded.BootState().SafeMode {
		t.Fatal("expected SafeMode persisted across reload")
	}
	rt.watchdog = reloaded
	reloaded.dev = fakeDev
	reloaded.armed = true

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"boot", "mark-healthy"}, rt); err != nil {
		t.Fatal(err)
	}
	if reloaded.BootState().SafeMode || !reloaded.BootState().Healthy || reloaded.BootState().ConsecutiveUnhealthy != 0 {
		t.Fatalf("expected healthy reset, got %+v", reloaded.BootState())
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"boot", "pet"}, rt); err != nil {
		t.Fatal(err)
	}
	if fakeDev.pets != 1 {
		t.Fatalf("expected 1 hardware pet, got %d", fakeDev.pets)
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"boot", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "healthy=true") || !strings.Contains(out.String(), "fake-hw-wdt") {
		t.Fatalf("unexpected boot status output:\n%s", out.String())
	}

	if err := reloaded.Disarm(); err != nil || !fakeDev.disarmed {
		t.Fatalf("expected clean watchdog disarm, err=%v disarmed=%v", err, fakeDev.disarmed)
	}
}
