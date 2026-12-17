//go:build linux

package main

import (
	"math"
	"sync"
)

// Painter draws antialiased shapes, masks and text onto a Canvas inside a clip
// rectangle and the visible circle of the panel. It does not allocate per call.
type Painter struct {
	c     *Canvas
	clip  Rect
	spans []int32 // per row: lo<<16 | hi, the visible circle; nil = no circle clip
}

var (
	spanMu    sync.Mutex
	spanCache = map[[2]int][]int32{}
)

// circleSpans returns, for every row of a w×h canvas, the [lo, hi) columns that
// lie inside the inscribed circle. It is computed once per size.
func circleSpans(w, h int) []int32 {
	spanMu.Lock()
	defer spanMu.Unlock()
	key := [2]int{w, h}
	if s, ok := spanCache[key]; ok {
		return s
	}
	cx, cy := float64(w)/2, float64(h)/2
	r := math.Min(cx, cy)
	s := make([]int32, h)
	for y := 0; y < h; y++ {
		dy := float64(y) + 0.5 - cy
		d := r*r - dy*dy
		if d <= 0 {
			s[y] = 0
			continue
		}
		half := math.Sqrt(d)
		lo := int(math.Ceil(cx - half - 0.5))
		hi := int(math.Floor(cx+half-0.5)) + 1
		lo, hi = max(lo, 0), min(hi, w)
		if hi < lo {
			hi = lo
		}
		s[y] = int32(lo)<<16 | int32(hi)
	}
	spanCache[key] = s
	return s
}

// newPainter paints on c, clipped to the whole canvas and its inscribed circle.
func newPainter(c *Canvas) *Painter {
	return &Painter{c: c, clip: Rect{0, 0, c.Width, c.Height}, spans: circleSpans(c.Width, c.Height)}
}

// Clipped returns a painter restricted to r (intersected with the current clip).
func (p *Painter) Clipped(r Rect) *Painter {
	q := *p
	q.clip = p.clip.Intersect(r)
	return &q
}

// Square returns a painter that ignores the circle and clips to the canvas
// rectangle only (used for full-screen overlays that bleed to the edge).
func (p *Painter) Square() *Painter {
	q := *p
	q.spans = nil
	return &q
}

func (p *Painter) Canvas() *Canvas { return p.c }

// span intersects [x0, x1) of row y with the clip; ok is false when empty.
func (p *Painter) span(y, x0, x1 int) (int, int, bool) {
	if y < p.clip.Y || y >= p.clip.Y+p.clip.H {
		return 0, 0, false
	}
	x0, x1 = max(x0, p.clip.X), min(x1, p.clip.X+p.clip.W)
	if p.spans != nil {
		s := p.spans[y]
		x0, x1 = max(x0, int(s>>16)), min(x1, int(s&0xFFFF))
	}
	return x0, x1, x1 > x0
}

// blend composites col over the pixel with coverage a (0..255).
func (p *Painter) blend(x, y int, col RGB, a uint8) {
	if a == 0 {
		return
	}
	x0, x1, ok := p.span(y, x, x+1)
	if !ok || x0 != x || x1 != x+1 {
		return
	}
	pix := p.c.Pixels
	o := (y*p.c.Width + x) * 3
	if a == 255 {
		pix[o], pix[o+1], pix[o+2] = col.R, col.G, col.B
		return
	}
	ia := 255 - uint32(a)
	ua := uint32(a)
	pix[o] = uint8((uint32(pix[o])*ia + uint32(col.R)*ua + 127) / 255)
	pix[o+1] = uint8((uint32(pix[o+1])*ia + uint32(col.G)*ua + 127) / 255)
	pix[o+2] = uint8((uint32(pix[o+2])*ia + uint32(col.B)*ua + 127) / 255)
}

// hspan fills [x0, x1) of row y with col at coverage a.
func (p *Painter) hspan(y, x0, x1 int, col RGB, a uint8) {
	x0, x1, ok := p.span(y, x0, x1)
	if !ok || a == 0 {
		return
	}
	pix := p.c.Pixels
	o := (y*p.c.Width + x0) * 3
	if a == 255 {
		for x := x0; x < x1; x++ {
			pix[o], pix[o+1], pix[o+2] = col.R, col.G, col.B
			o += 3
		}
		return
	}
	ia, ua := 255-uint32(a), uint32(a)
	r, g, b := uint32(col.R)*ua+127, uint32(col.G)*ua+127, uint32(col.B)*ua+127
	for x := x0; x < x1; x++ {
		pix[o] = uint8((uint32(pix[o])*ia + r) / 255)
		pix[o+1] = uint8((uint32(pix[o+1])*ia + g) / 255)
		pix[o+2] = uint8((uint32(pix[o+2])*ia + b) / 255)
		o += 3
	}
}

