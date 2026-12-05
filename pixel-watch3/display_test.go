//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCanvasPrimitivesAndPixelConversions(t *testing.T) {
	c := newCanvas(100, 100)
	c.Clear(colorBlack)
	if !c.InCircle(50, 50) {
		t.Fatal("center must be inside circular watch bezel")
	}
	if c.InCircle(0, 0) {
		t.Fatal("corner (0,0) must be outside circular watch bezel")
	}

	c.SetPixel(10, 20, RGB{255, 0, 0})
	c.SetPixel(11, 20, RGB{0, 255, 0})
	c.SetPixel(12, 20, RGB{0, 0, 255})

	rgb565 := c.ConvertRGB565(200)
	red := binary.LittleEndian.Uint16(rgb565[20*200+10*2:])
	green := binary.LittleEndian.Uint16(rgb565[20*200+11*2:])
	blue := binary.LittleEndian.Uint16(rgb565[20*200+12*2:])
	if red != 0xF800 || green != 0x07E0 || blue != 0x001F {
		t.Fatalf("unexpected RGB565 conversion: r=%04x g=%04x b=%04x", red, green, blue)
	}

	xrgb := c.ConvertXRGB8888(400)
	off := 20*400 + 10*4
	if xrgb[off] != 0 || xrgb[off+1] != 0 || xrgb[off+2] != 255 || xrgb[off+3] != 255 {
		t.Fatalf("unexpected XRGB8888 red pixel: %v", xrgb[off:off+4])
	}
}

func TestDisplayManagerRenderStatusCardAndPowerBlanking(t *testing.T) {
	dm := newDisplayManager("/nonexistent/fb0", newRingLog(32, ""))
	info := dm.Info()
	if info.Backend != "memory" || info.Width != defaultWatchSize || info.Height != defaultWatchSize {
		t.Fatalf("unexpected memory display info: %+v", info)
	}

	snap := PowerSnapshot{
		State: PowerActive,
		Battery: BatteryInfo{
			Present:  true,
			Capacity: 75,
			Status:   "Discharging",
		},
	}
	if err := dm.RenderStatusCard(time.Date(2026, 12, 5, 20, 42, 0, 0, time.UTC), snap, 3, "ZAP 21000"); err != nil {
		t.Fatal(err)
	}
	if dm.Info().FramesDrawn != 1 {
		t.Fatalf("expected 1 frame drawn, got %d", dm.Info().FramesDrawn)
	}

	ppm := dm.SnapshotPPM()
	if !bytes.HasPrefix(ppm, []byte("P6\n408 408\n255\n")) {
		t.Fatalf("unexpected PPM header: %q", ppm[:min(24, len(ppm))])
	}
	// Verify non-black pixels exist on the circular status card (ring + clock + text).
	nonBlack := 0
	for i := 0; i < len(dm.canvas.Pixels); i += 3 {
		if dm.canvas.Pixels[i]|dm.canvas.Pixels[i+1]|dm.canvas.Pixels[i+2] != 0 {
			nonBlack++
		}
	}
	if nonBlack < 2000 {
		t.Fatalf("expected rich status card pixels, got only %d non-black pixels", nonBlack)
	}
}

func TestDisplayCLIAndPowerHook(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.power.SetOnStateChange(func(_, to PowerState) {
		_ = rt.display.SetBlank(to == PowerOff || to == PowerSuspended)
	})

	ppmPath := filepath.Join(t.TempDir(), "card.ppm")
	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"display", "test-card", ppmPath}, rt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ppmPath); err != nil {
		t.Fatalf("expected PPM snapshot file: %v", err)
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"display", "info"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "backend=memory") || !strings.Contains(out.String(), "frames=1") {
		t.Fatalf("unexpected display info output:\n%s", out.String())
	}

	// Blank via CLI
	if err := runWithRuntime(&out, []string{"display", "blank", "on"}, rt); err != nil {
		t.Fatal(err)
	}
	if !rt.display.Info().Blanked {
		t.Fatal("expected display to be blanked")
	}
	if err := runWithRuntime(&out, []string{"display", "blank", "off"}, rt); err != nil {
		t.Fatal(err)
	}
	if rt.display.Info().Blanked {
		t.Fatal("expected display to be unblanked")
	}
}
