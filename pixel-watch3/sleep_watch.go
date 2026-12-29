//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The sleep watch notices a watch that should be asleep and is not. On
// 2026-12-28 every suspend stopped at 17:05 and the watch burned 40 mA in the
// dark until it was empty, six hours later. The sensor hub had gone silent in
// the same minute. Its driver (autobahn_drv_suspend_noirq) answers -EBUSY for
// as long as the hub holds its signal line up, so a hub that hangs with the
// line up keeps the SoC awake for good. The reason was only in the RAM log,
// which the empty battery took with it: now it goes to the battery log, and
// the hub is started again the way every boot starts it.

const (
	// sleepStuckAfter is how long the watch may stay awake in the dark. The
	// longest legitimate wake lock is 20 s.
	sleepStuckAfter = 2 * time.Minute
	// sleepStuckRepeat is how often a state that lasts is logged again.
	sleepStuckRepeat = 30 * time.Minute
	// sleepStepStale: the power loop runs at least once a second.
	sleepStepStale = time.Minute

	// hubSPIDevice is the sensor hub in the kernel's suspend statistics.
	hubSPIDevice     = "spi1.0"
	hubForceSuspend  = "/sys/bus/spi/devices/spi1.0/force_suspend"
	hubFirmwareDir   = "/lib/firmware"
	hubCommsDir      = "/sys/devices/virtual/nanohub/nanohub_comms"
	hubWriteTimeout  = 25 * time.Second
	hubSettle        = 2 * time.Second
	hubSessionWait   = 15 * time.Second
	hubRetryAfter    = 3 * time.Minute
	hubMaxRestarts   = 2
	hubForgetAfter   = 6 * time.Hour
	hubMaxOpenFails  = 4
	hubMinRefusals   = 2
	hubRestartLock   = time.Minute
	hubHungGoroutine = "power/stuck.txt"
)

// sleepView is what the sleep watch needs to know of the power manager.
type sleepView struct {
	dark     bool // the screen is off, auto sleep is on and no charger holds it
	suspends int
	stepAge  time.Duration // since the power loop last ran
	locks    []string
}

func (p *PowerManager) sleepView() sleepView {
	p.mu.Lock()
	defer p.mu.Unlock()
	v := sleepView{suspends: p.suspendCount}
	if p.lastStep > 0 {
		v.stepAge = p.mono() - p.lastStep
	}
	external := (p.battery.Charging || p.battery.ChargerOnline) && !p.cfg.SuspendWhileCharging
	v.dark = (p.state == PowerOff || p.state == PowerSuspended) && p.cfg.AutoSuspend && p.battery.Present && !external
	for _, l := range p.wakeLocks {
		v.locks = append(v.locks, l.Owner+"/"+strings.ReplaceAll(l.Reason, " ", "-"))
	}
	return v
}

// suspendRefusals are the kernel's own counters.
type suspendRefusals struct {
	fail             int
	dev, errno, step string
}

func readSuspendRefusals(dir string) suspendRefusals {
	last := func(name string) string { return strings.Join(strings.Fields(readTrim(filepath.Join(dir, name))), ",") }
	r := suspendRefusals{dev: last("last_failed_dev"), errno: last("last_failed_errno"), step: last("last_failed_step")}
	r.fail, _ = strconv.Atoi(readTrim(filepath.Join(dir, "fail")))
	return r
}

// sleepWatch is driven by tick; its clock stops while the SoC is suspended.
type sleepWatch struct {
	view     func() sleepView
	refusals func() suspendRefusals
	log      func(string)
	dump     func() // the power loop itself is stuck: keep the goroutines
	hub      *hubKeeper

	started  bool
	since    time.Duration // awake in the dark since
	suspends int
	fail0    int
	reported time.Duration
	dumped   bool
}

func (w *sleepWatch) tick(now time.Duration) {
	v := w.view()
	if !w.started || !v.dark || v.suspends != w.suspends {
		if w.reported != 0 && w.started {
			w.log(fmt.Sprintf("sleep watch: over after %s", (now - w.since).Truncate(time.Second)))
		}
		w.started, w.since, w.suspends, w.reported = true, now, v.suspends, 0
		w.fail0 = w.refusals().fail
		return
	}
	awake := now - w.since
	if awake < sleepStuckAfter {
		return
	}
	r := w.refusals()
	refused := r.fail - w.fail0
	if w.reported == 0 || now-w.reported >= sleepStuckRepeat {
		w.reported = now
		line := fmt.Sprintf("sleep watch: awake %s in the dark, suspends refused=%d", awake.Truncate(time.Second), refused)
		if refused > 0 {
			line += fmt.Sprintf(" by=%s errno=%s step=%s", nonEmpty(r.dev, "-"), nonEmpty(r.errno, "-"), nonEmpty(r.step, "-"))
		}
		w.log(fmt.Sprintf("%s locks=%v step_age=%s", line, v.locks, v.stepAge.Truncate(time.Second)))
		if v.stepAge >= sleepStepStale && !w.dumped {
			w.dumped = true
			w.dump()
		}
	}
	if refused >= hubMinRefusals && r.dev == hubSPIDevice {
		w.hub.recover(now, "it refuses every suspend", true)
	}
}

