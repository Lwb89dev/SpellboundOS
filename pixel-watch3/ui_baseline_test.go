//go:build linux

package main

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// canvasToImage copies a Canvas into an image.RGBA so it can be written as PNG.
func canvasToImage(c *Canvas) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, c.Width, c.Height))
	for i, o := 0, 0; i < len(c.Pixels); i, o = i+3, o+4 {
		img.Pix[o] = c.Pixels[i]
		img.Pix[o+1] = c.Pixels[i+1]
		img.Pix[o+2] = c.Pixels[i+2]
		img.Pix[o+3] = 0xFF
	}
	return img
}

func writePNG(path string, c *Canvas) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, canvasToImage(c)); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// TestUIBaselineScreenshots renders every pre-redesign screen with the real
// renderer. It only runs when SPELLBOUND_UI_BASELINE names an output directory:
//
//	SPELLBOUND_UI_BASELINE=docs/ui/baseline go test -run TestUIBaselineScreenshots .
func TestUIBaselineScreenshots(t *testing.T) {
	outDir := os.Getenv("SPELLBOUND_UI_BASELINE")
	if outDir == "" {
		t.Skip("set SPELLBOUND_UI_BASELINE=<dir> to capture the pre-redesign screens")
	}
	outDir, _ = filepath.Abs(outDir)
	for _, size := range []int{456, 408} {
		psDir, blDir := makeFakeSysfsPower(t, "64", "Discharging", "0")
		rt := newOSRuntime(context.Background(), "")
		rt.store = newStateStore(t.TempDir(), "", rt.logs)
		rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
		rt.display = &DisplayManager{backend: newMemoryDisplayBackend(size, size, 32), canvas: newCanvas(size, size), logs: rt.logs}
		rt.input = newInputManager(t.TempDir(), t.TempDir(), rt.power, rt.logs)
		rt.ui = newWatchUIShell(rt)
		rt.wireSubsystems()
		fixed := time.Date(2026, 12, 11, 10, 9, 0, 0, time.UTC)
		rt.ui.now = func() time.Time { return fixed }

		_ = rt.store.AppendAlert(CachedAlert{Category: "like", Author: "Mialuna", Source: "nostr", Summary: "liked your note"})
		_ = rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000, Source: "nostr", Summary: "Perché è così?"})
		rt.ui.SetRoadReports([]RoadSummary{{Category: "police", Geohash: "u09tv", Score: 3, Remaining: "18m", Detail: "ring road"}})

		for _, scr := range []WatchScreen{ScreenHome, ScreenAlerts, ScreenWorkout, ScreenMedia, ScreenRoad, ScreenSettings} {
			if err := rt.ui.SetScreen(scr); err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(outDir, sizeName(size), scr.String()+".png")
			rt.display.mu.Lock()
			err := writePNG(name, rt.display.canvas)
			rt.display.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func sizeName(size int) string {
	switch size {
	case 456:
		return "456"
	case 408:
		return "408"
	}
	return "other"
}
