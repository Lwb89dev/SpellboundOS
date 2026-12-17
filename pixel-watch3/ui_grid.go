//go:build linux

package main

import (
	"math"
	"sync"
	"unicode"
	"unicode/utf8"
)

// The round grid: the launcher and the first page of the settings. Two columns
// of big shaded discs with the name under each. The whole disc of the panel
// scrolls, title included; near the round edge the icons shrink just enough to
// stay inside it, so none is ever cut by the bezel. Pulled past an end, the
// rows spread apart like beads on a rubber band (see ui_scroll.go).
//
// A shaded disc is expensive to compute and cheap to copy, so each size is
// rendered once per theme and copied from then on.

// Sizes in dp. Two rows fit above the back pill at the normal text size.
const (
	gridDisc   = 104 // icon disc at full size
	gridColumn = 72  // column centre to the middle of the screen
	gridLabelW = 138
	gridTop    = 86   // first row
	gridTail   = 80   // room under the last row when there is no back pill
	gridMin    = 0.38 // smallest icon, as a part of the full one
	gridSpread = 0.12 // how much each further row trails when the band is stretched
)

type gridCell struct {
	id     string
	icon   IconID
	label  string
	letter bool // no picture of its own: show the first letter of the name
	tap    func()
}

// discLook is how a grid icon looks at its place on the screen.
type discLook struct {
	size  int   // diameter in pixels, always even
	dy    int   // how far it is kept from its place to stay on the screen
	alpha uint8 // the disc
	label uint8 // the name
}

func (c *sceneCtx) gridScene(id, title string, back bool, cells []gridCell) *uiScene {
	m, u := c.m, c.u
	vp := m.Screen()
	tail := c.dp(gridTail)
	if back {
		vp.H -= c.dp(84)
		tail = 0
	}
	disc := c.dp(gridDisc) &^ 1
	labelH := m.LineHeight(tsCaption)
	cellW, cellH := c.dp(gridLabelW), disc+c.dp(6)+labelH
	rowGap := c.dp(12)
	rows := (len(cells) + 1) / 2
	sc := c.listSceneIn(id, title, back, vp, func(b *listBuilder) {
		at := func(y float64) int { return vp.Y + int(math.Round(y-b.off)) }
		if y := at(0); y+c.dp(gridTop) > 0 {
			r := m.FitRect(c.dp(34), c.dp(40), c.dp(8))
			lh := m.LineHeight(tsLabel)
			r.Y, r.H = y+c.dp(54)-lh/2, lh
			b.add(&uiItem{kind: kTitle, r: r, label: title})
		}
		b.y = float64(c.dp(gridTop))
		pull := u.navS.scroller(id).stretch()
		for row := 0; row < rows; row++ {
			y := b.y
			if pull < 0 {
				y -= pull * gridSpread * float64(row)
			} else if pull > 0 {
				y -= pull * gridSpread * float64(rows-1-row)
			}
			b.y += float64(cellH + rowGap)
			top := at(y)
			if top >= vp.Bottom() || top+cellH <= vp.Y {
				continue
			}
			for i := 2 * row; i < min(2*row+2, len(cells)); i++ {
				cell := cells[i]
				dx := c.dp(gridColumn)
				if i%2 == 0 {
					dx = -dx
				}
				it := &uiItem{id: cell.id, kind: kApp, enabled: true, icon: cell.icon, label: cell.label, tap: cell.tap,
					r: Rect{m.W/2 + dx - cellW/2, top, cellW, cellH}}
				if cell.letter {
					it.icon, it.value = IconNone, firstLetter(cell.label)
				}
				it.label = m.Ellipsize(tsCaption, it.label, cellW)
				it.mix = u.mixFor("press-"+cell.id, boolF(u.pressedID == cell.id))
				it.disc = gridLook(m, vp, it.r, disc, m.TextWidth(tsCaption, it.label), it.mix)
				b.add(it)
			}
		}
		b.y += float64(tail - rowGap)
	})
	sc.chrome, sc.noFades = nil, true // the title scrolls with the rest
	return sc
}

// firstLetter is the initial of a name, in upper case.
func firstLetter(s string) string {
	r, _ := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r))
}