func covToAlpha(cov float64, alpha uint8) uint8 {
	if cov <= 0 {
		return 0
	}
	if cov >= 1 {
		return alpha
	}
	return uint8(cov*float64(alpha) + 0.5)
}

// FillRect fills r with col.
func (p *Painter) FillRect(r Rect, col RGB) {
	for y := r.Y; y < r.Bottom(); y++ {
		p.hspan(y, r.X, r.Right(), col, 255)
	}
}

// FillRoundRect fills r with corner radius rad; alpha is the overall opacity.
// Edges are antialiased, and the straight middle band is filled span by span.
func (p *Painter) FillRoundRect(r Rect, rad int, col RGB, alpha uint8) {
	if r.Empty() || alpha == 0 {
		return
	}
	rad = min(rad, min(r.W, r.H)/2)
	if rad <= 0 {
		for y := r.Y; y < r.Bottom(); y++ {
			p.hspan(y, r.X, r.Right(), col, alpha)
		}
		return
	}
	fr := float64(rad)
	for y := r.Y; y < r.Bottom(); y++ {
		dyTop, dyBot := y-r.Y, r.Bottom()-1-y
		if dyTop >= rad && dyBot >= rad {
			p.hspan(y, r.X, r.Right(), col, alpha)
			continue
		}
		// Corner band: the middle is solid, the two rad-wide ends follow the arc.
		p.hspan(y, r.X+rad, r.Right()-rad, col, alpha)
		ccy := float64(r.Y) + fr
		if dyTop >= rad {
			ccy = float64(r.Bottom()) - fr
		}
		dy := float64(y) + 0.5 - ccy
		for i := 0; i < rad; i++ {
			// Left and right corner; a full circle (W == 2*rad) has both centres in
			// the same place, so the side is chosen by index, never by position.
			for side := 0; side < 2; side++ {
				cx, x := float64(r.X)+fr, r.X+i
				if side == 1 {
					cx, x = float64(r.Right())-fr, r.Right()-1-i
				}
				dx := float64(x) + 0.5 - cx
				d := math.Sqrt(dx*dx+dy*dy) - fr
				if d <= 0.5 {
					p.blend(x, y, col, covToAlpha(0.5-d, alpha))
				}
			}
		}
	}
}

// FillRoundRectV is FillRoundRect with a colour that changes from top to bottom.
func (p *Painter) FillRoundRectV(r Rect, rad int, top, bottom RGB) {
	if r.Empty() {
		return
	}
	rad = min(rad, min(r.W, r.H)/2)
	fr := float64(rad)
	for y := max(r.Y, p.clip.Y); y < min(r.Bottom(), p.clip.Bottom()); y++ {
		col := mixRGB(top, bottom, float64(y-r.Y)/float64(r.H))
		dyTop, dyBot := y-r.Y, r.Bottom()-1-y
		if dyTop >= rad && dyBot >= rad {
			p.hspan(y, r.X, r.Right(), col, 255)
			continue
		}
		// Corner band: the middle is solid, the two rad-wide ends follow the arc.
		p.hspan(y, r.X+rad, r.Right()-rad, col, 255)
		ccy := float64(r.Y) + fr
		if dyTop >= rad {
			ccy = float64(r.Bottom()) - fr
		}
		dy := float64(y) + 0.5 - ccy
		for i := 0; i < rad; i++ {
			// Left and right corner; a full circle (W == 2*rad) has both centres in
			// the same place, so the side is chosen by index, never by position.
			for side := 0; side < 2; side++ {
				cx, x := float64(r.X)+fr, r.X+i
				if side == 1 {
					cx, x = float64(r.Right())-fr, r.Right()-1-i
				}
				dx := float64(x) + 0.5 - cx
				d := math.Sqrt(dx*dx+dy*dy) - fr
				if d <= 0.5 {
					p.blend(x, y, col, covToAlpha(0.5-d, 255))
				}
			}
		}
	}
}

