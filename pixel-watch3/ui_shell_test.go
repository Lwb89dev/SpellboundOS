//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWatchUIShellNavigationCrownBrightnessAndOverlays(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "64", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.input = newInputManager(t.TempDir(), t.TempDir(), rt.power, rt.logs)
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()

	// Seed two alerts and one road report.
	_ = rt.store.AppendAlert(CachedAlert{Category: "like", Author: "Mialuna", Source: "nostr"})
	_ = rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 5000, Source: "nostr"})
	rt.ui.SetRoadReports([]RoadSummary{
		{Category: "police", Geohash: "u09tv", Score: 3, Remaining: "18m", Detail: "ring road"},
	})

	// Swipe left -> alerts, crown +1 -> scroll index 1
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "left", Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Screen != "alerts" {
		t.Fatalf("expected alerts screen, got %s", snap.Screen)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: 1, Device: "crown"})
	if snap := rt.ui.Snapshot(); snap.ScrollIndex != 1 {
		t.Fatalf("expected scroll index 1, got %d", snap.ScrollIndex)
	}

	// Swipe left -> road -> swipe left -> settings
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "left", Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Screen != "road" {
		t.Fatalf("expected road screen, got %s", snap.Screen)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "left", Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Screen != "settings" {
		t.Fatalf("expected settings screen, got %s", snap.Screen)
	}

	// Crown on settings adjusts brightness live (+2 detents = +10% from 80 -> 90%)
	rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: 2, Device: "crown"})
	if rt.power.Snapshot().ActiveBrightPct != 90 || rt.store.Config().ActiveBrightness != 90 {
		t.Fatalf("expected brightness 90%%, got power=%d%% store=%d%%",
			rt.power.Snapshot().ActiveBrightPct, rt.store.Config().ActiveBrightness)
	}

	// Publish zap notification on bus -> shows zap overlay, tap dismisses it
	rt.bus.Publish(OSEvent{
		Topic:   "notification",
		Type:    "zap",
		Source:  "nostr",
		Payload: map[string]any{"author": "Outkast", "sats": 21000},
	})
	if snap := rt.ui.Snapshot(); !snap.OverlayActive || snap.OverlayKind != "zap" {
		t.Fatalf("expected active zap overlay, got %+v", snap)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 204, Y: 204, Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.OverlayActive {
		t.Fatalf("expected tap to dismiss overlay, got %+v", snap)
	}

	// Side button returns to home
	rt.input.Emit(WatchInputEvent{Kind: InputButton, Button: "side", Device: "keys"})
	if snap := rt.ui.Snapshot(); snap.Screen != "home" {
		t.Fatalf("expected side button to return home, got %s", snap.Screen)
	}

	// Nav event switches to road screen automatically
	rt.bus.Publish(OSEvent{
		Topic:  "nav",
		Type:   "update",
		Source: "companion",
		Payload: map[string]any{
			"maneuver":   "right",
			"distance_m": uint32(150),
			"eta_min":    uint32(6),
			"street":     "VIA ROMA",
		},
	})
	if snap := rt.ui.Snapshot(); snap.Screen != "road" || !snap.NavActive {
		t.Fatalf("expected active nav on road screen, got %+v", snap)
	}
}

func TestUIShellCLIRender(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.ui = newWatchUIShell(rt)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"ui", "screen", "settings"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "UI screen=settings") {
		t.Fatalf("unexpected ui screen output: %q", out.String())
	}

	ppmPath := filepath.Join(t.TempDir(), "ui.ppm")
	out.Reset()
	if err := runWithRuntime(&out, []string{"ui", "render", ppmPath}, rt); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(ppmPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("P6\n408 408\n255\n")) {
		t.Fatalf("unexpected rendered UI PPM header")
	}
}
