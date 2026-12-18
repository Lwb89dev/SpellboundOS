//go:build linux

package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Hostile text: whatever arrives from a relay or the phone ends up on screen.
var hostileStrings = []string{
	"",
	" ",
	"\n\n\n",
	"\t\r\x00\x01\x07 control",
	strings.Repeat("W", 400),
	strings.Repeat("ab ", 300),
	"supercalifragilisticexpialidocious" + strings.Repeat("x", 200),
	"émoji 🎉🔥⚡️ 👨‍👩‍👧‍👦 and CJK 日本語のテキスト and Arabic مرحبا بالعالم",
	"combining á̂̃̄̅̆̇̈ zalgo",
	"‮right-to-left override‬",
	string([]byte{0xff, 0xfe, 0xfd, 'o', 'k'}), // invalid UTF-8
	"\U0010FFFF beyond the planes",
}

// outsideCircleDirty counts non-black pixels clearly outside the round panel:
// the OLED cannot show them, and drawing there means a layout escaped its clip.
func outsideCircleDirty(c *Canvas) int {
	n := 0
	cx, cy, r := float64(c.Width)/2, float64(c.Height)/2, float64(min(c.Width, c.Height))/2+1.5
	for y := 0; y < c.Height; y++ {
		for x := 0; x < c.Width; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if dx*dx+dy*dy > r*r && c.PixelAt(x, y) != colorBlack {
				n++
			}
		}
	}
	return n
}

func TestOutsideCircleDetectorSeesAStrayPixel(t *testing.T) {
	c := newCanvas(100, 100)
	if outsideCircleDirty(c) != 0 {
		t.Fatal("blank canvas reported dirty")
	}
	c.SetPixel(0, 0, colorWhite)
	c.SetPixel(50, 50, colorWhite) // inside: must not count
	if n := outsideCircleDirty(c); n != 1 {
		t.Fatalf("detector counted %d stray pixels, want 1", n)
	}
}

func TestHostileTextNeverPanicsOrDrawsOutsideTheCircle(t *testing.T) {
	for _, size := range uiTestSizes {
		fx := newUIFixture(t, size)
		for i, s := range hostileStrings {
			_ = fx.rt.store.AppendAlert(CachedAlert{
				Category: []string{"zap", "like", "comment"}[i%3], Author: s, Sats: uint64(i) * 1_000_000_007,
				Source: "nostr", SourceClient: s, Summary: s, VerificationStatus: "verified",
				Timestamp: time.Date(2026, 12, 11, 9, i, 0, 0, time.UTC),
			})
		}
		s0 := hostileStrings[4]
		fx.rt.media.UpdateRemoteState(RemoteMediaState{State: MediaStatePlaying, App: s0, Title: hostileStrings[7], Artist: hostileStrings[6], DurationSec: 1, PositionSec: 99})
		fx.ui.SetNav(NavBanner{Active: true, Maneuver: "left", DistanceM: 1<<32 - 1, ETAMin: 65535, Street: hostileStrings[6], NextStreet: hostileStrings[7]})
		for _, scale := range textScaleSteps {
			fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.TextScale = scale; return nil })
			for _, lang := range []string{"en", "it"} {
				fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.Language = lang; return nil })
				for _, r := range []string{"home", "tile1", "tile2", "tile3", "alerts", "media", "road", "workout", "settings/notifications"} {
					fx.open(r)
					if err := fx.ui.Render(); err != nil {
						t.Fatalf("%d %s scale %.2f %s: %v", size, r, scale, lang, err)
					}
					if n := outsideCircleDirty(fx.rt.display.canvas); n > 0 {
						t.Fatalf("%d %s scale %.2f %s: %d pixels drawn outside the circle", size, r, scale, lang, n)
					}
				}
			}
		}
		// Open every hostile card's detail view.
		fx.open("alerts")
		for i := range hostileStrings {
			fx.ui.mu.Lock()
			fx.ui.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, i)
			fx.ui.dirty = true
			fx.ui.mu.Unlock()
			if err := fx.ui.Render(); err != nil {
				t.Fatalf("%d detail %d: %v", size, i, err)
			}
		}
	}
}

// Every screen draws in every language, at the largest text size, inside the
// circle: long German or Finnish words and Chinese or Japanese text included.
func TestEveryLanguageDrawsEveryScreen(t *testing.T) {
	routes := []string{
		"home", "tile1", "tile2", "tile3", "tile4", "tile5", "tile6", "quick", "alerts", "launcher", "settings", "power",
		"workout", "media", "road", "clock", "health", "faces", "settings/accent", routeLanguage,
	} // not the flashlight, white to the edge by design
	for _, p := range settingsPages {
		routes = append(routes, p.route)
	}
	fx := newUIFixture(t, 456)
	fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.TextScale = textScaleSteps[len(textScaleSteps)-1]; return nil })
	for _, l := range uiLanguages {
		fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.Language = l.Code; return nil })
		for _, r := range routes {
			fx.open(r)
			if err := fx.ui.Render(); err != nil {
				t.Fatalf("%s %s: %v", l.Code, r, err)
			}
			if n := outsideCircleDirty(fx.rt.display.canvas); n > 0 {
				t.Errorf("%s %s: %d pixels drawn outside the circle", l.Code, r, n)
			}
		}
	}
}

