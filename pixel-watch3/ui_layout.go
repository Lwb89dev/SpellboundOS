//go:build linux

package main

import "math"

// Display-independent layout. Designs are written in dp, where the 45 mm Pixel
// Watch 3 (456×456) is 456 dp wide and every other circular panel is scaled to
// it; Metrics converts dp to pixels and knows how much horizontal room a round
// panel really has at each height.

const designSize = 456.0

// Rect is an integer pixel rectangle. The same value is used to draw a control
// and to hit-test it, so what is drawn is exactly what can be touched.
type Rect struct{ X, Y, W, H int }

func (r Rect) Right() int  { return r.X + r.W }
func (r Rect) Bottom() int { return r.Y + r.H }
func (r Rect) CX() int     { return r.X + r.W/2 }
func (r Rect) CY() int     { return r.Y + r.H/2 }
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Inset shrinks r by d on every side (negative d grows it).
func (r Rect) Inset(d int) Rect {
	return Rect{r.X + d, r.Y + d, r.W - 2*d, r.H - 2*d}
}

func (r Rect) Offset(dx, dy int) Rect { return Rect{r.X + dx, r.Y + dy, r.W, r.H} }

func (r Rect) Intersect(o Rect) Rect {
	x0, y0 := max(r.X, o.X), max(r.Y, o.Y)
	x1, y1 := min(r.Right(), o.Right()), min(r.Bottom(), o.Bottom())
	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// Metrics describes one display and one text-size setting.
type Metrics struct {
	W, H      int
	S         float64 // pixels per dp
	TextScale float64 // accessibility multiplier applied to text only
	CX, CY    float64
	R         float64 // radius of the visible circle, after the burn-in margin
}

// newMetrics builds the metrics of a w×h panel. A circular panel is as wide as
// it is tall; for anything else the smaller side wins.
func newMetrics(w, h int, textScale float64) Metrics {
	side := math.Min(float64(w), float64(h))
	s := side / designSize
	if textScale <= 0 {
		textScale = 1
	}
	m := Metrics{W: w, H: h, S: s, TextScale: textScale, CX: float64(w) / 2, CY: float64(h) / 2}
	// Keep the outermost ~1.5% dark: the panel edge is rounded, and a static
	// bright pixel row there is the first place a burn-in shows.
	m.R = side/2 - math.Max(2, 7*s)
	return m
}

// dp converts design pixels to device pixels.
func (m Metrics) dp(v float64) int { return int(math.Round(v * m.S)) }

// Screen returns the full canvas rectangle.
func (m Metrics) Screen() Rect { return Rect{0, 0, m.W, m.H} }

// halfChord is half the width of the visible circle at distance dy from its
// centre, or 0 when dy is outside it.
func (m Metrics) halfChord(dy float64) float64 {
	d := m.R*m.R - dy*dy
	if d <= 0 {
		return 0
	}
	return math.Sqrt(d)
}

// RowSpan is the horizontal extent [x0, x1) usable at row y once `inset` pixels
// of padding are kept from the circle's edge.
func (m Metrics) RowSpan(y, inset int) (int, int) {
	half := m.halfChord(float64(y)+0.5-m.CY) - float64(inset)
	if half <= 0 {
		return int(m.CX), int(m.CX)
	}
	return int(math.Ceil(m.CX - half)), int(math.Floor(m.CX + half))
}

// FitRect is the widest rectangle spanning rows [y, y+h) that stays inside the
// circle with `inset` pixels to spare. A tile placed with it can never be
// clipped by the round edge.
func (m Metrics) FitRect(y, h, inset int) Rect {
	far := math.Max(math.Abs(float64(y)-m.CY), math.Abs(float64(y+h)-m.CY))
	half := m.halfChord(far) - float64(inset)
	if half <= 0 {
		return Rect{}
	}
	x0 := int(math.Ceil(m.CX - half))
	x1 := int(math.Floor(m.CX + half))
	return Rect{x0, y, x1 - x0, h}
}

// SafeTop and SafeBottom bound the band in which full-width content is
// readable: above and below it the circle is narrower than a finger.
func (m Metrics) SafeTop() int    { return int(math.Ceil(m.CY - m.R*0.97)) }
func (m Metrics) SafeBottom() int { return int(math.Floor(m.CY + m.R*0.97)) }
