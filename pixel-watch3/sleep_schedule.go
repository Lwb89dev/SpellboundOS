//go:build linux

package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Timed wakes. Go timers stop while the SoC sleeps, so anything that has to
// happen on time (alarms, the countdown timer, heart-rate windows, the
// battery log) needs the RTC alarm to wake the watch.
const (
	maxSleep = 5 * time.Minute
	minSleep = 5 * time.Second
	// A timed wake keeps the screen dark and sleeps again after this, unless
	// something takes a wake lock or the user touches the watch.
	backgroundWakeGrace = 2 * time.Second
	// The battery gauge and the sensor hub only hand over data that is read
	// at once; while walking the hub wakes the watch every few seconds.
	dataWakeGrace = 500 * time.Millisecond
	// A Bluetooth packet is read within milliseconds; what follows it wakes
	// the watch again. A notification keeps it up by lighting the screen.
	linkWakeGrace = time.Second
)

var dataWakeSources = []string{"qbg-sdam", "autobahn-irq"}

// linkWakeSource is the Bluetooth controller's line. The kernel often fails to
// name it and lists the parent interrupt controller ("mpm") alone: 70 to 80
// wakes an hour on the wrist, as many as the Bluetooth driver counted.
const linkWakeSource = "bt_host_wake"

// wakeGrace is how long to stay up after a timed wake, given the kernel's
// wake reason ("<irq> <name>", one per line). Every wake from deep idle lists
// "mpm"; the lines that count are the ones below it. The longest grace wins.
func wakeGrace(reason string) time.Duration {
	var grace time.Duration
	mpm := false
	for _, line := range strings.Split(reason, "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) != 2:
			return backgroundWakeGrace
		case fields[1] == "mpm":
			mpm = true
		case fields[1] == linkWakeSource:
			grace = max(grace, linkWakeGrace)
		case slices.Contains(dataWakeSources, fields[1]):
			grace = max(grace, dataWakeGrace)
		default:
			return backgroundWakeGrace
		}
	}
	if grace == 0 && mpm {
		return linkWakeGrace
	}
	return max(grace, dataWakeGrace)
}

// hrNextAt is the boot time (ns) of the next heart-rate window, 0 if unknown.
var hrNextAt atomic.Int64

// hrEndAt is the boot time (ns) at which the running heart-rate window must
// end, 0 when none runs. The window no longer keeps the watch awake, so the
// RTC wakes it for the end.
var hrEndAt atomic.Int64

// hrWindowDues is how long until the next heart-rate window starts and, for
// a running window, until it ends. A start time already past is left out:
// waking every few seconds would not help a window that cannot start
// (feature off, sensor hub busy). A window whose end is past but still
// running is due at once: the fitness service did not get to stop it before
// the watch went to sleep, and without a wake the hub keeps sampling and the
// result is lost until something else wakes the watch.
func hrWindowDues(boot time.Time) []time.Duration {
	var dues []time.Duration
	if at := hrNextAt.Load(); at != 0 {
		if d := time.Unix(0, at).Sub(boot); d > 0 {
			dues = append(dues, d)
		}
	}
	if at := hrEndAt.Load(); at != 0 {
		dues = append(dues, max(time.Unix(0, at).Sub(boot), 0))
	}
	return dues
}

// bootTime reads CLOCK_BOOTTIME as a time.Time. Unlike time.Now's monotonic
// reading, it keeps running while the SoC is suspended.
func bootTime() time.Time { return time.Unix(0, clockNS(clockBoottime)) }

// sleepBudget is how long the watch may sleep: until the earliest due event,
// at most maxSleep.
func sleepBudget(dues ...time.Duration) time.Duration {
	d := maxSleep
	for _, due := range dues {
		d = min(d, due)
	}
	return max(d, minSleep)
}

func armRTCWake(path string, after time.Duration) error {
	// A pending alarm makes the next write fail with EBUSY: clear it first.
	_ = os.WriteFile(path, []byte("0"), 0o644)
	return os.WriteFile(path, []byte(fmt.Sprintf("+%d", int(after/time.Second))), 0o644)
}

func scheduleRTCWake(rt *osRuntime) {
	var dues []time.Duration
	if rt.alarms != nil {
		if d, ok := rt.alarms.NextDue(); ok {
			dues = append(dues, d)
		}
	}
	dues = append(dues, hrWindowDues(bootTime())...)
	if err := armRTCWake(rtcWakealarmPath, sleepBudget(dues...)); err != nil && rt.logs != nil {
		rt.logs.Log("warn", "power", "RTC wake not armed: %v", err)
	}
}

// NextDue returns how long until the next enabled alarm or the end of the
// running countdown timer.
func (m *AlarmManager) NextDue() (time.Duration, bool) {
	now := m.now()
	local := m.currentLocalTime()
	m.mu.Lock()
	defer m.mu.Unlock()
	var best time.Duration
	found := false
	consider := func(d time.Duration) {
		d = max(d, 0)
		if !found || d < best {
			best, found = d, true
		}
	}
	for _, a := range m.alarms {
		if !a.Enabled {
			continue
		}
		at := time.Date(local.Year(), local.Month(), local.Day(), a.Hour, a.Minute, 0, 0, local.Location())
		if !at.After(local) {
			if local.Sub(at) < time.Minute && a.LastFiredOn != at.Format("2006-01-02 15:04") {
				consider(0) // due now and not fired yet
				continue
			}
			at = at.AddDate(0, 0, 1)
		}
		consider(at.Sub(local))
	}
	if m.timerActive {
		consider(m.timerEndsAt.Sub(now))
	}
	return best, found
}
