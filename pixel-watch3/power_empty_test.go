//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setBatteryAttr(t *testing.T, psDir, name, val string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(psDir, "battery", name), []byte(val+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBatteryEmpty(t *testing.T) {
	cases := []struct {
		name string
		bat  BatteryInfo
		kcap int
		want bool
	}{
		{"zero percent at 3.40 V", BatteryInfo{Present: true, VoltageMV: 3399}, 0, true},
		{"one percent at 3.40 V", BatteryInfo{Present: true, VoltageMV: 3399}, 1, false},
		{"zero percent at 3.9 V (gauge not ready)", BatteryInfo{Present: true, VoltageMV: 3901}, 0, false},
		{"cutoff whatever the percentage", BatteryInfo{Present: true, VoltageMV: 3300}, 12, true},
		{"no voltage", BatteryInfo{Present: true}, 0, false},
		{"charging", BatteryInfo{Present: true, VoltageMV: 3300, Charging: true}, 0, false},
		{"on the charger", BatteryInfo{Present: true, VoltageMV: 3300, ChargerOnline: true}, 0, false},
		{"no battery", BatteryInfo{VoltageMV: 3300}, 0, false},
	}
	for _, c := range cases {
		if got := batteryEmpty(c.bat, c.kcap); got != c.want {
			t.Errorf("%s: batteryEmpty = %v, want %v", c.name, got, c.want)
		}
	}
}

// An empty battery powers off only after it read empty for the hold time and
// several readings, never on one dip, and only once.
func TestPowerManagerPowersOffOnEmptyBattery(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "0", "Discharging", "0")
	setBatteryAttr(t, psDir, "voltage_now", "3390000")
	pm := newPowerManager(PowerConfig{AutoSuspend: true}, psDir, blDir, &fakeSuspendBackend{states: []string{"mem"}}, newRingLog(64, ""))
	base := time.Date(2026, 12, 19, 7, 45, 0, 0, time.UTC)
	pm.now = func() time.Time { return base }
	pm.lastActivity = base
	boot := 10 * time.Hour
	pm.boot = func() time.Duration { return boot }
	fired := make(chan BatteryInfo, 4)
	pm.SetOnBatteryEmpty(func(b BatteryInfo) { fired <- b })

	step := func(advance time.Duration) {
		t.Helper()
		boot += advance
		_ = pm.Step()
	}
	none := func(when string) {
		t.Helper()
		select {
		case <-fired:
			t.Fatalf("powered off %s", when)
		case <-time.After(50 * time.Millisecond):
		}
	}

	step(0)
	step(time.Second)
	step(40 * time.Second) // the third empty reading, 41 s after the first
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("no power off after three empty readings over 41 s")
	}
	if len(pm.Snapshot().WakeLocks) == 0 {
		t.Fatal("no wake lock held while powering off")
	}
	step(time.Minute)
	none("twice")

	// A reading above the threshold starts the count again.
	pm2 := newPowerManager(PowerConfig{}, psDir, blDir, &fakeSuspendBackend{}, nil)
	pm2.boot = func() time.Duration { return boot }
	pm2.SetOnBatteryEmpty(func(b BatteryInfo) { fired <- b })
	pm2.now = func() time.Time { return base }
	step2 := func(advance time.Duration) {
		boot += advance
		_ = pm2.Step()
	}
	step2(0)
	step2(time.Second)
	setBatteryAttr(t, psDir, "voltage_now", "3600000")
	step2(time.Second)
	setBatteryAttr(t, psDir, "voltage_now", "3390000")
	step2(40 * time.Second)
	step2(time.Second)
	none("after a recovery and only two empty readings")
	step2(40 * time.Second)
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("no power off once empty again for long enough")
	}

	// On the charger nothing happens.
	setBatteryAttr(t, psDir, "status", "Charging")
	pm3 := newPowerManager(PowerConfig{}, psDir, blDir, &fakeSuspendBackend{}, nil)
	pm3.boot = func() time.Duration { return boot }
	pm3.SetOnBatteryEmpty(func(b BatteryInfo) { fired <- b })
	for i := 0; i < 5; i++ {
		boot += time.Minute
		_ = pm3.Step()
	}
	none("while charging")
}

// A charging battery means a charger, even when usb/online says otherwise.
func TestChargingBatteryCountsAsCharger(t *testing.T) {
	psDir, _ := makeFakeSysfsPower(t, "40", "Charging", "0")
	if bat := readBatteryInfo(psDir); !bat.ChargerOnline {
		t.Fatalf("charging battery without a charger: %+v", bat)
	}
	setBatteryAttr(t, psDir, "status", "Full")
	if bat := readBatteryInfo(psDir); !bat.ChargerOnline {
		t.Fatalf("full battery without a charger: %+v", bat)
	}
	setBatteryAttr(t, psDir, "status", "Discharging")
	if bat := readBatteryInfo(psDir); bat.ChargerOnline {
		t.Fatalf("discharging battery on a charger: %+v", bat)
	}
}
