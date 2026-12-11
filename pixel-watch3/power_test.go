//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeSuspendBackend struct {
	states []string
	calls  []string
	err    error
}

func (f *fakeSuspendBackend) SupportedStates() []string { return f.states }
func (f *fakeSuspendBackend) Suspend(mode string) error {
	f.calls = append(f.calls, mode)
	return f.err
}

func makeFakeSysfsPower(t *testing.T, capacity, status, online string) (string, string) {
	t.Helper()
	root := t.TempDir()
	psDir := filepath.Join(root, "power_supply")
	batDir := filepath.Join(psDir, "battery")
	usbDir := filepath.Join(psDir, "usb")
	if err := os.MkdirAll(batDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(usbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAttr := func(dir, name, val string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(val+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeAttr(batDir, "type", "Battery")
	writeAttr(batDir, "capacity", capacity)
	writeAttr(batDir, "status", status)
	writeAttr(batDir, "voltage_now", "3920000")
	writeAttr(batDir, "current_now", "-145000")
	writeAttr(batDir, "temp", "312")
	writeAttr(usbDir, "type", "USB")
	writeAttr(usbDir, "online", online)

	blDir := filepath.Join(root, "backlight")
	panelDir := filepath.Join(blDir, "panel0-backlight")
	if err := os.MkdirAll(panelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAttr(panelDir, "max_brightness", "255")
	writeAttr(panelDir, "brightness", "204")
	writeAttr(panelDir, "bl_power", "0")
	return psDir, blDir
}

func TestBatteryAndBacklightSysfs(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "12", "Discharging", "0")

	bat := readBatteryInfo(psDir)
	if !bat.Present || bat.Capacity != 12 || bat.Charging || bat.ChargerOnline {
		t.Fatalf("unexpected battery info: %+v", bat)
	}
	if bat.VoltageMV != 3920 || bat.CurrentMA != -145 || bat.TempC != 31 {
		t.Fatalf("unexpected battery telemetry: %+v", bat)
	}
	if !bat.Low() || bat.Critical() {
		t.Fatalf("expected Low()=true, Critical()=false for 12%%")
	}

	bl := discoverBacklight(blDir)
	if !bl.Available() || bl.Name() != "panel0-backlight" || bl.Percent() != 80 {
		t.Fatalf("unexpected backlight discovery: avail=%v name=%s pct=%d", bl.Available(), bl.Name(), bl.Percent())
	}
	if err := bl.SetPercent(0); err != nil {
		t.Fatal(err)
	}
	rawBright := readAttribute(filepath.Join(blDir, "panel0-backlight"), "brightness")
	rawPower := readAttribute(filepath.Join(blDir, "panel0-backlight"), "bl_power")
	if rawBright != "0" || rawPower != "4" {
		t.Fatalf("expected brightness=0 bl_power=4, got %s / %s", rawBright, rawPower)
	}
	if err := bl.SetPercent(50); err != nil {
		t.Fatal(err)
	}
	rawBright = readAttribute(filepath.Join(blDir, "panel0-backlight"), "brightness")
	rawPower = readAttribute(filepath.Join(blDir, "panel0-backlight"), "bl_power")
	if rawBright != "127" || rawPower != "0" {
		t.Fatalf("expected brightness=127 bl_power=0, got %s / %s", rawBright, rawPower)
	}
}

func TestPowerManagerLifecycleWakeLocksAndSuspend(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "78", "Discharging", "0")
	susp := &fakeSuspendBackend{states: []string{"freeze", "mem"}}
	logs := newRingLog(64, "")
	cfg := PowerConfig{
		DimTimeout:       10 * time.Second,
		ScreenOffTimeout: 20 * time.Second,
		SuspendTimeout:   30 * time.Second,
		ActiveBrightness: 80,
		DimBrightness:    15,
		AutoSuspend:      true,
	}
	pm := newPowerManager(cfg, psDir, blDir, susp, logs)
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	now := base
	pm.now = func() time.Time { return now }
	pm.lastActivity = base

	// Acquire a wake lock with 25s TTL.
	tok := pm.AcquireWakeLock("nostr-sync", "fetch relay", 25*time.Second)

	// After 11s -> Dim
	now = base.Add(11 * time.Second)
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if snap := pm.Snapshot(); snap.State != PowerDim || snap.BrightnessPct != 15 {
		t.Fatalf("expected PowerDim at 15%%, got %s at %d%%", snap.State, snap.BrightnessPct)
	}

	// After 21s -> ScreenOff (wake lock still active, not yet suspend time)
	now = base.Add(21 * time.Second)
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if snap := pm.Snapshot(); snap.State != PowerOff || snap.BrightnessPct != 0 {
		t.Fatalf("expected PowerOff at 0%%, got %s at %d%%", snap.State, snap.BrightnessPct)
	}

	// Explicit SuspendNow blocked by wake lock
	if err := pm.SuspendNow(false); err == nil {
		t.Fatal("expected suspend to be blocked by active wake lock")
	}

	// After 31s -> wake lock expired at 25s, auto-suspend triggers with "mem" and resumes to PowerActive
	now = base.Add(31 * time.Second)
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if len(susp.calls) != 1 || susp.calls[0] != "mem" {
		t.Fatalf("expected single suspend(mem), got %v", susp.calls)
	}
	snap := pm.Snapshot()
	if snap.SuspendCount != 1 || snap.State != PowerActive || snap.BrightnessPct != 80 {
		t.Fatalf("unexpected post-resume snapshot: %+v", snap)
	}
	if pm.ReleaseWakeLock(tok) {
		t.Fatal("expected expired wake lock to already be pruned")
	}
}

func TestPowerManagerSkipsAutoSuspendWhileCharging(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "50", "Charging", "1")
	susp := &fakeSuspendBackend{states: []string{"mem"}}
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, susp, nil)
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	pm.now = func() time.Time { return base.Add(2 * time.Minute) }
	pm.lastActivity = base

	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if len(susp.calls) != 0 {
		t.Fatalf("should not auto-suspend while charging, got %v", susp.calls)
	}
	if pm.Snapshot().State != PowerOff {
		t.Fatalf("expected screen off while charging and idle, got %s", pm.Snapshot().State)
	}
}

func TestPowerManagerSkipsAutoSuspendWithoutBatteryTelemetry(t *testing.T) {
	susp := &fakeSuspendBackend{states: []string{"mem"}}
	pm := newPowerManager(defaultPowerConfig(), t.TempDir(), t.TempDir(), susp, nil)
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	pm.now = func() time.Time { return base.Add(2 * time.Minute) }
	pm.lastActivity = base

	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if len(susp.calls) != 0 {
		t.Fatalf("must not auto-suspend when battery/charger telemetry is absent, got %v", susp.calls)
	}
	if pm.Snapshot().State != PowerOff {
		t.Fatalf("expected safe PowerOff (no suspend) without battery sysfs, got %s", pm.Snapshot().State)
	}
}

func TestPowerCLICommands(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "90", "Discharging", "0")
	susp := &fakeSuspendBackend{states: []string{"freeze"}}
	rt := newOSRuntime(context.Background(), "")
	rt.power = newPowerManager(defaultPowerConfig(), psDir, blDir, susp, rt.logs)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"power", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Battery (battery): 90%") || !strings.Contains(out.String(), "Sleep states: freeze") {
		t.Fatalf("unexpected power status output:\n%s", out.String())
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"power", "brightness", "60"}, rt); err != nil {
		t.Fatal(err)
	}
	if rt.power.Snapshot().BrightnessPct != 60 {
		t.Fatalf("expected brightness 60%%, got %d%%", rt.power.Snapshot().BrightnessPct)
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"power", "wakelock", "acquire", "ble", "30"}, rt); err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(out.String())
	if !strings.HasPrefix(token, "wl-") {
		t.Fatalf("unexpected wakelock token: %q", token)
	}
	if err := runWithRuntime(&out, []string{"power", "suspend"}, rt); err == nil {
		t.Fatal("expected suspend to fail while wakelock held")
	}
	if err := runWithRuntime(&out, []string{"power", "wakelock", "release", token}, rt); err != nil {
		t.Fatal(err)
	}
	if err := runWithRuntime(&out, []string{"power", "suspend"}, rt); err != nil {
		t.Fatalf("expected suspend to succeed after release: %v", err)
	}
	if len(susp.calls) != 1 || susp.calls[0] != "freeze" {
		t.Fatalf("expected freeze suspend, got %v", susp.calls)
	}
}

