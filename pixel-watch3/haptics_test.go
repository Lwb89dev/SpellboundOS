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
	"unsafe"
)

func TestHapticsSysfsVibratorAndZapScaling(t *testing.T) {
	if sz := unsafe.Sizeof(ffEffectRumble{}); sz != 48 {
		t.Fatalf("expected Linux 64-bit ff_effect size 48, got %d", sz)
	}
	if off := unsafe.Offsetof(ffEffectRumble{}.StrongMagnitude); off != 16 {
		t.Fatalf("expected ff_effect.u.rumble offset 16, got %d", off)
	}

	vibDir := t.TempDir()
	for _, f := range []string{"duration", "activate", "gain"} {
		if err := os.WriteFile(filepath.Join(vibDir, f), []byte("0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	hm := newHapticsManager(vibDir, t.TempDir(), t.TempDir(), true, nil)
	hm.sleep = func(time.Duration) {} // instant in tests
	if !strings.HasPrefix(hm.Status().Backend, "sysfs-vibrator:") {
		t.Fatalf("expected sysfs vibrator backend, got %s", hm.Status().Backend)
	}

	hm.SetStrength(100)
	if err := hm.Play(HapticZap, 50000); err != nil {
		t.Fatal(err)
	}
	if readAttribute(vibDir, "duration") != "120" || readAttribute(vibDir, "activate") != "1" || readAttribute(vibDir, "gain") != "128" {
		t.Fatalf("unexpected final sysfs vibrator state: dur=%s act=%s gain=%s",
			readAttribute(vibDir, "duration"), readAttribute(vibDir, "activate"), readAttribute(vibDir, "gain"))
	}
}

func TestHapticsSoftwareFallbackMutingAndBusHook(t *testing.T) {
	hm := newHapticsManager("/nonexistent/vib", t.TempDir(), t.TempDir(), true, nil)
	hm.sleep = func(time.Duration) {}
	sw, ok := hm.backend.(*softwareHapticsBackend)
	if !ok {
		t.Fatalf("expected software backend, got %T", hm.backend)
	}

	// Big zap emits 4 pulses; small zap emits 2; like emits 2.
	hm.HandleBusEvent(OSEvent{Topic: "notification", Type: "zap", Payload: map[string]any{"sats": 21000}})
	if len(sw.pulses) != 4 {
		t.Fatalf("expected 4 pulses for 21000-sat zap, got %d", len(sw.pulses))
	}
	hm.HandleBusEvent(OSEvent{Topic: "notification", Type: "like"})
	if len(sw.pulses) != 6 {
		t.Fatalf("expected +2 pulses for like, got %d", len(sw.pulses))
	}
	// Crown rotation/touch events must remain silent (no automatic tick vibration).
	hm.HandleBusEvent(OSEvent{Topic: "input", Type: string(InputCrown), Payload: map[string]any{"delta": 1}})
	if len(sw.pulses) != 6 {
		t.Fatalf("crown input should not trigger haptics, got %d pulses", len(sw.pulses))
	}

	// Mute suppresses all further playback.
	hm.SetEnabled(false)
	hm.HandleBusEvent(OSEvent{Topic: "call", Type: "ringing"})
	if len(sw.pulses) != 6 {
		t.Fatalf("muted haptics should not vibrate, got %d pulses", len(sw.pulses))
	}
}

func TestHapticsCLI(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.haptics = newHapticsManager("/nonexistent/vib", t.TempDir(), t.TempDir(), true, rt.logs)
	rt.haptics.sleep = func(time.Duration) {}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"haptics", "play", "zap", "1500"}, rt); err != nil {
		t.Fatal(err)
	}
	if rt.haptics.Status().PlayedCount != 1 || rt.haptics.Status().LastPattern != HapticZap {
		t.Fatalf("unexpected haptics status after play: %+v", rt.haptics.Status())
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"haptics", "mute"}, rt); err != nil {
		t.Fatal(err)
	}
	if rt.haptics.Status().Enabled || !rt.store.Config().HapticsMuted {
		t.Fatalf("expected haptics muted in runtime and config")
	}
}

func TestHapticsStrengthScalesEveryPattern(t *testing.T) {
	hm := newHapticsManager("/nonexistent/vib", t.TempDir(), t.TempDir(), true, nil)
	hm.sleep = func(time.Duration) {}
	sw := hm.backend.(*softwareHapticsBackend)
	last := func() uint8 { return sw.pulses[len(sw.pulses)-1].Intensity }

	_ = hm.Play(HapticComment, 0)
	if last() != 50 {
		t.Fatalf("a notification plays at %d%%, want half by default", last())
	}
	hm.SetStrength(100)
	_ = hm.Play(HapticCall, 0)
	if last() != 100 {
		t.Fatalf("full strength plays at %d%%", last())
	}
	hm.SetStrength(0) // out of range: the minimum, never silent
	_ = hm.Play(HapticTick, 0)
	if last() < 1 || hm.Status().Strength != minHapticsStrength {
		t.Fatalf("got %d%% at strength %d", last(), hm.Status().Strength)
	}
	if (OSConfig{}).hapticsStrength() != 50 || (OSConfig{HapticsStrength: 250}).hapticsStrength() != 100 {
		t.Fatal("stored strength not defaulted or clamped")
	}
}
