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
