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

func TestThermalManagerThrottlesAndRecoversOLED(t *testing.T) {
	tdir := t.TempDir()
	z0 := filepath.Join(tdir, "thermal_zone0")
	z1 := filepath.Join(tdir, "thermal_zone1")
	if err := os.MkdirAll(z0, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(z1, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(dir, f, v string) {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(z0, "type", "skin-therm")
	write(z0, "temp", "34000")
	write(z1, "type", "cpu0-silver")
	write(z1, "temp", "45000")

	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.thermal = newThermalManager(rt, tdir)

	if snap := rt.thermal.Snapshot(); snap.Level != ThermalNominal || snap.Throttled {
		t.Fatalf("expected nominal thermal state, got %+v", snap)
	}

	// Heat wrist skin to 44.5C -> warning caps brightness to 40%.
	write(z0, "temp", "44500")
	snap := rt.thermal.SampleOnce()
	if snap.Level != ThermalWarning || !snap.Throttled || rt.power.Snapshot().ActiveBrightPct != thermalWarnBrightnessCap {
		t.Fatalf("expected ThermalWarning + 40%% cap, got snap=%+v bright=%d%%", snap, rt.power.Snapshot().ActiveBrightPct)
	}

	// Escalate SoC to 87C -> critical caps brightness to 15%.
	write(z1, "temp", "87000")
	snap = rt.thermal.SampleOnce()
	if snap.Level != ThermalCritical || rt.power.Snapshot().ActiveBrightPct != thermalCriticalBrightnessCap {
		t.Fatalf("expected ThermalCritical + 15%% cap, got snap=%+v bright=%d%%", snap, rt.power.Snapshot().ActiveBrightPct)
	}

	// Cool back down below hysteresis thresholds -> restores configured 80% brightness.
	write(z0, "temp", "35000")
	write(z1, "temp", "50000")
	snap = rt.thermal.SampleOnce()
	if snap.Level != ThermalNominal || snap.Throttled || rt.power.Snapshot().ActiveBrightPct != 80 {
		t.Fatalf("expected recovery to ThermalNominal + 80%%, got snap=%+v bright=%d%%", snap, rt.power.Snapshot().ActiveBrightPct)
	}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"thermal", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "level=nominal") || !strings.Contains(out.String(), "skin-therm") {
		t.Fatalf("unexpected thermal status output:\n%s", out.String())
	}
}
