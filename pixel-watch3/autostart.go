//go:build linux

package main

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"time"
)

const (
	autostartDelay       = 20 * time.Second
	autostartStepTimeout = 90 * time.Second
	autostartStepGap     = time.Second
)

// autostartSteps is the console bring-up sequence that RAM sessions ran by
// hand, for an image that boots without a host (spellbound.autostart=1).
// It loads stock vendor modules and starts the display, the MCU and the BLE
// companion link. The only persistent writes go to the SpellboundOS state
// directory on userdata (pairing key, settings), mounted by init.
var autostartSteps = [][]string{
	{"diag", "insmod", "rtc-pm8xxx.ko", "cqhci.ko", "sdhci-msm.ko", "sw5100_bms.ko", "google-bms.ko", "google-battery.ko"},
	{"diag", "insmod", "i2c-msm-geni.ko", "msm_gpi.ko", "pm8941-pwrkey.ko", "qcom-pon.ko", "dispcc-monaco.ko",
		"panel_event_notifier.ko", "mcu_transport.ko", "mcu_display.ko", "wear_touch_interface.ko",
		"touch_nt383x0.ko", "msm_drm.ko", "dsi_display0=qcom,mdss_dsi_wj014sgm_amoled_14_cmd:"},
	{"display", "reinit"},
	{"diag", "h5-sensors", "--mcu-fw", "auto"},
	// The charging policy, PixArt crown and Broadcom Bluetooth drivers ship
	// only in the stock vendor_dlkm, which h5-sensors mounts read-only.
	// Without google-charger's votes the PMIC charger stays disabled on USB
	// power ("Not charging", 0 mA into the battery).
	{"diag", "insmod-vendor", "google-charger.ko", "pat9xxx.ko", "nitrous.ko", "msm_geni_serial.ko", "qcom-cpufreq-hw.ko"},
	// The vibration motor (Cirrus Logic CS40L26) also ships only in vendor_dlkm.
	// Without it the haptics manager, probed at boot, stays on its software
	// stand-in and nothing buzzes (day test of v66: notifications were silent).
	// It is a step of its own so a failure cannot hold back the crown or BLE.
	{"diag", "insmod-vendor", "cs40l26-i2c.ko"},
	{"haptics", "reinit"},
	{"power", "cpu", "schedutil"},
	// BLE companion link with the pairing key kept in the state directory.
	{"companion", "ble-autostart"},
	// Every driver we use is loaded now: drop the bootloader's clock and bus
	// votes, without which the SoC never sleeps (see sync_state.go).
	{"power", "sync-state", "apply", "all"},
	// Sleep the way stock Wear OS does, so the oscillator can stop too.
	{"power", "deep-idle", "boot"},
	// SoC sleep counters for the battery log, to check that it does sleep.
	{"diag", "debugfs"},
	{"diag", "insmod-vendor", "qcom_stats.ko"},
	// Audio takes about 10 s to start, too long for somebody who wants to
	// dictate or answer. Last, so the watch is already usable meanwhile; if it
	// fails, the first dictation or call tries again.
	{"audio", "warm"},
}

func autostartEnabled(cmdline string) bool {
	for _, arg := range strings.Fields(cmdline) {
		if arg == "spellbound.autostart=1" {
			return true
		}
	}
	return false
}

// runAutostart executes the bring-up steps in order and records a summary
// line per step in the system log (`sys log`).
func runAutostart(rt *osRuntime) {
	// Console sessions started the bring-up ~20 s after boot, once the
	// boot-time module stage had settled; keep that timing.
	time.Sleep(autostartDelay)
	run := func(args []string) error { return runWithRuntime(new(bytes.Buffer), args, rt) }
	runAutostartSteps(autostartSteps, run, func(format string, args ...any) {
		rt.logs.Log("notice", "autostart", format, args...)
	})
	ctx := rt.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if rt.power != nil {
		lastResume := clockNS(clockBoottime)
		rt.power.SetSleepHooks(func() { scheduleRTCWake(rt) }, func(slept time.Duration, reason string) {
			now := clockNS(clockBoottime)
			awake := time.Duration(now-lastResume) - slept
			lastResume = now
			appendBatteryLog(rt, wakeLogLine(slept, awake, reason))
		})
	}
	go runFitnessService(ctx, rt)
	go runFuelGauge(ctx, rt)
	go runBatteryLog(ctx, rt)
	go runUSBRoleSwitch(ctx, rt)
}

// goroutineDump returns the stacks of all goroutines, to find a stuck step.
func goroutineDump() string {
	buf := make([]byte, 1<<20)
	return string(buf[:runtime.Stack(buf, true)])
}

func runAutostartSteps(steps [][]string, run func([]string) error, logf func(string, ...any)) {
	runAutostartStepsTimeout(steps, run, logf, autostartStepTimeout, autostartStepGap)
}

// runAutostartStepsTimeout bounds each step: a step that does not return in
// time is left running and the sequence moves on, so one stuck driver call
// cannot keep the rest of the device down.
func runAutostartStepsTimeout(steps [][]string, run func([]string) error, logf func(string, ...any), timeout, gap time.Duration) {
	for i, step := range steps {
		if i > 0 {
			time.Sleep(gap)
		}
		start := time.Now()
		name := strings.Join(step[:min(len(step), 3)], " ")
		done := make(chan error, 1)
		go func(step []string) { done <- run(step) }(step)
		select {
		case err := <-done:
			if err != nil {
				logf("step %q failed after %s: %v", name, time.Since(start).Truncate(time.Millisecond), err)
				continue
			}
			logf("step %q done in %s", name, time.Since(start).Truncate(time.Millisecond))
		case <-time.After(timeout):
			logf("step %q still running after %s; continuing (diag goroutines shows where)", name, timeout)
		}
	}
	logf("bring-up complete")
}