func TestPowerWakeLockAcrossWallClockJump(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "85", "Discharging", "0")
	susp := &fakeSuspendBackend{states: []string{"mem"}}
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, susp, nil)

	// Acquire wake lock using real time.Now() (carries monotonic reading).
	tok := pm.AcquireWakeLock("h5h6", "live-session", 5*time.Minute)
	if tok == "" {
		t.Fatal("expected wakelock token")
	}

	// Simulate a 54-year wall-clock jump (1972 -> 2026) while keeping monotonic elapsed tiny:
	// Strip monotonic from acquired timestamp's wall-clock and shift pm.now forward in wall-clock
	// via monotonic delta preservation.
	realStart := time.Now()
	pm.mu.Lock()
	wl := pm.wakeLocks[tok]
	// Preserve real monotonic reading from realStart while setting wall clock to 1972.
	oldWall := time.Date(1972, 5, 28, 17, 27, 53, 0, time.UTC)
	wl.Acquired = oldWall
	wl.ExpiresAt = realStart.Add(5 * time.Minute)
	pm.wakeLocks[tok] = wl
	pm.mu.Unlock()

	snap := pm.Snapshot()
	if len(snap.WakeLocks) != 1 {
		t.Fatalf("expected 1 active wake lock after wall-clock jump, got %d", len(snap.WakeLocks))
	}
	got := snap.WakeLocks[0]
	if got.Remaining < 4*time.Minute || got.Remaining > 5*time.Minute {
		t.Fatalf("expected remaining ~5m, got %s", got.Remaining)
	}
	if got.ExpiresAt.Year() < 2025 {
		t.Fatalf("expected re-anchored modern wall clock ExpiresAt, got %s", got.ExpiresAt.Format(time.RFC3339))
	}
	var out bytes.Buffer
	formatPowerStatus(&out, snap)
	if !strings.Contains(out.String(), "(in ") {
		t.Fatalf("expected human-readable remaining duration in power status:\n%s", out.String())
	}
}

