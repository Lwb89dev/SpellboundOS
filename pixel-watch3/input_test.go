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

func TestInputDecoderTouchTapAndSwipe(t *testing.T) {
	dec := newInputDecoder("touchscreen")
	emitAll := func(events ...RawInputEvent) []WatchInputEvent {
		var out []WatchInputEvent
		for _, e := range events {
			out = append(out, dec.Feed(e)...)
		}
		return out
	}

	// Short touch -> tap
	got := emitAll(
		RawInputEvent{Sec: 100, Type: evAbs, Code: absMTTrackingID, Value: 1},
		RawInputEvent{Sec: 100, Type: evAbs, Code: absMTPositionX, Value: 200},
		RawInputEvent{Sec: 100, Type: evAbs, Code: absMTPositionY, Value: 210},
		RawInputEvent{Sec: 100, Type: evSyn, Code: synReport, Value: 0},
		RawInputEvent{Sec: 100, Usec: 50000, Type: evAbs, Code: absMTPositionX, Value: 205},
		RawInputEvent{Sec: 100, Usec: 50000, Type: evAbs, Code: absMTTrackingID, Value: -1},
		RawInputEvent{Sec: 100, Usec: 50000, Type: evSyn, Code: synReport, Value: 0},
	)
	if len(got) != 1 || got[0].Kind != InputTap || got[0].X != 205 || got[0].Y != 210 {
		t.Fatalf("expected single tap at (205,210), got %+v", got)
	}

	// Drag upward -> swipe up
	got = emitAll(
		RawInputEvent{Sec: 101, Type: evKey, Code: btnTouch, Value: 1},
		RawInputEvent{Sec: 101, Type: evAbs, Code: absX, Value: 200},
		RawInputEvent{Sec: 101, Type: evAbs, Code: absY, Value: 320},
		RawInputEvent{Sec: 101, Type: evSyn, Code: synReport, Value: 0},
		RawInputEvent{Sec: 101, Usec: 90000, Type: evAbs, Code: absY, Value: 120},
		RawInputEvent{Sec: 101, Usec: 90000, Type: evKey, Code: btnTouch, Value: 0},
		RawInputEvent{Sec: 101, Usec: 90000, Type: evSyn, Code: synReport, Value: 0},
	)
	if len(got) != 1 || got[0].Kind != InputSwipe || got[0].Direction != "up" || got[0].DY != -200 {
		t.Fatalf("expected swipe up (dy=-200), got %+v", got)
	}
}

func TestInputDecoderCrownAndLongPressButton(t *testing.T) {
	dec := newInputDecoder("crown-keys")

	// Hi-res crown wheel accumulates 120 ticks per detent.
	if evs := dec.Feed(RawInputEvent{Sec: 10, Type: evRel, Code: relWheelHiRes, Value: 60}); len(evs) != 0 {
		t.Fatalf("expected no detent yet, got %+v", evs)
	}
	evs := dec.Feed(RawInputEvent{Sec: 10, Type: evRel, Code: relWheelHiRes, Value: 180})
	if len(evs) != 1 || evs[0].Kind != InputCrown || evs[0].Delta != 2 {
		t.Fatalf("expected crown delta=+2, got %+v", evs)
	}

	// Short power press
	_ = dec.Feed(RawInputEvent{Sec: 20, Usec: 0, Type: evKey, Code: keyPower, Value: 1})
	evs = dec.Feed(RawInputEvent{Sec: 20, Usec: 200000, Type: evKey, Code: keyPower, Value: 0})
	if len(evs) != 1 || evs[0].Kind != InputButton || evs[0].Button != "power" || evs[0].LongPress {
		t.Fatalf("expected short power press, got %+v", evs)
	}

	// Long side button press (800ms >= 600ms)
	_ = dec.Feed(RawInputEvent{Sec: 30, Usec: 0, Type: evKey, Code: keyBack, Value: 1})
	evs = dec.Feed(RawInputEvent{Sec: 30, Usec: 800000, Type: evKey, Code: keyBack, Value: 0})
	if len(evs) != 1 || evs[0].Kind != InputButton || evs[0].Button != "side" || !evs[0].LongPress {
		t.Fatalf("expected long side press, got %+v", evs)
	}
}

