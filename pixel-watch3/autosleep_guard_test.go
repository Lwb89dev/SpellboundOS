//go:build linux

package main

import (
	"testing"
	"time"
)

// Auto sleep is what lets the watch last a day. A whole day with it off
// (2026-12-12) cost about half the battery, so it is guarded three ways: a
// question before it is turned off, an automatic switch-back after an hour,
// and a switch-back at boot.

func TestAutoSleepTileAsksBeforeTurningOff(t *testing.T) {
	fx := newUIFixture(t, 408)
	if !fx.rt.store.Config().AutoSuspend {
		t.Fatal("auto sleep is on by default")
	}
	fx.open("quick")
	fx.tapItem("qs-autosleep")
	if !fx.snap().Modal {
		t.Fatal("turning auto sleep off must ask first")
	}
	if !fx.rt.store.Config().AutoSuspend {
		t.Fatal("nothing changes before the owner confirms")
	}
	fx.tapItem("modal-cancel")
	if !fx.rt.store.Config().AutoSuspend || fx.snap().Modal {
		t.Fatal("cancel must keep auto sleep on and close the dialog")
	}
	fx.tapItem("qs-autosleep")
	fx.tapItem("modal-confirm")
	if fx.rt.store.Config().AutoSuspend {
		t.Fatal("confirming must turn auto sleep off")
	}
	// Turning it back on needs no question.
	fx.tapItem("qs-autosleep")
	if fx.snap().Modal || !fx.rt.store.Config().AutoSuspend {
		t.Fatal("turning auto sleep on must be immediate")
	}
}

func TestAutoSleepSettingsRowAsksBeforeTurningOff(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("settings/display")
	fx.tapItem("set-autosleep")
	if !fx.snap().Modal || !fx.rt.store.Config().AutoSuspend {
		t.Fatalf("the settings switch must ask first: %+v", fx.snap())
	}
	fx.tapItem("modal-confirm")
	if fx.rt.store.Config().AutoSuspend {
		t.Fatal("confirming must turn auto sleep off")
	}
	fx.tapItem("set-autosleep")
	if fx.snap().Modal || !fx.rt.store.Config().AutoSuspend {
		t.Fatal("turning it on again must be immediate")
	}
}

func TestAutoSleepSwitchesItselfBackOnAfterAnHour(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	cfg := defaultPowerConfig()
	cfg.AutoSuspend = false
	pm := newPowerManager(cfg, psDir, blDir, &fakeSuspendBackend{states: []string{"mem"}}, nil)
	var clock time.Duration
	pm.mono = func() time.Duration { return clock }
	var lapsed time.Duration
	pm.SetAutoSleepLapsedHook(func(off time.Duration) { lapsed = off })

	_ = pm.Step() // starts counting
	clock = 59 * time.Minute
	_ = pm.Step()
	if pm.cfg.AutoSuspend || lapsed != 0 {
		t.Fatal("auto sleep must stay off for the whole hour it was granted")
	}
	clock = time.Hour + time.Second
	_ = pm.Step()
	if !pm.cfg.AutoSuspend || lapsed < time.Hour {
		t.Fatalf("after an hour it must switch back on and say so (on=%v lapsed=%s)", pm.cfg.AutoSuspend, lapsed)
	}

	// Turning it off again starts a new hour.
	lapsed = 0
	pm.ApplyConfig(PowerConfig{AutoSuspend: false, SuspendTimeout: pm.cfg.SuspendTimeout, ActiveBrightness: 50, DimBrightness: 10})
	_ = pm.Step()
	clock += 30 * time.Minute
	_ = pm.Step()
	if pm.cfg.AutoSuspend || lapsed != 0 {
		t.Fatal("the hour restarts when it is switched off again")
	}
}

func TestAutoSleepLeftOffIsSwitchedOnAtBoot(t *testing.T) {
	dir := t.TempDir()
	store := newStateStore(dir, "", nil)
	if _, err := store.UpdateConfig(func(c *OSConfig) error { c.AutoSuspend = false; return nil }); err != nil {
		t.Fatal(err)
	}
	// A new boot reads the stored config from disk.
	reloaded := newStateStore(dir, "", nil)
	if reloaded.Config().AutoSuspend {
		t.Fatal("the fixture must start with auto sleep off")
	}
	if cfg := ensureAutoSleepAtBoot(reloaded, nil); !cfg.AutoSuspend {
		t.Fatal("a stored off must not carry over a reboot")
	}
	if !newStateStore(dir, "", nil).Config().AutoSuspend {
		t.Fatal("the switch-back must be stored, not only held in memory")
	}
}
