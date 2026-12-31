//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Suspend bring-up on the Pixel Watch 3. `power suspend-test` arms the RTC
// alarm, enters kernel suspend and reports how long the SoC really slept,
// why it woke and the kernel's suspend statistics. The battery log keeps
// periodic readings on userdata, so the drain off the cradle (no USB
// console) can be read after a reboot.

const (
	rtcWakealarmPath   = "/sys/class/rtc/rtc0/wakealarm"
	suspendStatsDir    = "/sys/power/suspend_stats"
	wakeupReasonPath   = "/sys/kernel/wakeup_reasons/last_resume_reason"
	pmWakeupIRQPath    = "/sys/power/pm_wakeup_irq"
	batteryLogInterval = 5 * time.Minute
	// Short enough to run within the grace period of a timed wake.
	batteryLogPoll = 2 * time.Second
	batteryLogMax  = 256 * 1024
)

var suspendStatFiles = []string{
	"success", "fail", "failed_freeze", "failed_prepare", "failed_suspend",
	"failed_suspend_late", "failed_suspend_noirq", "failed_resume",
	"last_failed_dev", "last_failed_errno", "last_failed_step",
}

func clockNS(id int) int64 {
	var ts syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, uintptr(id), uintptr(unsafe.Pointer(&ts)), 0)
	return ts.Nano()
}

const (
	clockMonotonic = 1
	clockBoottime  = 7
)

// sleptFor is the time spent suspended between two (boottime, monotonic)
// readings: CLOCK_MONOTONIC stops in suspend, CLOCK_BOOTTIME does not.
func sleptFor(boot0, mono0, boot1, mono1 int64) time.Duration {
	d := (boot1 - boot0) - (mono1 - mono0)
	if d < 0 {
		return 0
	}
	return time.Duration(d)
}

