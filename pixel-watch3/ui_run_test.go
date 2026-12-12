//go:build linux

package main

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestFlashlightKeepsScreenLitAndRestoresBrightness(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("flashlight")
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got != 100 {
		t.Fatalf("flashlight should run at full brightness, got %d", got)
	}
	if fx.rt.store.Config().ActiveBrightness != 80 {
		t.Fatal("the flashlight must not touch the stored brightness")
	}
	fx.tap(204, 204)
	if s := fx.snap(); s.Route == routeApps+"flashlight" {
		t.Fatalf("tap should turn the flashlight off: %+v", s)
	}
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got != 80 {
		t.Fatalf("brightness should return to 80 after the flashlight, got %d", got)
	}
	// Leaving by any other way restores it too.
	fx.open("flashlight")
	fx.button("crown", false)
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got != 80 {
		t.Fatalf("home button should restore brightness, got %d", got)
	}
	// A screen that goes dark takes the flashlight down with it.
	fx.open("flashlight")
	fx.ui.mu.Lock()
	fx.ui.screenWentOffLocked()
	work := fx.ui.takePostLocked()
	fx.ui.mu.Unlock()
	for _, fn := range work {
		fn()
	}
	if s := fx.snap(); s.Route == routeApps+"flashlight" {
		t.Fatal("flashlight must not survive the screen turning off")
	}
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got != 80 {
		t.Fatalf("brightness not restored after screen off, got %d", got)
	}
}

func TestAnimationsAdvanceOnTheMonotonicClockAndFinish(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.ui.manual = true
	fx.ui.mu.Lock()
	fx.ui.openSheetLocked(sheetQS, true)
	fx.ui.mu.Unlock()
	var last float64 = -1
	for i := 0; i < 20; i++ {
		fx.advance(16 * time.Millisecond)
		fx.ui.mu.Lock()
		fx.ui.stepFrameLocked(fx.now)
		p := fx.ui.navS.sheetP
		fx.ui.mu.Unlock()
		if p < last-1e-9 {
			t.Fatalf("sheet progress went backwards: %f -> %f", last, p)
		}
		last = p
	}
	if last != 1 {
		t.Fatalf("shade should be fully open after its duration, progress %f", last)
	}
	if fx.snap().Animating {
		t.Fatal("no tween should remain")
	}
}

func TestReducedMotionSkipsTransitions(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.ui.manual = true
	fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.UIReducedMotion = true; return nil })
	fx.ui.mu.Lock()
	fx.ui.refreshDataLocked()
	fx.ui.layoutLocked() // picks up the preference
	fx.ui.openSheetLocked(sheetQS, true)
	p := fx.ui.navS.sheetP
	fx.ui.mu.Unlock()
	if p != 1 {
		t.Fatalf("with reduced motion the shade must open at once, progress %f", p)
	}
}

func TestRunLoopStaysIdleWhileScreenIsOff(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.rt.power.ApplyConfig(PowerConfig{DimTimeout: 10 * time.Millisecond, ScreenOffTimeout: 20 * time.Millisecond, SuspendTimeout: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = fx.ui.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(60 * time.Millisecond)
	if err := fx.rt.power.Step(); err != nil {
		t.Fatal(err)
	}
	if st := fx.rt.power.State(); st != PowerOff {
		t.Fatalf("expected the screen off, power state %s", st)
	}
	time.Sleep(1200 * time.Millisecond) // one off-poll: reconciles state
	frames := fx.rt.display.Info().FramesDrawn
	time.Sleep(2500 * time.Millisecond)
	if got := fx.rt.display.Info().FramesDrawn; got != frames {
		t.Fatalf("shell drew %d frames while the screen was off", got-frames)
	}
}

// Hammer input, rendering, configuration and bus events from several
// goroutines while the frame loop runs. Run with -race.
func TestShellConcurrencyUnderLoad(t *testing.T) {
	fx := newUIFixture(t, 408)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = fx.ui.Run(ctx); close(done) }()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	time.AfterFunc(600*time.Millisecond, func() { close(stop) })
	run := func(fn func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					fn(i)
				}
			}
		}()
	}
	run(func(i int) {
		switch i % 4 {
		case 0:
			emitDrag(fx.rt.input, 200, 40, 200, 300, 80*time.Millisecond)
		case 1:
			emitDrag(fx.rt.input, 300, 200, 60, 200, 80*time.Millisecond)
		case 2:
			fx.rt.input.Emit(WatchInputEvent{Kind: InputButton, Button: "side", Device: "keys"})
		default:
			fx.rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 204, Y: 204, Device: "virtual"})
		}
	})
	run(func(i int) {
		_ = fx.ui.Render()
		fx.ui.Snapshot()
	})
	run(func(i int) {
		fx.rt.store.UpdateConfig(func(c *OSConfig) error {
			c.HighContrast = i%2 == 0
			c.TextScale = textScaleSteps[i%len(textScaleSteps)]
			return nil
		})
	})
	run(func(i int) {
		fx.rt.bus.Publish(OSEvent{Topic: "notification", Type: "like", Source: "nostr", Payload: map[string]any{"author": "x"}})
		time.Sleep(5 * time.Millisecond)
	})
	wg.Wait()
	cancel()
	<-done
}

