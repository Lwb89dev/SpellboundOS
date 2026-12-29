//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type sleepWatchRig struct {
	w        *sleepWatch
	v        sleepView
	r        suspendRefusals
	lines    []string
	restarts int
	forced   int
	dumps    int
	fail     error
	now      time.Duration
}

func newSleepWatchRig() *sleepWatchRig {
	g := &sleepWatchRig{v: sleepView{dark: true}}
	log := func(l string) { g.lines = append(g.lines, l) }
	g.w = &sleepWatch{
		view:     func() sleepView { return g.v },
		refusals: func() suspendRefusals { return g.r },
		log:      log,
		dump:     func() { g.dumps++ },
		hub: &hubKeeper{
			restart: func() error { g.restarts++; return g.fail },
			force:   func() error { g.forced++; return nil },
			log:     log,
		},
	}
	return g
}

// run lets d of awake time pass; each tick may change the rig first.
func (g *sleepWatchRig) run(d time.Duration, each func()) {
	for end := g.now + d; g.now < end; g.now += batteryLogPoll {
		if each != nil {
			each()
		}
		g.w.tick(g.now)
	}
}

func (g *sleepWatchRig) refuse(dev string) func() {
	return func() {
		g.r.fail++
		g.r.dev, g.r.errno, g.r.step = dev, "-16", "suspend_noirq"
	}
}

// The evening of 2026-12-28: every suspend refused by the hub.
func TestSleepWatchRestartsHungHub(t *testing.T) {
	g := newSleepWatchRig()
	g.r = suspendRefusals{fail: 3, dev: hubSPIDevice}
	g.run(sleepStuckAfter+10*time.Second, g.refuse(hubSPIDevice))
	if g.restarts != 1 || g.forced != 0 {
		t.Fatalf("restarts=%d forced=%d", g.restarts, g.forced)
	}
	if all := strings.Join(g.lines, "\n"); !strings.Contains(all, "by=spi1.0 errno=-16 step=suspend_noirq") {
		t.Fatalf("the reason is not in the log:\n%s", all)
	}
	// The restart did not help: one more try, then sleep without the hub.
	g.run(hubRetryAfter+10*time.Second, g.refuse(hubSPIDevice))
	if g.restarts != 2 || g.forced != 0 {
		t.Fatalf("restarts=%d forced=%d", g.restarts, g.forced)
	}
	g.run(2*time.Hour, g.refuse(hubSPIDevice))
	if g.restarts != hubMaxRestarts || g.forced != 1 {
		t.Fatalf("restarts=%d forced=%d", g.restarts, g.forced)
	}
	if len(g.lines) > 14 {
		t.Fatalf("%d lines in two hours:\n%s", len(g.lines), strings.Join(g.lines, "\n"))
	}
}

func TestSleepWatchLeavesHealthyWatchAlone(t *testing.T) {
	g := newSleepWatchRig()
	// It sleeps every minute; the hub refuses now and then (3 in 13 hours).
	n := 0
	g.run(3*time.Hour, func() {
		if n++; n%30 == 0 {
			g.v.suspends++
		}
		if n%500 == 0 {
			g.refuse(hubSPIDevice)()
		}
	})
	// Lit, or on the charger.
	g.v.dark = false
	g.run(3*time.Hour, g.refuse(hubSPIDevice))
	if g.restarts != 0 || len(g.lines) != 0 {
		t.Fatalf("restarts=%d lines=%v", g.restarts, g.lines)
	}
}

// Held awake by something else: said once, with who, and the hub is left alone.
func TestSleepWatchNamesOtherCauses(t *testing.T) {
	g := newSleepWatchRig()
	g.v.locks = []string{"cli/cli"}
	g.v.stepAge = 5 * time.Minute
	g.r = suspendRefusals{fail: 2, dev: hubSPIDevice} // old news
	g.run(10*time.Minute, nil)
	if g.restarts != 0 || g.dumps != 1 || len(g.lines) != 1 || !strings.Contains(g.lines[0], "locks=[cli/cli] step_age=5m0s") {
		t.Fatalf("restarts=%d dumps=%d lines=%v", g.restarts, g.dumps, g.lines)
	}
	g.v.suspends++
	g.run(4*time.Second, nil)
	if len(g.lines) != 2 || !strings.Contains(g.lines[1], "over after") {
		t.Fatalf("lines=%v", g.lines)
	}
	g.run(sleepStuckAfter+4*time.Second, g.refuse("a600000.ssusb"))
	if g.restarts != 0 {
		t.Fatal("restarted the hub for another device")
	}
}

func TestHubKeeperForgetsOldRestarts(t *testing.T) {
	g := newSleepWatchRig()
	g.fail = errors.New("no answer in 25s")
	k := g.w.hub
	k.recover(time.Hour, "it does not answer", false)
	k.recover(time.Hour+hubRetryAfter, "it does not answer", false)
	k.recover(2*time.Hour, "it does not answer", false)
	if g.restarts != 2 || g.forced != 0 {
		t.Fatalf("restarts=%d forced=%d", g.restarts, g.forced)
	}
	k.recover(2*time.Hour+hubForgetAfter, "it does not answer", false)
	if g.restarts != 3 || !strings.Contains(strings.Join(g.lines, "\n"), "restart failed: no answer in 25s") {
		t.Fatalf("restarts=%d lines=%v", g.restarts, g.lines)
	}
}

func TestReadSuspendRefusals(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{"fail": "3\n", "last_failed_dev": "spi1.0\n\n", "last_failed_errno": "-16\n0\n", "last_failed_step": "suspend_noirq\n\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := suspendRefusals{fail: 3, dev: "spi1.0", errno: "-16,0", step: "suspend_noirq"}
	if got := readSuspendRefusals(dir); got != want {
		t.Fatalf("got %+v", got)
	}
}

func TestSleepViewFollowsThePowerManager(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, wakingBackend{}, nil)
	pm.SetSleepHooks(func() {}, nil)
	if pm.sleepView().dark {
		t.Fatal("dark while the screen is lit")
	}
	pm.AcquireWakeLock("nostr-sync", "relay poll", time.Minute)
	pm.mu.Lock()
	pm.lastActivity = pm.now().Add(-time.Minute)
	pm.mu.Unlock()
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if v := pm.sleepView(); !v.dark || v.suspends != 0 || len(v.locks) != 1 || v.locks[0] != "nostr-sync/relay-poll" {
		t.Fatalf("view %+v", v)
	}
	pm.mu.Lock()
	pm.cfg.AutoSuspend = false
	pm.mu.Unlock()
	if pm.sleepView().dark {
		t.Fatal("dark counts with auto sleep off")
	}
}

// The watch must not wake lit, nor lose its dark state, now that the suspend
// timeout is close to the screen's.
func TestStoredTimeoutsMoveToTheShortOnes(t *testing.T) {
	for in, want := range map[[2]int]int{{5, 20}: 8, {15, 45}: 18, {30, 90}: 33, {60, 180}: 63, {5, 12}: 12, {15, 0}: 18} {
		c := defaultOSConfig()
		c.ScreenOffTimeoutSec, c.SuspendTimeoutSec = in[0], in[1]
		if got := c.toPowerConfig().SuspendTimeout; got != time.Duration(want)*time.Second {
			t.Errorf("off %d s, suspend %d s: %s, want %d s", in[0], in[1], got, want)
		}
	}
}