// The Pixel Watch 3 PMIC reports the crown press as KEY_POWER and the side
// button as KEY_VOLUMEDOWN (measured on the watch, 2026-12-12).
func TestPixelWatch3ButtonCodes(t *testing.T) {
	dec := newInputDecoder(pw3ButtonDevice)
	press := func(code uint16, sec int64) []WatchInputEvent {
		_ = dec.Feed(RawInputEvent{Sec: sec, Type: evKey, Code: code, Value: 1})
		return dec.Feed(RawInputEvent{Sec: sec, Usec: 100000, Type: evKey, Code: code, Value: 0})
	}
	if evs := press(keyPower, 1); len(evs) != 1 || evs[0].Button != "crown" {
		t.Fatalf("KEY_POWER on qpnp_pon should be the crown, got %+v", evs)
	}
	if evs := press(keyVolumeDown, 2); len(evs) != 1 || evs[0].Button != "side" {
		t.Fatalf("KEY_VOLUMEDOWN on qpnp_pon should be the side button, got %+v", evs)
	}
	other := newInputDecoder("gpio-keys")
	_ = other.Feed(RawInputEvent{Sec: 3, Type: evKey, Code: keyVolumeDown, Value: 1})
	if evs := other.Feed(RawInputEvent{Sec: 3, Usec: 100000, Type: evKey, Code: keyVolumeDown, Value: 0}); len(evs) != 0 {
		t.Fatalf("volume keys elsewhere stay unmapped, got %+v", evs)
	}
}

func TestInputManagerStreamWakesPowerAndCLI(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, nil)
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	pm.now = func() time.Time { return base.Add(10 * time.Second) }
	pm.lastActivity = base
	_ = pm.Step() // transitions to PowerOff
	if pm.Snapshot().State != PowerOff {
		t.Fatalf("expected PowerOff before input, got %s", pm.Snapshot().State)
	}

	im := newInputManager(t.TempDir(), t.TempDir(), pm, newRingLog(32, ""))
	var got []WatchInputEvent
	im.OnEvent(func(ev WatchInputEvent) { got = append(got, ev) })

	var stream bytes.Buffer
	b := encodeRawInputEvent(RawInputEvent{Sec: 50, Type: evRel, Code: relWheel, Value: -1})
	stream.Write(b[:])
	if err := im.ReadStream(context.Background(), "rotary", &stream); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != InputCrown || got[0].Delta != -1 {
		t.Fatalf("unexpected decoded stream events: %+v", got)
	}
	// Crown rotation never wakes a dark screen (the optical crown reports skin
	// and sleeve movement all day); a button press does.
	if pm.Snapshot().State != PowerOff {
		t.Fatalf("crown rotation must not wake the screen, got %s", pm.Snapshot().State)
	}
	stream.Reset()
	for _, v := range []int32{1, 0} {
		b := encodeRawInputEvent(RawInputEvent{Sec: 51, Type: evKey, Code: keyBack, Value: v})
		stream.Write(b[:])
	}
	if err := im.ReadStream(context.Background(), "keys", &stream); err != nil {
		t.Fatal(err)
	}
	if pm.Snapshot().State != PowerActive {
		t.Fatalf("expected a button to wake power manager to PowerActive, got %s", pm.Snapshot().State)
	}

	// Verify device discovery with fake dev/sys directories.
	devDir := t.TempDir()
	sysDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(devDir, "event0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sysDir, "event0", "device"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysDir, "event0", "device", "name"), []byte("pw3-rotary-crown\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := newOSRuntime(context.Background(), "")
	rt.input = newInputManager(devDir, sysDir, pm, rt.logs)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"input", "devices"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "pw3-rotary-crown") {
		t.Fatalf("expected pw3-rotary-crown in devices output:\n%s", out.String())
	}
	out.Reset()
	if err := runWithRuntime(&out, []string{"input", "inject", "swipe", "left"}, rt); err != nil {
		t.Fatal(err)
	}
	if len(rt.input.Recent()) != 1 || rt.input.Recent()[0].Direction != "left" {
		t.Fatalf("expected injected swipe left in recent events: %+v", rt.input.Recent())
	}
}

func TestInputManagerRunPicksUpHotpluggedDevice(t *testing.T) {
	devDir, sysDir := t.TempDir(), t.TempDir()
	im := newInputManager(devDir, sysDir, nil, newRingLog(32, ""))
	got := make(chan WatchInputEvent, 4)
	im.OnEvent(func(ev WatchInputEvent) { got <- ev })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- im.Run(ctx) }()

	// The device appears after Run started, like the vendor touch driver
	// loaded by the autostart bring-up.
	time.Sleep(100 * time.Millisecond)
	b := encodeRawInputEvent(RawInputEvent{Sec: 1, Type: evRel, Code: relWheel, Value: 2})
	if err := os.WriteFile(filepath.Join(devDir, "event7"), b[:], 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-got:
		if ev.Kind != InputCrown || ev.Delta != 2 {
			t.Fatalf("unexpected event %+v", ev)
		}
	case <-time.After(3 * inputRescanInterval):
		t.Fatal("hotplugged device was never read")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