func TestCrownNormaliserDeadZoneDirectionAndRate(t *testing.T) {
	var c crownNorm
	now := time.Second
	// Off does nothing.
	if px := c.feed(WatchInputEvent{Delta: 3}, now, crownOff); px != 0 {
		t.Fatalf("crown off moved %f", px)
	}
	// A brush below the dead zone does nothing, accumulated fractions add up.
	if px := c.feed(WatchInputEvent{Raw: 10}, now, crownNormal); px != 0 {
		t.Fatalf("a brush of the crown moved %f", px)
	}
	if px := c.feed(WatchInputEvent{Raw: 30}, now+10*time.Millisecond, crownNormal); px <= 0 {
		t.Fatalf("accumulated turn should move, got %f", px)
	}
	// Reversing drops what was left over.
	c = crownNorm{}
	c.feed(WatchInputEvent{Raw: 20}, now, crownNormal)
	if px := c.feed(WatchInputEvent{Raw: -20}, now+10*time.Millisecond, crownNormal); px > 0 {
		t.Fatalf("direction change produced a phantom step forward: %f", px)
	}
	// A violent spin is capped per event and per second.
	c = crownNorm{}
	var total float64
	for i := 0; i < 400; i++ {
		px := c.feed(WatchInputEvent{Delta: 20}, now+time.Duration(i)*2*time.Millisecond, crownHigh)
		if px > crownProfiles[crownHigh].maxEvent+1e-9 {
			t.Fatalf("event cap exceeded: %f", px)
		}
		total += px
	}
	if total > crownProfiles[crownHigh].maxPerSec*1.01 {
		t.Fatalf("rate cap exceeded within one second: %f px", total)
	}
	// Low is gentler than high for the same turn.
	var lo, hi crownNorm
	pl := lo.feed(WatchInputEvent{Delta: 1}, now, crownLow)
	ph := hi.feed(WatchInputEvent{Delta: 1}, now, crownHigh)
	if !(pl > 0 && ph > pl) {
		t.Fatalf("sensitivity presets out of order: low=%f high=%f", pl, ph)
	}
}

func TestCrownScrollsOnlyWhenEnabledAndNeverNavigates(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("settings")
	for i := 0; i < 10; i++ {
		fx.rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: 3, Device: "crown"})
	}
	if s := fx.snap(); s.ScrollOffset != 0 || s.Screen != "settings" {
		t.Fatalf("the crown is off by default and must not scroll or navigate: %+v", s)
	}
	fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.CrownMode = crownNormal; return nil })
	for i := 0; i < 10; i++ {
		fx.advance(50 * time.Millisecond)
		fx.rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: 1, Device: "crown"})
	}
	fx.ui.mu.Lock()
	fx.ui.manual = true
	for i := 0; i < 40; i++ {
		fx.now += 16 * time.Millisecond
		fx.ui.stepFrameLocked(fx.now)
	}
	fx.ui.mu.Unlock()
	if s := fx.snap(); s.ScrollOffset <= 0 || s.Screen != "settings" {
		t.Fatalf("with the crown on, rotation should scroll the list: %+v", s)
	}
	// It never changes brightness.
	if got := fx.rt.store.Config().ActiveBrightness; got != 80 {
		t.Fatalf("crown changed brightness to %d", got)
	}
}

func TestRunLoopIsQuietInTheAlwaysOnState(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.rt.power.mu.Lock()
	fx.rt.power.state = PowerDim
	fx.rt.power.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = fx.ui.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(1300 * time.Millisecond) // first frame and the first idle poll
	frames := fx.rt.display.Info().FramesDrawn
	time.Sleep(3 * time.Second)
	if got := fx.rt.display.Info().FramesDrawn - frames; got > 0 {
		t.Fatalf("the always-on face redrew %d times in 3 s with nothing changing", got)
	}
}