func TestConversionsMatchTheReferenceAndReuseTheBuffer(t *testing.T) {
	c := newCanvas(37, 29) // odd sizes shake out stride and tail bugs
	for i := range c.Pixels {
		c.Pixels[i] = byte(i*7 + i/3)
	}
	ref565 := func(stride int) []byte {
		out := make([]byte, stride*c.Height)
		for y := 0; y < c.Height; y++ {
			for x := 0; x < c.Width; x++ {
				p := (y*c.Width + x) * 3
				v := uint16(c.Pixels[p]>>3)<<11 | uint16(c.Pixels[p+1]>>2)<<5 | uint16(c.Pixels[p+2]>>3)
				out[y*stride+x*2], out[y*stride+x*2+1] = byte(v), byte(v>>8)
			}
		}
		return out
	}
	ref8888 := func(stride int) []byte {
		out := make([]byte, stride*c.Height)
		for y := 0; y < c.Height; y++ {
			for x := 0; x < c.Width; x++ {
				p, d := (y*c.Width+x)*3, y*stride+x*4
				out[d], out[d+1], out[d+2], out[d+3] = c.Pixels[p+2], c.Pixels[p+1], c.Pixels[p], 0xFF
			}
		}
		return out
	}
	for _, stride := range []int{0, c.Width * 2, c.Width*2 + 6, 128} {
		eff := max(stride, c.Width*2)
		if got, want := c.ConvertRGB565(stride), ref565(eff); string(got) != string(want) {
			t.Fatalf("RGB565 stride %d differs from reference", stride)
		}
	}
	for _, stride := range []int{0, c.Width * 4, c.Width*4 + 8, 200} {
		eff := max(stride, c.Width*4)
		if got, want := c.ConvertXRGB8888(stride), ref8888(eff); string(got) != string(want) {
			t.Fatalf("XRGB8888 stride %d differs from reference", stride)
		}
	}
	// A reused buffer is overwritten in place, and grows when needed.
	buf := make([]byte, 0, c.Width*4*c.Height)
	a := c.ConvertXRGB8888Into(buf, 0)
	c.Pixels[0] ^= 0xFF
	b := c.ConvertXRGB8888Into(a, 0)
	if &a[0] != &b[0] {
		t.Fatal("conversion allocated although the buffer was large enough")
	}
	if b[2] != c.Pixels[0] {
		t.Fatal("reused buffer kept stale pixels")
	}
	if got := c.ConvertRGB565Into(make([]byte, 3), 0); len(got) != c.Width*2*c.Height {
		t.Fatalf("a too-small buffer must grow, got %d bytes", len(got))
	}
}

func TestClearFillsEveryPixelForAnySize(t *testing.T) {
	for _, dim := range [][2]int{{1, 1}, {2, 3}, {7, 5}, {456, 456}, {408, 408}} {
		c := newCanvas(dim[0], dim[1])
		want := RGB{0x12, 0x34, 0x56}
		c.Clear(want)
		for y := 0; y < c.Height; y++ {
			for x := 0; x < c.Width; x++ {
				if got := c.PixelAt(x, y); got != want {
					t.Fatalf("%dx%d (%d,%d) = %v, want %v", dim[0], dim[1], x, y, got, want)
				}
			}
		}
	}
}

func canvasLuma(c *Canvas) (sum uint64, peak byte) {
	for _, v := range c.Pixels {
		sum += uint64(v)
		peak = max(peak, v)
	}
	return
}

func TestAlwaysOnDimStateIsDarkAndHidesChrome(t *testing.T) {
	for _, size := range uiTestSizes {
		fx := newUIFixture(t, size)
		fx.open("home")
		_ = fx.ui.Render()
		activeSum, activePeak := canvasLuma(fx.rt.display.canvas)

		fx.rt.power.mu.Lock()
		fx.rt.power.state = PowerDim
		fx.rt.power.mu.Unlock()
		fx.ui.mu.Lock()
		fx.ui.powerOK = false // do not reuse the cached active-state snapshot
		fx.ui.mu.Unlock()
		if err := fx.ui.Render(); err != nil {
			t.Fatal(err)
		}
		dimSum, dimPeak := canvasLuma(fx.rt.display.canvas)
		if dimSum == 0 {
			t.Fatalf("%d: the always-on face is blank", size)
		}
		if dimSum*2 > activeSum {
			t.Errorf("%d: dim face is not clearly darker than the active one (%d vs %d)", size, dimSum, activeSum)
		}
		if dimPeak > 100 || activePeak <= dimPeak {
			t.Errorf("%d: dim peak channel %d (active %d); the always-on face must stay under ~35%% luminance", size, dimPeak, activePeak)
		}
		if got := fx.snap(); got.Sheet != "" {
			t.Errorf("%d: sheet open in the always-on state: %+v", size, got)
		}
		// Page dots and other chrome are hidden while dim: nothing at the bottom edge.
		if outsideCircleDirty(fx.rt.display.canvas) != 0 {
			t.Errorf("%d: pixels outside the circle in the dim state", size)
		}
	}
}