func TestPowerStepPeriodFastOnlyWhileTimedWakeGraceRuns(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "78", "Discharging", "0")
	cfg := defaultPowerConfig()
	pm := newPowerManager(cfg, psDir, blDir, &fakeSuspendBackend{states: []string{"mem"}}, nil)
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	now := base
	pm.now = func() time.Time { return now }

	if got := pm.stepPeriod(); got != stepSlow {
		t.Fatalf("awake and active: %v", got)
	}
	// A data wake: screen off, grace of 0.5 s counted back from the suspend timeout.
	pm.state, pm.lastActivityFrom = PowerOff, "timed wake"
	pm.lastActivity = now.Add(dataWakeGrace - cfg.SuspendTimeout)
	if got := pm.stepPeriod(); got != stepFast {
		t.Fatalf("waiting to sleep again: %v", got)
	}
	// The suspend never comes (a wake lock, the charger): back to slow.
	now = base.Add(5 * time.Second)
	pm.lastActivity = base.Add(-cfg.SuspendTimeout)
	now = base.Add(2 * time.Second)
	if got := pm.stepPeriod(); got != stepSlow {
		t.Fatalf("grace long over: %v", got)
	}
	// A wake by the user is never fast.
	pm.state, pm.lastActivityFrom, pm.lastActivity = PowerActive, "input:button", now
	if got := pm.stepPeriod(); got != stepSlow {
		t.Fatalf("user wake: %v", got)
	}
}
