//go:build linux

package main

import (
	"testing"
	"time"
)

func feed(d *InputDecoder, evs ...RawInputEvent) []WatchInputEvent {
	var out []WatchInputEvent
	for _, e := range evs {
		out = append(out, d.Feed(e)...)
	}
	return out
}

func kinds(evs []WatchInputEvent) []WatchInputKind {
	var k []WatchInputKind
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return k
}

func TestInputDecoderPointerLifecycle(t *testing.T) {
	d := newInputDecoder("touch")
	d.pointer = true
	var tick time.Duration
	d.monoFn = func() time.Duration { tick += 8 * time.Millisecond; return tick }

	evs := feed(d,
		RawInputEvent{Type: evAbs, Code: absMTTrackingID, Value: 1},
		RawInputEvent{Type: evAbs, Code: absMTPositionX, Value: 200},
		RawInputEvent{Type: evAbs, Code: absMTPositionY, Value: 100},
		RawInputEvent{Type: evSyn, Code: synReport},
		RawInputEvent{Type: evAbs, Code: absMTPositionY, Value: 150},
		RawInputEvent{Type: evSyn, Code: synReport},
		RawInputEvent{Type: evSyn, Code: synReport}, // no movement: nothing
		RawInputEvent{Type: evAbs, Code: absMTPositionY, Value: 260},
		RawInputEvent{Type: evSyn, Code: synReport},
		RawInputEvent{Type: evAbs, Code: absMTTrackingID, Value: -1},
		RawInputEvent{Type: evSyn, Code: synReport},
	)
	want := []WatchInputKind{InputTouchDown, InputTouchMove, InputTouchMove, InputTouchUp, InputSwipe}
	if got := kinds(evs); len(got) != len(want) {
		t.Fatalf("kinds %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("kinds %v, want %v", got, want)
			}
		}
	}
	if evs[0].X != 200 || evs[0].Y != 100 || evs[2].Y != 260 || evs[2].DY != 160 {
		t.Fatalf("coordinates: %+v", evs)
	}
	if !evs[4].Derived || evs[4].Direction != "down" || evs[3].Derived {
		t.Fatalf("legacy swipe must be marked Derived, the pointer up must not: %+v", evs[3:])
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].Mono <= evs[i-1].Mono-1 { // monotonic, never from wall-clock stamps
			t.Fatalf("mono not increasing: %v then %v", evs[i-1].Mono, evs[i].Mono)
		}
	}

	// A tap in pointer mode is down, up, then the derived tap.
	evs = feed(d,
		RawInputEvent{Type: evKey, Code: btnTouch, Value: 1},
		RawInputEvent{Type: evAbs, Code: absX, Value: 50},
		RawInputEvent{Type: evAbs, Code: absY, Value: 60},
		RawInputEvent{Type: evSyn, Code: synReport},
		RawInputEvent{Type: evKey, Code: btnTouch, Value: 0},
		RawInputEvent{Type: evSyn, Code: synReport},
	)
	if got := kinds(evs); len(got) != 3 || got[0] != InputTouchDown || got[1] != InputTouchUp || got[2] != InputTap || !evs[2].Derived {
		t.Fatalf("tap sequence: %v", got)
	}
}

func TestInputDecoderLegacyModeUnchanged(t *testing.T) {
	d := newInputDecoder("touch") // pointer mode off
	evs := feed(d,
		RawInputEvent{Type: evKey, Code: btnTouch, Value: 1},
		RawInputEvent{Type: evAbs, Code: absX, Value: 50},
		RawInputEvent{Type: evAbs, Code: absY, Value: 60},
		RawInputEvent{Type: evSyn, Code: synReport},
		RawInputEvent{Type: evAbs, Code: absY, Value: 200},
		RawInputEvent{Type: evSyn, Code: synReport},
		RawInputEvent{Type: evKey, Code: btnTouch, Value: 0},
		RawInputEvent{Type: evSyn, Code: synReport},
	)
	if len(evs) != 1 || evs[0].Kind != InputSwipe || evs[0].Derived {
		t.Fatalf("legacy decoding changed: %+v", evs)
	}
}

func TestInputDecoderCrownDeduplicatesWheelAndHiRes(t *testing.T) {
	d := newInputDecoder("crown")
	d.pointer = true
	at := func(us int64, code uint16, v int32) RawInputEvent {
		return RawInputEvent{Sec: 5, Usec: us, Type: evRel, Code: code, Value: v}
	}
	// The kernel reports one notch as REL_WHEEL_HI_RES then REL_WHEEL: one crown event.
	evs := feed(d, at(100, relWheelHiRes, 120), at(150, relWheel, 1))
	if len(evs) != 1 || evs[0].Delta != 1 || evs[0].Raw != 120 {
		t.Fatalf("hi-res then wheel: %+v", evs)
	}
	// The other order works the same.
	evs = feed(d, at(400000, relWheel, 1), at(400100, relWheelHiRes, 120))
	if len(evs) != 1 || evs[0].Delta != 1 {
		t.Fatalf("wheel then hi-res: %+v", evs)
	}
	// Two separate notches 200 ms apart count twice.
	evs = feed(d, at(900000, relWheel, 1), at(1100000, relWheel, 1))
	if len(evs) != 2 {
		t.Fatalf("separate notches merged: %+v", evs)
	}
	// Fractional hi-res steps are delivered with Raw in pointer mode, Delta 0 until a detent completes.
	d2 := newInputDecoder("crown")
	d2.pointer = true
	evs = feed(d2, RawInputEvent{Sec: 9, Type: evRel, Code: relWheelHiRes, Value: 40})
	if len(evs) != 1 || evs[0].Delta != 0 || evs[0].Raw != 40 {
		t.Fatalf("fractional step: %+v", evs)
	}
}

func TestInputManagerMarksEventsThatWokeTheScreen(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, nil)
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	pm.now = func() time.Time { return base.Add(10 * time.Second) }
	pm.lastActivity = base
	_ = pm.Step()
	if pm.State() != PowerOff {
		t.Fatalf("setup: state %s", pm.State())
	}
	im := newInputManager(t.TempDir(), t.TempDir(), pm, newRingLog(32, ""))
	var got []WatchInputEvent
	im.OnEvent(func(ev WatchInputEvent) { got = append(got, ev) })

	im.Emit(WatchInputEvent{Kind: InputTouchDown, Device: "touch", X: 10, Y: 10})
	im.Emit(WatchInputEvent{Kind: InputTouchMove, Device: "touch", X: 10, Y: 30})
	if len(got) != 2 || !got[0].Woke || got[1].Woke {
		t.Fatalf("only the first touch should be marked: %+v", got)
	}
	if got[0].Mono == 0 {
		t.Fatal("events must carry a monotonic stamp")
	}
	// Pointer events stay out of the recent list (and so out of the log flood).
	if r := im.Recent(); len(r) != 0 {
		t.Fatalf("pointer events leaked into recent: %+v", r)
	}
	// Virtual (CLI) events are never "woke".
	got = nil
	im.Emit(WatchInputEvent{Kind: InputTap, Device: "virtual", X: 1, Y: 1})
	if len(got) != 1 || got[0].Woke {
		t.Fatalf("virtual event marked woke: %+v", got)
	}
}