// hubKeeper starts a hung sensor hub again, twice at most, and then lets the
// watch sleep without it.
type hubKeeper struct {
	restart func() error
	force   func() error
	log     func(string)

	tries  int
	last   time.Duration
	forced bool
}

// recover acts if it is time to; blocksSleep says that the hub keeps the watch
// awake, so that giving up on it means sleeping past it.
func (k *hubKeeper) recover(now time.Duration, why string, blocksSleep bool) {
	if k.tries > 0 {
		if now-k.last < hubRetryAfter {
			return
		}
		if now-k.last >= hubForgetAfter {
			k.tries = 0
		}
	}
	if k.tries >= hubMaxRestarts {
		if blocksSleep && !k.forced {
			k.forced = true
			k.log(fmt.Sprintf("sensor hub: given up on until the next boot, sleeping without its consent (%s)", errText(k.force())))
		}
		return
	}
	k.tries++
	k.last = now
	k.log(fmt.Sprintf("sensor hub: restarting (%s), try %d", why, k.tries))
	k.log(fmt.Sprintf("sensor hub: restart %s", errText(k.restart())))
}

func errText(err error) string {
	if err == nil {
		return "ok"
	}
	return "failed: " + err.Error()
}

// hubGeneration counts the restarts: a session opened before one is dead, and
// the hub needs its registry again.
var hubGeneration atomic.Int64

// hubOpenFails counts the sessions the fitness service could not open in a row.
var hubOpenFails atomic.Int32

// hubFirmwareRequest is what download_firmware wants: "<file> <offset>".
func hubFirmwareRequest() (string, error) {
	name := readAttribute(hubCommsDir, "firmware_name")
	if name == "" {
		return "", errors.New("the hub names no firmware")
	}
	off, _, err := findMCUFirmwarePayloadOffset(filepath.Join(hubFirmwareDir, name))
	if err != nil {
		return "", err
	}
	if off == 0 {
		return name + "\n", nil
	}
	return fmt.Sprintf("%s %d\n", name, off), nil
}

// writeFileTimeout gives up on a driver that does not return; the write is
// left running.
func writeFileTimeout(path, data string, limit time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- os.WriteFile(path, []byte(data), 0o644) }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		return fmt.Errorf("no answer in %s", limit)
	}
}

// restartSensorHub resets the hub and loads its firmware, as at boot. The
// fitness service lets go of its session first and opens a new one after.
func restartSensorHub(rt *osRuntime) error {
	req, err := hubFirmwareRequest()
	if err != nil {
		return err
	}
	if rt != nil && rt.power != nil {
		defer rt.power.ReleaseWakeLock(rt.power.AcquireWakeLock("sensor-hub", "restart", hubRestartLock))
	}
	usfSessionWaiters.Add(1)
	defer usfSessionWaiters.Add(-1)
	// A session stuck in the dead driver never lets go: go on without it.
	for deadline := time.Now().Add(hubSessionWait); ; time.Sleep(50 * time.Millisecond) {
		if usfSessionMu.TryLock() {
			defer usfSessionMu.Unlock()
			break
		}
		if time.Now().After(deadline) {
			break
		}
	}
	// Whatever comes of it, the old session is worth nothing any more.
	defer hubGeneration.Add(1)
	if err := writeFileTimeout(filepath.Join(hubCommsDir, "download_firmware"), req, hubWriteTimeout); err != nil {
		return err
	}
	time.Sleep(hubSettle)
	hubOpenFails.Store(0)
	return nil
}

func newSleepWatch(rt *osRuntime) *sleepWatch {
	log := func(line string) {
		appendBatteryLog(rt, line)
		if rt.logs != nil {
			rt.logs.Log("warn", "power", "%s", line)
		}
	}
	return &sleepWatch{
		view:     rt.power.sleepView,
		refusals: func() suspendRefusals { return readSuspendRefusals(suspendStatsDir) },
		log:      log,
		dump: func() {
			_ = os.WriteFile(filepath.Join(defaultStateDir, hubHungGoroutine), []byte(goroutineDump()), 0o600)
		},
		hub: &hubKeeper{
			restart: func() error { return restartSensorHub(rt) },
			force:   func() error { return writeFileTimeout(hubForceSuspend, "1", 5*time.Second) },
			log:     log,
		},
	}
}
