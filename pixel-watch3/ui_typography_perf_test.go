//go:build linux

package main

import (
	"bytes"
	"math"
	"math/rand"
	"strings"
	"testing"
)

// ellipsizeSlow is the original quadratic Ellipsize, kept as the reference.
func ellipsizeSlow(m Metrics, ts TextStyle, s string, maxW int) string {
	if m.TextWidth(ts, s) <= maxW {
		return s
	}
	runes := []rune(strings.TrimRight(s, " "))
	for len(runes) > 0 {
		runes = runes[:len(runes)-1]
		cand := strings.TrimRight(string(runes), " ") + string(ellipsisRune)
		if m.TextWidth(ts, cand) <= maxW {
			return cand
		}
	}
	return string(ellipsisRune)
}

func TestEllipsizeMatchesTheSlowReference(t *testing.T) {
	m := newMetrics(456, 456, 1)
	rng := rand.New(rand.NewSource(7))
	alphabet := []rune("abcdefghijklmnopqrstuvwxyz ABCDEFGH 0123456789 àèéìòù ,.?!’—…🙂\t\n")
	styles := []TextStyle{tsBody, tsLabel, tsCaption, tsBodyNum, tsTitle}
	for i := 0; i < 600; i++ {
		n := 1 + rng.Intn(120)
		rs := make([]rune, n)
		for j := range rs {
			rs[j] = alphabet[rng.Intn(len(alphabet))]
		}
		s := string(rs)
		ts := styles[rng.Intn(len(styles))]
		maxW := 20 + rng.Intn(300)
		if got, want := m.Ellipsize(ts, s, maxW), ellipsizeSlow(m, ts, foldEmoji(s), maxW); got != want {
			t.Fatalf("Ellipsize(%q, %d)\n got %q\nwant %q", s, maxW, got, want)
		}
	}
}

func TestWrapMemoGivesTheSameLinesAndCannotBeCorrupted(t *testing.T) {
	m := newMetrics(456, 456, 1)
	s := "Perché è così? Un messaggio un po' più lungo del solito, con parole lunghissime come supercalifragilistichespiralidoso"
	first := m.Wrap(tsBody, s, 150, 3)
	want := append([]string(nil), first...)
	grown := append(first, "extra") // a caller appending must not touch the cached array
	_ = grown
	again := m.Wrap(tsBody, s, 150, 3)
	if strings.Join(again, "|") != strings.Join(want, "|") {
		t.Fatalf("cached lines changed: %q, want %q", again, want)
	}
	if other := m.Wrap(tsBody, s, 200, 3); strings.Join(other, "|") == strings.Join(want, "|") {
		t.Fatal("a different width returned the cached lines")
	}
}

// Skipping the layers a sheet hides must not change a single pixel, on any
// screen of the gallery.
func TestCullingHiddenLayersPaintsTheSameImage(t *testing.T) {
	fx := newUIFixture(t, 456)
	seedGallery(t, fx)
	frame := func() []byte {
		t.Helper()
		if err := fx.ui.Render(); err != nil {
			t.Fatal(err)
		}
		fx.rt.display.mu.Lock()
		defer fx.rt.display.mu.Unlock()
		return append([]byte(nil), fx.rt.display.canvas.Pixels...)
	}
	defer func() { cullHiddenLayers = true }()
	culled := 0
	for _, s := range gallerySteps {
		fx.resetForShot()
		s.setup(fx)
		cullHiddenLayers = true
		with := frame()
		fx.ui.mu.Lock()
		if firstVisibleLayer(fx.ui.layers) > 0 {
			culled++
		}
		fx.ui.mu.Unlock()
		cullHiddenLayers = false
		without := frame()
		if !bytes.Equal(with, without) {
			t.Errorf("%s: culling changed the image", s.name)
		}
	}
	if culled == 0 {
		t.Fatal("no gallery screen had a hidden layer: the test proves nothing")
	}
}

// strokeRingReference is the original StrokeRing, which scanned the whole
// square around the ring; the banded version must paint the same pixels.
func strokeRingReference(p *Painter, cx, cy, outerR, thick float64, from, to float64, col RGB, alpha uint8, round bool) {
	if to <= from || thick <= 0 {
		return
	}
	rc := outerR - thick/2
	full := from <= 0 && to >= 1
	a0, a1 := from*2*math.Pi, to*2*math.Pi
	for y := int(math.Floor(cy - outerR - 1)); y <= int(math.Ceil(cy+outerR+1)); y++ {
		dy := float64(y) + 0.5 - cy
		for x := int(math.Floor(cx - outerR - 1)); x <= int(math.Ceil(cx+outerR+1)); x++ {
			dx := float64(x) + 0.5 - cx
			dist := math.Sqrt(dx*dx + dy*dy)
			radial := thick/2 - math.Abs(dist-rc) + 0.5
			if radial <= 0 {
				continue
			}
			cov := math.Min(1, radial)
			if !full {
				ang := math.Atan2(dx, -dy)
				if ang < 0 {
					ang += 2 * math.Pi
				}
				e0 := (ang - a0) * rc
				e1 := (a1 - ang) * rc
				cov *= math.Min(1, math.Max(0, e0+0.5)) * math.Min(1, math.Max(0, e1+0.5))
			}
			if cov > 0 {
				p.blend(x, y, col, covToAlpha(cov, alpha))
			}
		}
	}
	if round && !full {
		for _, a := range []float64{a0, a1} {
			p.FillCircle(cx+rc*math.Sin(a), cy-rc*math.Cos(a), thick/2, col, alpha)
		}
	}
}

func TestStrokeRingBandedMatchesTheFullScan(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	for i := 0; i < 300; i++ {
		a, b := newCanvas(456, 456), newCanvas(456, 456)
		cx, cy := 228+rng.Float64()*8-4, 228+rng.Float64()*8-4
		outerR := 20 + rng.Float64()*215
		thick := 1 + rng.Float64()*30
		from := rng.Float64()
		to := from + rng.Float64()*(1.2-from)
		if i%7 == 0 {
			from, to = 0, 1
		}
		col, alpha := RGB{uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256))}, uint8(1+rng.Intn(255))
		round := i%2 == 0
		newPainter(a).StrokeRing(cx, cy, outerR, thick, from, to, col, alpha, round)
		strokeRingReference(newPainter(b), cx, cy, outerR, thick, from, to, col, alpha, round)
		if !bytes.Equal(a.Pixels, b.Pixels) {
			t.Fatalf("case %d differs: c=(%.2f,%.2f) R=%.2f thick=%.2f arc %.3f..%.3f round=%v", i, cx, cy, outerR, thick, from, to, round)
		}
	}
}

func BenchmarkScrollIndicator456(b *testing.B) {
	c := newCanvas(456, 456)
	p := newPainter(c)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p.StrokeRing(228, 228, 232, 4, 0.18, 0.24, RGB{200, 200, 200}, 200, true)
	}
}