func readTrim(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func suspendStats() string {
	var parts []string
	for _, name := range suspendStatFiles {
		if v := readTrim(filepath.Join(suspendStatsDir, name)); v != "" && v != "0" {
			parts = append(parts, name+"="+strings.Join(strings.Fields(v), ","))
		}
	}
	return strings.Join(parts, " ")
}

func runPowerSuspendTest(out io.Writer, rt *osRuntime, seconds int) error {
	if seconds < 5 || seconds > 3600 {
		return errors.New("usage: power suspend-test <5-3600 seconds>")
	}
	_ = os.WriteFile(rtcWakealarmPath, []byte("0"), 0o644)
	alarm := "armed"
	if err := os.WriteFile(rtcWakealarmPath, []byte(fmt.Sprintf("+%d", seconds)), 0o644); err != nil {
		alarm = "not armed: " + err.Error()
	}
	bat0 := readBatteryInfo(defaultPowerSupplyDir)
	boot0, mono0 := clockNS(clockBoottime), clockNS(clockMonotonic)
	wall0 := time.Now()

	err := rt.power.SuspendNow(true)

	boot1, mono1 := clockNS(clockBoottime), clockNS(clockMonotonic)
	bat1 := readBatteryInfo(defaultPowerSupplyDir)
	reason := readTrim(wakeupReasonPath)
	if reason == "" {
		reason = "irq " + readTrim(pmWakeupIRQPath)
	}
	result := "ok"
	if err != nil {
		result = "failed: " + err.Error()
	}
	line := fmt.Sprintf("suspend-test %ds: %s; alarm %s; slept=%s wall=%s; wake=%q; battery %d%% %dmV -> %d%% %dmV; stats: %s",
		seconds, result, alarm, sleptFor(boot0, mono0, boot1, mono1).Truncate(time.Millisecond),
		time.Since(wall0).Truncate(time.Millisecond), reason,
		bat0.Capacity, bat0.VoltageMV, bat1.Capacity, bat1.VoltageMV, suspendStats())
	fmt.Fprintln(out, line)
	if rt.logs != nil {
		rt.logs.Log("notice", "power", "%s", line)
	}
	appendBatteryLog(rt, line)
	return nil
}

// batteryLogPath is set when userdata is mounted.
var batteryLogPath string

// readBatteryLog returns the battery log. With all set it starts with the
// older generation that appendRotatingLog keeps in "<path>.1".
func readBatteryLog(path string, all bool) ([]byte, error) {
	var out []byte
	if all {
		if old, err := os.ReadFile(path + ".1"); err == nil {
			out = append(out, old...)
		}
	}
	cur, err := os.ReadFile(path)
	if err != nil && (!all || len(out) == 0) {
		return nil, err
	}
	return append(out, cur...), nil
}

// wakeLogLine is the battery-log entry for one resume: how long the SoC
// slept, and how long it stayed awake since the previous resume.
func wakeLogLine(slept, awake time.Duration, reason string) string {
	// One line per wake: the kernel lists the parent controller and the
	// source on separate lines.
	reason = strings.Join(strings.Fields(strings.ReplaceAll(reason, "\n", " | ")), " ")
	return fmt.Sprintf("woke after %s (awake %s before): %s",
		slept.Truncate(time.Second), awake.Truncate(10*time.Millisecond), reason)
}

func appendBatteryLog(rt *osRuntime, line string) {
	if batteryLogPath == "" {
		return
	}
	now := time.Now().UTC()
	if rt != nil && rt.clock != nil {
		now = rt.clock.LocalTime(now)
	}
	appendRotatingLog(batteryLogPath, batteryLogMax, now.Format(time.RFC3339)+" "+line)
}

// appendRotatingLog appends one line (0600, fsync'd), keeping one older
// generation once the file passes max bytes.
func appendRotatingLog(path string, max int64, line string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	if info, err := os.Stat(path); err == nil && info.Size() > max {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	fmt.Fprintln(f, line)
	_ = f.Sync()
	f.Close()
}

func batteryLogLine(rt *osRuntime) string {
	bat := readBatteryInfo(defaultPowerSupplyDir)
	state, suspends := "?", 0
	if rt != nil && rt.power != nil {
		snap := rt.power.Snapshot()
		state, suspends = string(snap.State), snap.SuspendCount
	}
	up := time.Duration(clockNS(clockBoottime))
	asleep := sleptFor(0, 0, int64(up), clockNS(clockMonotonic))
	temp, bt := "?", btFrames.String()
	if bat.TempC != math.MinInt {
		temp = fmt.Sprintf("%dC", bat.TempC)
	}
	if watchBT.off.Load() {
		bt = "bt=off"
	}
	return fmt.Sprintf("battery %d%% (kernel %d%%) %dmV %dmA temp=%s %s charger=%v state=%s suspends=%d up=%s asleep=%s usb=%s cpu=%s charge=%duAh %s %s %s",
		bat.Capacity, gaugeKernelCapacity(), bat.VoltageMV, bat.CurrentMA, temp, bat.Status, bat.ChargerOnline, state, suspends,
		up.Truncate(time.Second), asleep.Truncate(time.Second), usbPortState(),
		readTrim(filepath.Join(cpufreqDir, "policy0", "scaling_cur_freq")), gaugeChargeCounterUAH(), sleepStats(sleepStatsDir), hubFrames.String(), bt)
}

// runBatteryLog records a battery reading every batteryLogInterval of
// boot time. Go timers stop while the SoC is suspended, so it polls.
func runBatteryLog(ctx context.Context, rt *osRuntime) {
	if !userdataMounted {
		return
	}
	batteryLogPath = filepath.Join(defaultStateDir, "power", "battery.log")
	last := time.Duration(-1)
	watch := newSleepWatch(rt)
	for ctx.Err() == nil {
		// A hub that is started again holds the watch up for a while: the
		// battery line can wait.
		watch.tick(monoNow())
		if hubOpenFails.Load() >= hubMaxOpenFails {
			watch.hub.recover(monoNow(), "it does not answer", false)
		}
		if now := time.Duration(clockNS(clockBoottime)); last < 0 || now-last >= batteryLogInterval {
			line := batteryLogLine(rt)
			if label := benchTick(now); label != "" {
				line += " " + label
			}
			appendBatteryLog(rt, line)
			last = now
		}
		sleepCtx(ctx, batteryLogPoll)
	}
}

// runUSBOffSuspendTest runs one suspend cycle without anyone pulling the
// cable: it drops the USB port itself and brings it back afterwards.
func runUSBOffSuspendTest(rt *osRuntime, seconds int) {
	usbRoleHeld.Store(true)
	defer func() {
		if err := os.WriteFile(usbRoleModePath, []byte("peripheral"), 0o644); err != nil {
			appendBatteryLog(rt, "suspend-test: usb restore failed: "+err.Error())
		}
		usbRoleHeld.Store(false)
	}()
	time.Sleep(2 * time.Second) // let the console reply leave first
	if err := os.WriteFile(usbRoleModePath, []byte("none"), 0o644); err != nil {
		appendBatteryLog(rt, "suspend-test cancelled: "+err.Error())
		return
	}
	for deadline := time.Now().Add(10 * time.Second); readTrim(usbRuntimeStatusPath) != "suspended" && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	appendBatteryLog(rt, "suspend-test (usb off) entering: usb="+usbPortState())
	_ = runPowerSuspendTest(io.Discard, rt, seconds)
}

// runSleepTest exercises the real auto sleep on the cradle for a while: USB
// off, external power ignored. The charger wakes the SoC more often than it
// would on battery.
func runSleepTest(rt *osRuntime, total time.Duration) {
	usbRoleHeld.Store(true)
	restore := rt.power.allowSleepOnCharger()
	defer func() {
		restore()
		if err := os.WriteFile(usbRoleModePath, []byte("peripheral"), 0o644); err != nil {
			appendBatteryLog(rt, "sleep-test: usb restore failed: "+err.Error())
		}
		usbRoleHeld.Store(false)
	}()
	time.Sleep(2 * time.Second) // let the console reply leave first
	if err := os.WriteFile(usbRoleModePath, []byte("none"), 0o644); err != nil {
		appendBatteryLog(rt, "sleep-test cancelled: "+err.Error())
		return
	}
	start, before := bootTime(), rt.power.Snapshot().SuspendCount
	asleep0 := sleptFor(0, 0, clockNS(clockBoottime), clockNS(clockMonotonic))
	appendBatteryLog(rt, fmt.Sprintf("sleep-test start: %s", total))
	for bootTime().Sub(start) < total {
		time.Sleep(time.Second)
	}
	asleep := sleptFor(0, 0, clockNS(clockBoottime), clockNS(clockMonotonic)) - asleep0
	appendBatteryLog(rt, fmt.Sprintf("sleep-test done: %d suspends, asleep %s of %s; stats: %s",
		rt.power.Snapshot().SuspendCount-before, asleep.Truncate(time.Second),
		bootTime().Sub(start).Truncate(time.Second), suspendStats()))
}

// runUnpluggedSuspendTest waits for the USB cable to be removed (the USB
// controller refuses suspend while connected), then runs suspend cycles
// and logs each to the battery log on userdata.
func runUnpluggedSuspendTest(rt *osRuntime, seconds, cycles int) {
	appendBatteryLog(rt, fmt.Sprintf("suspend-test armed: waiting for unplug, %d cycles of %ds", cycles, seconds))
	deadline := time.Now().Add(10 * time.Minute)
	for readBatteryInfo(defaultPowerSupplyDir).ChargerOnline {
		if time.Now().After(deadline) {
			appendBatteryLog(rt, "suspend-test cancelled: USB still connected after 10 minutes")
			return
		}
		time.Sleep(2 * time.Second)
	}
	appendBatteryLog(rt, "suspend-test: unplugged; "+batteryLogLine(rt))
	for i := 1; i <= cycles; i++ {
		time.Sleep(10 * time.Second)
		if readBatteryInfo(defaultPowerSupplyDir).ChargerOnline {
			appendBatteryLog(rt, "suspend-test stopped: USB connected again")
			return
		}
		// Written first, so a cycle that never resumes still shows up.
		appendBatteryLog(rt, fmt.Sprintf("suspend-test cycle %d/%d entering: usb=%s", i, cycles, usbPortState()))
		_ = runPowerSuspendTest(io.Discard, rt, seconds)
		appendBatteryLog(rt, fmt.Sprintf("suspend-test cycle %d/%d awake: %s", i, cycles, batteryLogLine(rt)))
	}
	appendBatteryLog(rt, "suspend-test done")
}