// gridLook sizes the icon of a cell so that it stays inside the round screen
// and above the lower end of the viewport. Where not even the smallest icon
// fits, it waits just inside the edge, fainter the further away its place is:
// icons seem to come out of the rim and grow.
func gridLook(m Metrics, vp Rect, r Rect, disc, labelW int, press float64) discLook {
	cx, cy := float64(r.CX())-m.CX, float64(r.Y)+float64(disc)/2
	full := float64(disc) / 2
	least := full * gridMin
	reach := math.Sqrt(math.Max(0, (m.R-least)*(m.R-least)-cx*cx)) // furthest centre from the middle
	low, high := m.CY-reach, m.CY+reach
	if vp.Bottom() < m.H {
		high = math.Min(high, float64(vp.Bottom())-least)
	}
	at := clampF(cy, low, high)
	room := m.R - math.Hypot(cx, at-m.CY)
	if vp.Bottom() < m.H {
		room = math.Min(room, float64(vp.Bottom())-at)
	}
	look := discLook{dy: int(math.Round(at - cy)), alpha: uint8(255 * clampF(1-math.Abs(at-cy)/float64(m.dp(40)), 0, 1))}
	look.size = max(8, int(2*clampF(room, least, full)*(1-0.1*press)+0.5)&^1)

	far := math.Max(math.Abs(float64(r.Bottom())-m.CY), math.Abs(float64(r.Y+disc)-m.CY))
	left := m.R - math.Hypot(math.Abs(cx)+float64(labelW)/2, far)
	if vp.Bottom() < m.H {
		left = math.Min(left, float64(vp.Bottom()-r.Bottom()))
	}
	look.label = uint8(255 * clampF(1+left/float64(m.dp(22)), 0, 1))
	return look
}

func drawGridApp(dc *drawCtx, it *uiItem) {
	m, th, p := dc.m, dc.th, dc.p
	full := m.dp(gridDisc) &^ 1
	cx, cy := it.r.CX(), it.r.Y+full/2+it.disc.dy
	if it.disc.alpha > 0 {
		drawDisc(dc, th, cx, cy, it.disc.size, it.icon, it.value, it.disc.alpha)
	}
	if it.disc.label > 0 {
		x := cx - m.TextWidth(tsCaption, it.label)/2
		lh := m.LineHeight(tsCaption)
		// The name follows the disc when that shrinks.
		y := it.r.Bottom() - lh - (full-it.disc.size)/4
		p.TextAlpha(m, x, y+(lh+m.CapHeight(tsCaption))/2, it.label, tsCaption, th.TextPrimary, it.disc.label)
	}
}

// drawDisc draws a shaded disc of a diameter around (cx, cy) with a picture on
// it, or a letter where there is none.
func drawDisc(dc *drawCtx, th *Theme, cx, cy, size int, icon IconID, letter string, alpha uint8) {
	m, p := dc.m, dc.p
	s := discFor(th, size)
	p.sprite(cx-s.w/2, cy-s.w/2, s, alpha)
	// The picture stands a little off the disc: a soft dark copy below it.
	ink, drop := th.TextPrimary, max(1, m.dp(2))
	shade := uint8(uint32(alpha) * 110 / 255)
	if th.HighContrast {
		shade = 0
	}
	if letter != "" {
		lm := m
		lm.S = float64(size) / gridDisc
		lm.TextScale = 1 // a picture, not a text
		ts := TextStyle{WeightBold, 46, false}
		x, base := cx-lm.TextWidth(ts, letter)/2, cy+lm.CapHeight(ts)/2
		if shade > 0 {
			p.TextAlpha(lm, x, base+drop, letter, ts, RGB{}, shade)
		}
		p.TextAlpha(lm, x, base, letter, ts, ink, alpha)
		return
	}
	sz := gridIconSize(size)
	box := Rect{cx - sz/2, cy - sz/2, sz, sz}
	if shade > 0 {
		p.Icon(icon, box.Offset(0, drop), RGB{}, shade, false)
	}
	p.Icon(icon, box, ink, alpha, false)
}

func gridIconSize(disc int) int { return (disc * 46 / 100) &^ 1 }

// ---- shaded discs ----------------------------------------------------------

// discSprite is a w×w picture with its own coverage. rgb is premultiplied.
// solid is, for every row, the stretch of fully covered pixels: those are
// copied, only the edge and the glow are blended.
type discSprite struct {
	w     int
	rgb   []uint8
	a     []uint8
	solid [][2]int
}

type discKey struct {
	size     int
	accent   RGB
	contrast bool
}

var (
	discMu    sync.Mutex
	discCache = map[discKey]*discSprite{}
)

const discCacheMax = 120 // about 4 MB

// discFor returns the shaded disc of a diameter in the colours of the theme.
func discFor(th *Theme, size int) *discSprite {
	k := discKey{size, th.Accent, th.HighContrast}
	discMu.Lock()
	defer discMu.Unlock()
	if s, ok := discCache[k]; ok {
		return s
	}
	if len(discCache) >= discCacheMax { // a new accent, or many apps: start again
		clear(discCache)
	}
	s := renderDisc(th, size)
	discCache[k] = s
	return s
}

// discColours are the two ends of the shading: a light grey on top that turns
// into a dark tone of the accent below. The tone is as strong as it can be with
// white still readable on it, whatever the accent.
func discColours(th *Theme) (top, bottom RGB) {
	top = mixRGB(RGB{0x60, 0x60, 0x68}, th.Accent, 0.05)
	dark := RGB{0x1C, 0x1C, 0x20}
	t := 0.66
	for t > 0.1 && contrastRatio(RGB{255, 255, 255}, mixRGB(dark, th.Accent, t)) < 5 {
		t -= 0.02
	}
	return top, mixRGB(dark, th.Accent, t)
}

