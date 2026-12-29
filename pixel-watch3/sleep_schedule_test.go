//go:build linux

package main

import (
	"testing"
	"time"
)

func TestSleepBudget(t *testing.T) {
	for _, c := range []struct {
		dues []time.Duration
		want time.Duration
	}{
		{nil, maxSleep},
		{[]time.Duration{time.Hour}, maxSleep},
		{[]time.Duration{4 * time.Minute, 90 * time.Second}, 90 * time.Second},
		{[]time.Duration{0}, minSleep},
	} {
		if got := sleepBudget(c.dues...); got != c.want {
			t.Fatalf("sleepBudget(%v) = %s, want %s", c.dues, got, c.want)
		}
	}
}

func TestAlarmNextDue(t *testing.T) {
	now := time.Date(2026, 12, 11, 7, 58, 30, 0, time.UTC)
	m := &AlarmManager{now: func() time.Time { return now }}
	if _, ok := m.NextDue(); ok {
		t.Fatal("nothing scheduled")
	}
	m.alarms = []WatchAlarm{{Hour: 8, Minute: 0, Enabled: true}, {Hour: 7, Minute: 59, Enabled: false}}
	if d, ok := m.NextDue(); !ok || d != 90*time.Second {
		t.Fatalf("alarm due in %s, %v", d, ok)
	}
	// Past alarms are due tomorrow.
	m.alarms = []WatchAlarm{{Hour: 7, Minute: 0, Enabled: true}}
	if d, _ := m.NextDue(); d != 23*time.Hour+time.Minute+30*time.Second {
		t.Fatalf("tomorrow's alarm due in %s", d)
	}
	// The current minute counts as due until the alarm has fired.
	m.alarms = []WatchAlarm{{Hour: 7, Minute: 58, Enabled: true}}
	if d, _ := m.NextDue(); d != 0 {
		t.Fatalf("current alarm due in %s", d)
	}
	m.alarms[0].LastFiredOn = "2026-12-11 07:58"
	if d, _ := m.NextDue(); d < 23*time.Hour {
		t.Fatalf("fired alarm due in %s", d)
	}
	m.timerActive, m.timerEndsAt = true, now.Add(42*time.Second)
	if d, _ := m.NextDue(); d != 42*time.Second {
		t.Fatalf("timer due in %s", d)
	}
}

// wakingBackend runs during while the "SoC" is asleep.
type wakingBackend struct{ during func() }

func (b wakingBackend) SupportedStates() []string { return []string{"mem"} }
func (b wakingBackend) Suspend(string) error {
	if b.during != nil {
		b.during()
	}
	return nil
}

func TestTimedWakeKeepsScreenDark(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, wakingBackend{}, nil)
	scheduled := 0
	pm.SetSleepHooks(func() { scheduled++ }, nil)
	if err := pm.SuspendNow(false); err != nil {
		t.Fatal(err)
	}
	snap := pm.Snapshot()
	if scheduled != 1 || snap.State != PowerOff || snap.BrightnessPct != 0 {
		t.Fatalf("scheduled=%d snapshot=%+v", scheduled, snap)
	}
	// It goes back to sleep after the grace period, not the full idle timeout.
	if left := pm.cfg.SuspendTimeout - snap.IdleFor; left > backgroundWakeGrace+time.Second {
		t.Fatalf("would stay awake %s", left)
	}
}

func TestActivityDuringResumeWakesScreen(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	var pm *PowerManager
	pm = newPowerManager(defaultPowerConfig(), psDir, blDir, wakingBackend{func() { pm.NotifyActivity("input:button") }}, nil)
	pm.SetSleepHooks(func() {}, nil)
	if err := pm.SuspendNow(false); err != nil {
		t.Fatal(err)
	}
	if snap := pm.Snapshot(); snap.State != PowerActive || snap.BrightnessPct == 0 {
		t.Fatalf("button press lost: %+v", snap)
	}
}

func TestWakeGraceIsShortOnlyForDataWakes(t *testing.T) {
	for reason, want := range map[string]time.Duration{
		"90 qbg-sdam":                              dataWakeGrace,
		"146 autobahn-irq":                         dataWakeGrace,
		"90 qbg-sdam\n146 autobahn-irq":            dataWakeGrace,
		"114 pm8xxx_rtc_alarm":                     backgroundWakeGrace,
		"163 bt_host_wake":                         linkWakeGrace,
		"146 autobahn-irq\n162 pixart_pat9xxx_irq": backgroundWakeGrace,
		"Abort: Device failed to suspend":          backgroundWakeGrace,
		"":                                         backgroundWakeGrace,
		// Every wake from deep idle lists the interrupt controller too.
		"17 mpm\n146 autobahn-irq":                dataWakeGrace,
		"17 mpm\n90 qbg-sdam\n146 autobahn-irq":   dataWakeGrace,
		"17 mpm\n114 pm8xxx_rtc_alarm":            backgroundWakeGrace,
		"17 mpm\n146 autobahn-irq\n105 wdog-bark": backgroundWakeGrace,
		"17 mpm":                                linkWakeGrace,
		"17 mpm\n163 bt_host_wake\n90 qbg-sdam": linkWakeGrace,
		"17 mpm\n126 NVT-ts\n163 bt_host_wake":  backgroundWakeGrace,
	} {
		if got := wakeGrace(reason); got != want {
			t.Errorf("wakeGrace(%q) = %s, want %s", reason, got, want)
		}
	}
}

func TestHRWindowDues(t *testing.T) {
	defer func() { hrNextAt.Store(0); hrEndAt.Store(0) }()
	boot := time.Unix(1000, 0)
	hrNextAt.Store(boot.Add(200 * time.Second).UnixNano())
	hrEndAt.Store(0)
	if d := hrWindowDues(boot); len(d) != 1 || d[0] != 200*time.Second {
		t.Fatalf("next window only: %v", d)
	}
	// A running window: the RTC must also wake the watch for its end.
	hrEndAt.Store(boot.Add(30 * time.Second).UnixNano())
	hrNextAt.Store(boot.Add(-15 * time.Second).UnixNano()) // already due: left out
	if d := hrWindowDues(boot); len(d) != 1 || d[0] != 30*time.Second {
		t.Fatalf("running window: %v", d)
	}
	// An end already past while the window still runs: wake at once (the
	// schedule then clamps to its minimum) so the window is closed.
	hrEndAt.Store(boot.Add(-time.Second).UnixNano())
	if d := hrWindowDues(boot); len(d) != 1 || d[0] != 0 {
		t.Fatalf("overdue end: %v", d)
	}
	if got := sleepBudget(hrWindowDues(boot)...); got != minSleep {
		t.Fatalf("overdue end sleeps %s, want %s", got, minSleep)
	}
	hrEndAt.Store(0)
	hrNextAt.Store(boot.Add(-time.Second).UnixNano()) // overdue start: left out
	if d := hrWindowDues(boot); len(d) != 0 {
		t.Fatalf("overdue start: %v", d)
	}
	hrNextAt.Store(0)
	if d := hrWindowDues(boot); len(d) != 0 {
		t.Fatalf("nothing known: %v", d)
	}
}