// FillCircle fills an antialiased disc centred on (cx, cy).
func (p *Painter) FillCircle(cx, cy, r float64, col RGB, alpha uint8) {
	y0, y1 := p.rows(cy-r-1, cy+r+1)
	for y := y0; y <= y1; y++ {
		dy := float64(y) + 0.5 - cy
		x0, x1 := p.cols(cx-r-1, cx+r+1)
		// Inside this stretch every pixel is fully covered: one span.
		if in := r - 0.5; math.Abs(dy) < in {
			half := math.Sqrt(in*in - dy*dy)
			a, b := int(math.Ceil(cx-half-0.5))+1, int(math.Floor(cx+half-0.5))-1
			if b >= a {
				p.hspan(y, a, b+1, col, alpha)
				p.discRow(x0, min(a-1, x1), y, cx, dy, r, col, alpha)
				x0 = max(b+1, x0)
			}
		}
		p.discRow(x0, x1, y, cx, dy, r, col, alpha)
	}
}

func (p *Painter) discRow(x0, x1, y int, cx, dy, r float64, col RGB, alpha uint8) {
	for x := x0; x <= x1; x++ {
		dx := float64(x) + 0.5 - cx
		if d := math.Sqrt(dx*dx+dy*dy) - r; d <= 0.5 {
			p.blend(x, y, col, covToAlpha(0.5-d, alpha))
		}
	}
}

// rows and cols turn a range of coordinates into pixels (both ends included),
// cut to the clip: a shape far larger than the screen costs no more than it.
func (p *Painter) rows(lo, hi float64) (int, int) {
	return int(math.Floor(math.Max(lo, float64(p.clip.Y)))), int(math.Ceil(math.Min(hi, float64(p.clip.Bottom()-1))))
}

func (p *Painter) cols(lo, hi float64) (int, int) {
	return int(math.Floor(math.Max(lo, float64(p.clip.X)))), int(math.Ceil(math.Min(hi, float64(p.clip.Right()-1))))
}

// StrokeRing draws an antialiased annulus centred on (cx, cy) whose outer
// radius is outerR and whose width is thick. from and to are fractions of a
// turn clockwise from 12 o'clock; [0,1] is the whole ring. round adds round
// caps, so a short arc still looks like a pill.
func (p *Painter) StrokeRing(cx, cy, outerR, thick float64, from, to float64, col RGB, alpha uint8, round bool) {
	if to <= from || thick <= 0 {
		return
	}
	rc := outerR - thick/2
	full := from <= 0 && to >= 1
	a0, a1 := from*2*math.Pi, to*2*math.Pi
	// Only a band around the centre line is ever touched: a pixel farther than
	// reach from it has no coverage. Each row visits just the two stretches of
	// that band, not the whole square around the ring.
	reach := thick/2 + 0.5
	outer := rc + reach
	inner := math.Max(0, rc-reach)
	// An arc touches only the box around its own points, grown by the reach.
	bx0, bx1, by0, by1 := cx-outerR-1, cx+outerR+1, cy-outerR-1, cy+outerR+1
	if !full {
		bx0, bx1, by0, by1 = math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
		at := func(a float64) {
			px, py := cx+rc*math.Sin(a), cy-rc*math.Cos(a)
			bx0, bx1, by0, by1 = math.Min(bx0, px), math.Max(bx1, px), math.Min(by0, py), math.Max(by1, py)
		}
		at(a0)
		at(a1)
		for k := math.Ceil(a0 / (math.Pi / 2)); k*math.Pi/2 < a1; k++ {
			at(k * math.Pi / 2) // the arc passes a compass point: the box reaches it
		}
		g := reach + 1.5
		bx0, bx1, by0, by1 = bx0-g, bx1+g, by0-g, by1+g
	}
	y0, y1 := p.rows(math.Max(cy-outerR-1, by0), math.Min(cy+outerR+1, by1))
	for y := y0; y <= y1; y++ {
		dy := float64(y) + 0.5 - cy
		if math.Abs(dy) > outer+1 {
			continue
		}
		xo := math.Sqrt(math.Max(0, outer*outer-dy*dy)) + 1
		xi := 0.0
		if math.Abs(dy) < inner {
			xi = math.Sqrt(inner*inner-dy*dy) - 1
		}
		stretch := func(lo, hi float64) { // dx from lo to hi, as pixel columns
			x0, x1 := p.cols(math.Max(cx+lo-0.5, bx0), math.Min(cx+hi-0.5, bx1))
			for x := x0; x <= x1; x++ {
				p.ringPixel(x, y, cx, cy, dy, rc, thick, a0, a1, full, col, alpha)
			}
		}
		if xi <= 0 {
			stretch(-xo, xo)
		} else {
			stretch(-xo, -xi)
			stretch(xi, xo)
		}
	}
	if round && !full {
		for _, a := range []float64{a0, a1} {
			p.FillCircle(cx+rc*math.Sin(a), cy-rc*math.Cos(a), thick/2, col, alpha)
		}
	}
}