func renderDisc(th *Theme, size int) *discSprite {
	r := float64(size) / 2
	glow := math.Max(2, r*0.14) // light that leaves the disc below
	pad := int(math.Ceil(glow))
	w := size + 2*pad
	s := &discSprite{w: w, rgb: make([]uint8, 3*w*w), a: make([]uint8, w*w), solid: make([][2]int, w)}
	top, bottom := discColours(th)
	white := RGB{255, 255, 255}
	rim := math.Max(1.2, r*0.035)
	for y := 0; y < w; y++ {
		lo, hi := w, 0
		for x := 0; x < w; x++ {
			dx, dy := float64(x)+0.5-float64(w)/2, float64(y)+0.5-float64(w)/2
			d := math.Hypot(dx, dy)
			cov := covClamp(r - d + 0.5)
			u, v := dx/r, dy/r
			var col RGB
			if th.HighContrast {
				col = th.Surface
				col = mixRGB(col, th.TextSecondary, covClamp(d-(r-2*rim)+0.5))
			} else {
				// Lit from the top left, rounding away towards the edge.
				t := clampF(0.5+0.5*(0.30*u+0.95*v), 0, 1)
				col = mixRGB(top, bottom, math.Pow(t, 1.7))
				q := math.Min(1, d/r)
				col = mixRGB(col, RGB{}, 0.30*q*q*q*q*q*q)
				// A soft reflection near the top, and a bright edge that fades
				// to the accent on the lower side.
				hx, hy := u+0.18, v+0.60
				col = mixRGB(col, white, 0.20*math.Exp(-hx*hx/0.28-hy*hy/0.07))
				edge := covClamp(1 - math.Abs(r-rim-d)/rim)
				if v < 0 {
					col = mixRGB(col, white, 0.42*edge*-v)
				} else {
					col = mixRGB(col, th.Accent, 0.55*edge*v)
				}
			}
			out := 0.0
			if !th.HighContrast && cov < 1 && dy > 0 {
				f := covClamp(1 - (d-r)/glow)
				out = 0.34 * f * f * v / math.Max(1, d/r)
			}
			a := cov + (1-cov)*out
			o := y*w + x
			s.a[o] = uint8(a*255 + 0.5)
			mix := func(in, g uint8) uint8 {
				return uint8(math.Min(a*255, float64(in)*cov+float64(g)*(1-cov)*out) + 0.5)
			}
			s.rgb[3*o], s.rgb[3*o+1], s.rgb[3*o+2] = mix(col.R, th.Accent.R), mix(col.G, th.Accent.G), mix(col.B, th.Accent.B)
			if s.a[o] == 255 {
				lo, hi = min(lo, x), x+1
			}
		}
		if hi > lo {
			s.solid[y] = [2]int{lo, hi}
		}
	}
	return s
}

// sprite draws s with its top left corner at (x, y).
func (p *Painter) sprite(x, y int, s *discSprite, alpha uint8) {
	if alpha == 0 {
		return
	}
	for j := 0; j < s.w; j++ {
		x0, x1, ok := p.span(y+j, x, x+s.w)
		if !ok {
			continue
		}
		base := ((y+j)*p.c.Width + x) * 3
		row, cov := s.rgb[j*s.w*3:(j+1)*s.w*3], s.a[j*s.w:(j+1)*s.w]
		i, end := x0-x, x1-x
		lo, hi := max(s.solid[j][0], i), min(s.solid[j][1], end)
		if alpha == 255 && hi > lo {
			p.blendPre(base, row, cov, i, lo, 255)
			copy(p.c.Pixels[base+3*lo:base+3*hi], row[3*lo:3*hi])
			i = hi
		}
		p.blendPre(base, row, cov, i, end, alpha)
	}
}

// blendPre blends the premultiplied pixels [i, end) of a row that starts at
// byte base of the canvas.
func (p *Painter) blendPre(base int, row, cov []uint8, i, end int, alpha uint8) {
	pix := p.c.Pixels
	al := uint32(alpha)
	for ; i < end; i++ {
		a := uint32(cov[i])
		if a == 0 {
			continue
		}
		o := base + 3*i
		ia := 255*255 - a*al
		pix[o] = uint8((uint32(pix[o])*ia + uint32(row[3*i])*al*255 + 32512) / 65025)
		pix[o+1] = uint8((uint32(pix[o+1])*ia + uint32(row[3*i+1])*al*255 + 32512) / 65025)
		pix[o+2] = uint8((uint32(pix[o+2])*ia + uint32(row[3*i+2])*al*255 + 32512) / 65025)
	}
}

// warmGrid renders the discs and the pictures at every size they take while
// scrolling, so the first scroll has nothing left to compute.
func warmGrid(m Metrics, th Theme, stale func() bool) {
	full := m.dp(gridDisc) &^ 1
	var last int
	for size := full; size >= int(float64(full)*gridMin)&^1; size -= 2 {
		if stale() {
			return
		}
		discFor(&th, size)
		if px := gridIconSize(size); px != last {
			warmIcons(px)
			last = px
		}
	}
}
