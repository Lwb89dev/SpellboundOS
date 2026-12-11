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

	"fiatjaf.com/nostr"
)

func TestWatchUIShellNavigationBrightnessAndOverlays(t *testing.T) {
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

	// Turning the crown on the home screen does not switch screens.
	rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: 3, Device: "crown"})
	if snap := rt.ui.Snapshot(); snap.Screen != "home" {
		t.Fatalf("crown left the home screen for %s", snap.Screen)
	}

	// Swipe left -> alerts, swipe up -> scroll index 1; the crown does not scroll.
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "left", Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Screen != "alerts" {
		t.Fatalf("expected alerts screen, got %s", snap.Screen)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: 1, Device: "crown"})
	if snap := rt.ui.Snapshot(); snap.ScrollIndex != 0 {
		t.Fatalf("crown scrolled to %d", snap.ScrollIndex)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "up", Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.ScrollIndex != 1 {
		t.Fatalf("expected scroll index 1, got %d", snap.ScrollIndex)
	}

	for _, want := range []string{"workout", "media", "road", "settings"} {
		rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "left", Device: "touch"})
		if snap := rt.ui.Snapshot(); snap.Screen != want {
			t.Fatalf("expected %s screen, got %s", want, snap.Screen)
		}
	}

	// On settings a swipe changes the brightness by one step; the crown does not.
	wantBrightness := func(want int) {
		t.Helper()
		if rt.power.Snapshot().ActiveBrightPct != want || rt.store.Config().ActiveBrightness != want {
			t.Fatalf("expected brightness %d%%, got power=%d%% store=%d%%",
				want, rt.power.Snapshot().ActiveBrightPct, rt.store.Config().ActiveBrightness)
		}
	}
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "up", Device: "touch"})
	wantBrightness(90)
	rt.input.Emit(WatchInputEvent{Kind: InputCrown, Delta: -14, Device: "crown"})
	wantBrightness(90)
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "down", Device: "touch"})
	wantBrightness(80)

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

func TestUIShellInteractiveTapActionsQueueOutboxAndToggleSettings(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.haptics = newHapticsManager("/nonexistent/vib", t.TempDir(), t.TempDir(), true, rt.logs)
	rt.input = newInputManager(t.TempDir(), t.TempDir(), rt.power, rt.logs)
	rt.outbox = newActionOutbox(rt)
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()

	evID := strings.Repeat("a", 64)
	authorHex := nostr.Generate().Public().Hex()
	reportID := strings.Repeat("c", 64)
	_ = rt.store.AppendAlert(CachedAlert{
		Category:  "comment",
		Author:    "Outkast",
		AuthorHex: authorHex,
		EventID:   evID,
		Summary:   "hello watch",
	})
	rt.ui.SetRoadReports([]RoadSummary{
		{ReportID: reportID, Category: "police", Geohash: "u09tv", Score: 2, Remaining: "30m"},
	})

	// 1. Tap on ScreenAlerts -> enqueues NIP-25 "+" reaction
	if err := rt.ui.SetScreen(ScreenAlerts); err != nil {
		t.Fatal(err)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 204, Y: 204, Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Toast != "LIKED / QUEUED" {
		t.Fatalf("expected LIKED / QUEUED toast, got %q (logs=%+v)", snap.Toast, rt.logs.Entries(5))
	}

	// 2. Tap left half on ScreenRoad -> enqueues still_there vote; right half -> no_longer_there
	if err := rt.ui.SetScreen(ScreenRoad); err != nil {
		t.Fatal(err)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 80, Y: 204, Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Toast != "VOTED STILL" {
		t.Fatalf("expected VOTED STILL toast, got %q", snap.Toast)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 320, Y: 204, Device: "touch"})
	if snap := rt.ui.Snapshot(); snap.Toast != "VOTED GONE" {
		t.Fatalf("expected VOTED GONE toast, got %q", snap.Toast)
	}

	items := rt.outbox.List()
	if len(items) != 3 || items[0].Kind != "reaction" || !items[1].StillThere || items[2].StillThere {
		t.Fatalf("unexpected queued outbox actions: %+v", items)
	}

	// 3. Tap top/bottom on ScreenSettings -> toggles haptics mute and auto-suspend
	if err := rt.ui.SetScreen(ScreenSettings); err != nil {
		t.Fatal(err)
	}
	rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 204, Y: 100, Device: "touch"})
	if !rt.store.Config().HapticsMuted || rt.haptics.Status().Enabled {
		t.Fatal("expected top tap on settings to mute haptics")
	}
	rt.input.Emit(WatchInputEvent{Kind: InputTap, X: 204, Y: 300, Device: "touch"})
	if rt.store.Config().AutoSuspend {
		t.Fatal("expected bottom tap on settings to turn off auto-suspend, on by default")
	}
}

func TestWatchUIShellLocalTimezoneAndClockSyncRedraw(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()

	fixedUTC := time.Date(2026, 12, 8, 21, 35, 0, 0, time.UTC)
	rt.ui.now = func() time.Time { return fixedUTC }
	if err := rt.ui.Render(); err != nil {
		t.Fatal(err)
	}
	utcFrame := append([]byte(nil), rt.display.SnapshotPPM()...)
	framesBefore := rt.display.Info().FramesDrawn

	// Apply companion time sync with UTC+1 (+60 min) -> must publish clock:synced and redraw with 22:35.
	if err := rt.clock.ApplyCompanionTime(fixedUTC, 60); err != nil {
		t.Fatal(err)
	}
	if got := rt.display.Info().FramesDrawn; got <= framesBefore {
		t.Fatalf("expected clock:synced to trigger immediate UI redraw (before=%d after=%d)", framesBefore, got)
	}
	localFrame := append([]byte(nil), rt.display.SnapshotPPM()...)
	if bytes.Equal(utcFrame, localFrame) {
		t.Fatal("expected rendered home watchface to reflect UTC+1 local time instead of UTC")
	}

	// Verify custom .spellface also renders using ClockManager.LocalTime.
	faceRaw := []byte(`{"version":1,"name":"TZ","background":0,"accent":16736824,"effect":"solid","layers":[{"kind":"time","x":500,"y":500,"size":500,"angle":0,"color":16777215,"style":"clean"}]}`)
	if err := rt.ui.installWatchFace(faceRaw); err != nil {
		t.Fatal(err)
	}
	faceLocal := append([]byte(nil), rt.display.SnapshotPPM()...)
	if err := rt.clock.ApplyCompanionTime(fixedUTC, 0); err != nil {
		t.Fatal(err)
	}
	faceUTC := append([]byte(nil), rt.display.SnapshotPPM()...)
	if bytes.Equal(faceLocal, faceUTC) {
		t.Fatal("expected custom .spellface time layer to reflect timezone offset change")
	}
}
