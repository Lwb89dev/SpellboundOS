//go:build linux

package main

import (
	"fmt"
	"math"
	"testing"
)

// gridItems lays the screen out and returns the icons on it and its scroller.
func gridItems(fx *uiFix, id string) ([]*uiItem, *scroller) {
	fx.ui.mu.Lock()
	defer fx.ui.mu.Unlock()
	fx.ui.refreshDataLocked()
	fx.ui.layoutLocked()
	var out []*uiItem
	for _, it := range fx.ui.layers[len(fx.ui.layers)-1].sc.items {
		if it.kind == kApp {
			out = append(out, it)
		}
	}
	return out, fx.ui.navS.scroller(id)
}

func TestGridHasTwoFixedColumnsInsideTheRoundScreen(t *testing.T) {
	for _, size := range uiTestSizes {
		for _, scale := range []float64{0.85, 1, 1.5} {
			fx := newUIFixture(t, size)
			fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.TextScale = scale; return nil })
			for _, screen := range []string{"launcher", "settings"} {
				fx.open(screen)
				_, s := gridItems(fx, screen)
				if s.max <= 0 {
					t.Fatalf("%d %s does not scroll", size, screen)
				}
				m := newMetrics(size, size, scale)
				full := m.dp(gridDisc) &^ 1
				columns := map[int]bool{}
				for off := 0.0; off <= s.max; off += 7 {
					fx.ui.mu.Lock()
					s.off = off
					fx.ui.mu.Unlock()
					items, _ := gridItems(fx, screen)
					for _, it := range items {
						columns[it.r.CX()] = true
						if it.disc.size > full || it.disc.size%2 != 0 {
							t.Fatalf("disc of %d px", it.disc.size)
						}
						// Nothing visible is cut by the edge.
						far := math.Hypot(float64(it.r.CX())-m.CX, float64(it.r.Y+full/2+it.disc.dy)-m.CY) + float64(it.disc.size)/2
						if it.disc.alpha > 0 && far > m.R+2 {
							t.Fatalf("%d %s off %.0f: %s leaves the circle (%.0f > %.0f)", size, screen, off, it.id, far, m.R)
						}
					}
				}
				if len(columns) != 2 {
					t.Fatalf("%d %s: columns %v", size, screen, columns)
				}
			}
		}
	}
}

// At both ends of the scroll the outermost rows are whole, with their names.
func TestGridEndsShowWholeIcons(t *testing.T) {
	for _, size := range uiTestSizes {
		fx := newUIFixture(t, size)
		for _, screen := range []string{"launcher", "settings"} {
			fx.open(screen)
			items, s := gridItems(fx, screen)
			whole := func(it *uiItem) bool {
				return it.disc.size == newMetrics(size, size, 1).dp(gridDisc)&^1 && it.disc.alpha == 255 && it.disc.label == 255
			}
			for _, it := range items[:4] {
				if !whole(it) {
					t.Errorf("%d %s at the top: %s is %+v", size, screen, it.id, it.disc)
				}
			}
			fx.ui.mu.Lock()
			s.off = s.max
			fx.ui.mu.Unlock()
			items, _ = gridItems(fx, screen)
			if last := items[len(items)-1]; !whole(last) {
				t.Errorf("%d %s at the bottom: %s is %+v", size, screen, last.id, last.disc)
			}
		}
	}
}

func TestGridRowsSpreadWhenPulledPastAnEnd(t *testing.T) {
	fx := newUIFixture(t, 456)
	fx.open("launcher")
	gap := func(off float64, bottom bool) (first, between int) {
		_, s := gridItems(fx, "launcher")
		fx.ui.mu.Lock()
		s.dragging = true // the finger holds it there
		s.off = off
		if bottom {
			s.off += s.max
		}
		fx.ui.mu.Unlock()
		items, _ := gridItems(fx, "launcher")
		n := len(items)
		if bottom {
			return items[n-1].r.Y, items[n-1].r.Y - items[n-3].r.Y
		}
		return items[0].r.Y, items[2].r.Y - items[0].r.Y
	}
	y0, rest := gap(0, false)
	if y, g := gap(-50, false); y != y0+50 || g <= rest {
		t.Errorf("top: first row %d -> %d, gap %d -> %d", y0, y, rest, g)
	}
	y0, rest = gap(0, true)
	if y, g := gap(50, true); y >= y0 || g >= rest+20 {
		t.Errorf("bottom: last row %d -> %d, gap %d -> %d", y0, y, rest, g)
	}
}

// White on the disc is readable whatever accent the user picks.
func TestGridDiscKeepsThePictureReadable(t *testing.T) {
	for r := 0; r < 256; r += 51 {
		for g := 0; g < 256; g += 51 {
			for b := 0; b < 256; b += 51 {
				th := buildTheme(ThemeConfig{AccentHex: fmt.Sprintf("#%02X%02X%02X", r, g, b)})
				top, bottom := discColours(th)
				for _, c := range []RGB{top, mixRGB(top, bottom, 0.5), bottom} {
					if cr := contrastRatio(RGB{255, 255, 255}, c); cr < 4.5 {
						t.Fatalf("%s: %.2f on %v", th.AccentHex, cr, c)
					}
				}
			}
		}
	}
}

func TestDiscIsLitFromAboveAndTakesTheAccentBelow(t *testing.T) {
	th := buildTheme(ThemeConfig{AccentHex: "#22C55E"})
	s := discFor(th, 104)
	if discFor(th, 104) != s {
		t.Fatal("not cached")
	}
	at := func(y int) RGB { o := (y*s.w + s.w/2) * 3; return RGB{s.rgb[o], s.rgb[o+1], s.rgb[o+2]} }
	up, down := at(s.w/4), at(s.w*3/4)
	if int(up.G)-int(up.R) > 25 {
		t.Errorf("the upper part is not grey: %v", up)
	}
	if int(down.G)-int(down.R) < 40 {
		t.Errorf("the lower part has no accent: %v", down)
	}
	// Premultiplied colours never exceed their coverage.
	for i, a := range s.a {
		if s.rgb[3*i] > a || s.rgb[3*i+1] > a || s.rgb[3*i+2] > a {
			t.Fatalf("pixel %d: %v over %d", i, s.rgb[3*i:3*i+3], a)
		}
	}
}

// Copying the solid middle of a disc gives what blending every pixel gives.
func TestSpriteFastPathMatchesBlending(t *testing.T) {
	s := discFor(buildTheme(ThemeConfig{AccentHex: "#3B82F6"}), 60)
	slow := *s
	slow.solid = make([][2]int, s.w)
	for _, pos := range [][2]int{{60, 60}, {-20, 70}, {150, 150}} {
		a, b := newCanvas(200, 200), newCanvas(200, 200)
		a.Clear(RGB{40, 90, 10})
		b.Clear(RGB{40, 90, 10})
		newPainter(a).sprite(pos[0], pos[1], s, 255)
		newPainter(b).sprite(pos[0], pos[1], &slow, 255)
		for i := range a.Pixels {
			if a.Pixels[i] != b.Pixels[i] {
				t.Fatalf("at %v byte %d: %d vs %d", pos, i, a.Pixels[i], b.Pixels[i])
			}
		}
	}
}

func BenchmarkScrollLauncher456(b *testing.B) {
	rt := benchRuntime(b, 456)
	_ = rt.ui.SetNavigation("launcher")
	_ = rt.ui.Render()
	s := rt.ui.navS.scroller("launcher")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.off = math.Mod(float64(i)*3, s.max+1)
		_ = rt.ui.Render()
	}
}
