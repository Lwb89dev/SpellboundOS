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

func TestIIOSensorsAutoBrightnessWristRaiseAndCompanionTelemetry(t *testing.T) {
	iioDir := t.TempDir()
	dev0 := filepath.Join(iioDir, "iio:device0")
	dev1 := filepath.Join(iioDir, "iio:device1")
	if err := os.MkdirAll(dev0, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dev1, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, val string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(val+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(dev0, "name", "lsm6dso-accel")
	write(dev0, "in_steps_input", "4321")
	write(dev0, "in_accel_scale", "0.01")
	write(dev0, "in_accel_x_raw", "800")
	write(dev0, "in_accel_y_raw", "100")
	write(dev0, "in_accel_z_raw", "200") // resting side-down: z=2.0 m/s^2

	write(dev1, "name", "watch-ppg-als")
	write(dev1, "in_heart_rate_input", "68")
	write(dev1, "in_illuminance_input", "1200") // bright daylight -> ~85%

	psDir, blDir := makeFakeSysfsPower(t, "82", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.power = newPowerManager(defaultPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.sensors = newSensorManager(rt, iioDir)

	// Enable auto-brightness via companion bridge SetFeature.
	bridge := newOSWatchBridge(rt, false)
	st := bridge.status()
	wantSupported := sensorFeatureHR | sensorFeatureSteps | sensorFeatureAutoBright
	if st.steps != 4321 || st.heartRate != 68 || st.supported&featureMask != wantSupported {
		t.Fatalf("unexpected bridge sensor telemetry: %+v (want supported=0x%x)", st, wantSupported)
	}
	if err := bridge.setFeature(sensorFeatureAutoBright, true); err != nil {
		t.Fatalf("enable auto-brightness failed: %v", err)
	}

	// Put watch to PowerOff, then simulate wrist raise (face up: z=9.6 m/s^2).
	base := time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)
	rt.power.now = func() time.Time { return base.Add(25 * time.Second) }
	rt.power.lastActivity = base
	_ = rt.power.Step()
	if rt.power.Snapshot().State != PowerOff {
		t.Fatalf("expected PowerOff before wrist raise, got %s", rt.power.Snapshot().State)
	}

	write(dev0, "in_accel_x_raw", "50")
	write(dev0, "in_accel_y_raw", "80")
	write(dev0, "in_accel_z_raw", "960") // z=9.6 m/s^2 face-up!

	snap := rt.sensors.SampleOnce()
	if snap.WristWakeCount != 1 {
		t.Fatalf("expected 1 wrist raise wake, got %d", snap.WristWakeCount)
	}
	if rt.power.Snapshot().State != PowerActive {
		t.Fatalf("expected wrist raise to wake watch to PowerActive, got %s", rt.power.Snapshot().State)
	}
	if rt.power.Snapshot().ActiveBrightPct != luxToBrightness(1200) {
		t.Fatalf("expected auto-brightness %d%%, got %d%%", luxToBrightness(1200), rt.power.Snapshot().ActiveBrightPct)
	}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"sensors", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Steps: 4321") || !strings.Contains(out.String(), "Heart rate: 68 bpm") {
		t.Fatalf("unexpected sensors status output:\n%s", out.String())
	}
}