// ringPixel blends one pixel of an arc: radial coverage times the coverage of
// the two ends of the arc.
func (p *Painter) ringPixel(x, y int, cx, cy, dy, rc, thick, a0, a1 float64, full bool, col RGB, alpha uint8) {
	dx := float64(x) + 0.5 - cx
	dist := math.Sqrt(dx*dx + dy*dy)
	radial := thick/2 - math.Abs(dist-rc) + 0.5
	if radial <= 0 {
		return
	}
	cov := math.Min(1, radial)
	if !full {
		ang := math.Atan2(dx, -dy)
		if ang < 0 {
			ang += 2 * math.Pi
		}
		// Distance in pixels (along the centre line) to each end of the arc.
		e0 := (ang - a0) * rc
		e1 := (a1 - ang) * rc
		cov *= math.Min(1, math.Max(0, e0+0.5)) * math.Min(1, math.Max(0, e1+0.5))
	}
	if cov > 0 {
		p.blend(x, y, col, covToAlpha(cov, alpha))
	}
}

// Line draws an antialiased segment of the given width with round caps.
func (p *Painter) Line(x0, y0, x1, y1, width float64, col RGB, alpha uint8) {
	hw := width / 2
	minX, maxX := math.Min(x0, x1)-hw-1, math.Max(x0, x1)+hw+1
	minY, maxY := math.Min(y0, y1)-hw-1, math.Max(y0, y1)+hw+1
	vx, vy := x1-x0, y1-y0
	l2 := vx*vx + vy*vy
	firstY, lastY := p.rows(minY, maxY)
	firstX, lastX := p.cols(minX, maxX)
	for y := firstY; y <= lastY; y++ {
		for x := firstX; x <= lastX; x++ {
			px, py := float64(x)+0.5-x0, float64(y)+0.5-y0
			t := 0.0
			if l2 > 0 {
				t = math.Max(0, math.Min(1, (px*vx+py*vy)/l2))
			}
			dx, dy := px-t*vx, py-t*vy
			d := math.Sqrt(dx*dx+dy*dy) - hw
			if d > 0.5 {
				continue
			}
			p.blend(x, y, col, covToAlpha(0.5-d, alpha))
		}
	}
}

// BlendMask composites a w×h coverage mask at (x, y) in col, scaled by alpha.
func (p *Painter) BlendMask(x, y, w, h int, mask []uint8, col RGB, alpha uint8) {
	if alpha == 0 {
		return
	}
	for j := 0; j < h; j++ {
		yy := y + j
		x0, x1, ok := p.span(yy, x, x+w)
		if !ok {
			continue
		}
		row := mask[j*w : (j+1)*w]
		pix := p.c.Pixels
		o := (yy*p.c.Width + x0) * 3
		for xx := x0; xx < x1; xx++ {
			cov := uint32(row[xx-x])
			if alpha != 255 {
				cov = (cov*uint32(alpha) + 127) / 255
			}
			if cov != 0 {
				if cov >= 255 {
					pix[o], pix[o+1], pix[o+2] = col.R, col.G, col.B
				} else {
					ic := 255 - cov
					pix[o] = uint8((uint32(pix[o])*ic + uint32(col.R)*cov + 127) / 255)
					pix[o+1] = uint8((uint32(pix[o+1])*ic + uint32(col.G)*cov + 127) / 255)
					pix[o+2] = uint8((uint32(pix[o+2])*ic + uint32(col.B)*cov + 127) / 255)
				}
			}
			o += 3
		}
	}
}
