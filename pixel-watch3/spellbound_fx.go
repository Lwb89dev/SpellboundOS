//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// Native pure-Go ARM64 procedural SpellboundFx engine.
//
// Reproduces the visual design of fx/spellbound-fx.js (stepped leader, return stroke,
// ground arcs, sparks, progressive electricity-written sats digits, energy-traced heart,
// speech bubble outline and mention pulse) with zero JS runtime, zero video/GIF files,
// reusable preallocated linear HDR buffers, LUT-accelerated Gaussian bloom + tone mapping,
// circular OLED clipping, and full accessibility/privacy controls.

const (
	fxExpLUTSize  = 1024
	fxExpLUTMax   = 8.0
	fxToneLUTSize = 2048
	fxToneLUTMax  = 8.0
	fxExposure    = 1.15
	fxGamma       = 1.5
)

var (
	fxExpLUT  [fxExpLUTSize + 1]float32
	fxToneLUT [fxToneLUTSize + 1]uint8
)

func init() {
	for i := 0; i <= fxExpLUTSize; i++ {
		x := (float64(i) / float64(fxExpLUTSize)) * fxExpLUTMax
		fxExpLUT[i] = float32(math.Exp(-x))
	}
	for i := 0; i <= fxToneLUTSize; i++ {
		lin := (float64(i) / float64(fxToneLUTSize)) * fxToneLUTMax
		mapped := math.Pow(1.0-math.Exp(-lin*fxExposure), 1.0/fxGamma)
		if mapped < 0 {
			mapped = 0
		} else if mapped > 1 {
			mapped = 1
		}
		fxToneLUT[i] = uint8(math.Round(mapped * 255.0))
	}
}

func fastExpNeg(x float32) float32 {
	if x <= 0 {
		return 1
	}
	if x >= fxExpLUTMax {
		return 0
	}
	idx := int(x * (fxExpLUTSize / fxExpLUTMax))
	return fxExpLUT[idx]
}

func fastToneMap(lin float32) uint8 {
	if lin <= 0 {
		return 0
	}
	if lin >= fxToneLUTMax {
		return 255
	}
	idx := int(lin * (fxToneLUTSize / fxToneLUTMax))
	return fxToneLUT[idx]
}

// FxKind selects which procedural Nostr animation to render.
type FxKind string

const (
	FxZap     FxKind = "zap"
	FxLike    FxKind = "like"
	FxComment FxKind = "comment"
	FxMention FxKind = "mention"
)

// FxOptions configures one deterministic procedural SpellboundFx instance.
type FxOptions struct {
	Kind               FxKind
	Client             string
	Author             string
	Summary            string
	AmountSats         uint64
	VerificationStatus string
	Seed               uint32
	Width              int
	Height             int
	InternalScale      int // 0 = auto (2x for >=360px), 1 = native 1:1, 2 = 2x internal downscale
	ReducedMotion      bool
	NoFlash            bool
	DisableSatsScaling bool
	HideZapAmount      bool
	LowBattery         bool
}

type fxRGB [3]float32

type fxTheme struct {
	id        string
	name      string
	accent    fxRGB
	accent2   fxRGB
	sky       fxRGB
	heartEdge fxRGB
	heartCore fxRGB
	cream     fxRGB
}

func fxHex(v uint32) fxRGB {
	return fxRGB{
		float32((v>>16)&0xFF) / 255.0,
		float32((v>>8)&0xFF) / 255.0,
		float32(v&0xFF) / 255.0,
	}
}

var (
	fxBoltCore  = fxRGB{1, 1, 1}
	fxBoltMid   = fxRGB{0.55, 0.80, 1.0}
	fxBoltOuter = fxRGB{0.46, 0.36, 1.0}
	fxGold      = fxRGB{1.0, 0.80, 0.25}
	fxGoldHot   = fxRGB{1.0, 0.95, 0.70}
	fxEmber     = fxRGB{1.0, 0.50, 0.12}
)

func fxThemeOf(client string) fxTheme {
	c := strings.ToLower(strings.TrimSpace(client))
	switch {
	case strings.Contains(c, "outkast") || strings.Contains(c, "librenostr"):
		return fxTheme{
			id: "outkast", name: "OUTKAST",
			accent: fxHex(0xFF6238), accent2: fxHex(0xFFB86B), sky: fxHex(0x5B48FF),
			heartEdge: fxHex(0xFF2E22), heartCore: fxHex(0xFF9A62), cream: fxHex(0xFFD8B8),
		}
	case strings.Contains(c, "mialuna"):
		return fxTheme{
			id: "mialuna", name: "MIALUNA",
			accent: fxHex(0xEFA1AC), accent2: fxHex(0xA49BBE), sky: fxHex(0x6F6BD8),
			heartEdge: fxHex(0xDC3F74), heartCore: fxHex(0xFFA3BD), cream: fxHex(0xFFF3DF),
		}
	case strings.Contains(c, "amethyst"):
		return fxTheme{
			id: "amethyst", name: "AMETHYST",
			accent: fxHex(0x8B5CF6), accent2: fxHex(0xC4B5FD), sky: fxHex(0x5B21B6),
			heartEdge: fxHex(0xA855F7), heartCore: fxHex(0xE9D5FF), cream: fxHex(0xF5F3FF),
		}
	case strings.Contains(c, "primal"):
		return fxTheme{
			id: "primal", name: "PRIMAL",
			accent: fxHex(0x22D3EE), accent2: fxHex(0x38BDF8), sky: fxHex(0x0369A1),
			heartEdge: fxHex(0x0EA5E9), heartCore: fxHex(0xBAE6FD), cream: fxHex(0xE0F2FE),
		}
	case strings.Contains(c, "firewisp") || strings.Contains(c, "tbone"):
		return fxTheme{
			id: "firewisp", name: "FIREWISP",
			accent: fxHex(0xF97316), accent2: fxHex(0xFACC15), sky: fxHex(0x7C2D12),
			heartEdge: fxHex(0xEA580C), heartCore: fxHex(0xFDE047), cream: fxHex(0xFEF9C3),
		}
	default:
		name := "NOSTR"
		if trimmed := strings.ToUpper(strings.TrimSpace(client)); trimmed != "" && len(trimmed) <= 12 {
			name = trimmed
		}
		return fxTheme{
			id: "default", name: name,
			accent: fxHex(0x8A6CFF), accent2: fxHex(0x00D2D3), sky: fxHex(0x4A5CFF),
			heartEdge: fxHex(0xE0264F), heartCore: fxHex(0xFF8FA6), cream: fxHex(0xFFE4EA),
		}
	}
}

// Deterministic PRNG identical to fx/spellbound-fx.js mulberry32 + hash2.
type fxRNG struct {
	state uint32
}

func newFxRNG(seed uint32) *fxRNG {
	return &fxRNG{state: seed}
}

func (r *fxRNG) next() float64 {
	r.state += 0x6d2b79f5
	t := r.state
	t = (t ^ (t >> 15)) * (t | 1)
	t ^= t + (t^(t>>7))*(t|61)
	return float64(t^(t>>14)) / 4294967296.0
}

func fxHash2(a, b uint32) uint32 {
	h := (a * 0x9e3779b1) ^ (b * 0x85ebca6b)
	h ^= h >> 15
	h *= 0x2c1b3c6d
	h ^= h >> 12
	h *= 0x297a2d39
	h ^= h >> 15
	return h
}

func fxFrameRNG(seed, tag, tick uint32) *fxRNG {
	return newFxRNG(fxHash2(fxHash2(seed, tag), tick))
}

func fxClamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func fxLerp(a, b, t float64) float64 { return a + (b-a)*t }

func fxSmoothstep(a, b, v float64) float64 {
	if b <= a {
		if v >= b {
			return 1
		}
		return 0
	}
	t := fxClamp((v-a)/(b-a), 0, 1)
	return t * t * (3 - 2*t)
}

func fxEaseOutCubic(t float64) float64 {
	u := 1 - fxClamp(t, 0, 1)
	return 1 - u*u*u
}

func fxEaseOutBack(t float64) float64 {
	const c1 = 1.70158
	const c3 = c1 + 1
	u := fxClamp(t, 0, 1) - 1
	return 1 + c3*u*u*u + c1*u*u
}

func fxMixColor(a, b fxRGB, t float64) fxRGB {
	ft := float32(fxClamp(t, 0, 1))
	return fxRGB{
		a[0] + (b[0]-a[0])*ft,
		a[1] + (b[1]-a[1])*ft,
		a[2] + (b[2]-a[2])*ft,
	}
}

func fxToLinear(c fxRGB) fxRGB {
	var out fxRGB
	for i := 0; i < 3; i++ {
		d := fxClamp(float64(c[i]), 0, 0.995)
		out[i] = float32(-math.Log(1.0-math.Pow(d, fxGamma)) / fxExposure)
	}
	return out
}

// FormatZapAmount formats a satoshi count cleanly (exact for <10M, compact suffix >=10M).
func FormatZapAmount(sats uint64) string {
	if sats >= 10_000_000 {
		units := []struct {
			div float64
			suf string
		}{
			{1e12, "T"},
			{1e9, "B"},
			{1e6, "M"},
		}
		for i, u := range units {
			v := float64(sats) / u.div
			if v >= 1 || i == len(units)-1 {
				if v >= 100 {
					return fmt.Sprintf("%d%s", int64(math.Round(v)), u.suf)
				}
				return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", math.Round(v*10)/10), "0"), ".") + u.suf
			}
		}
	}
	raw := strconv.FormatUint(sats, 10)
	if len(raw) <= 3 {
		return raw
	}
	var b strings.Builder
	rem := len(raw) % 3
	if rem > 0 {
		b.WriteString(raw[:rem])
	}
	for i := rem; i < len(raw); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(raw[i : i+3])
	}
	return b.String()
}

// ZapTier maps satoshis logarithmically into visual intensity tiers 0..4:
// 0: 1..99, 1: 100..999, 2: 1k..9,999, 3: 10k..99,999, 4: 100k+.
func ZapTier(sats uint64) int {
	if sats < 100 {
		return 0
	}
	tier := int(math.Floor(math.Log10(float64(sats)))) - 1
	if tier < 0 {
		return 0
	}
	if tier > 4 {
		return 4
	}
	return tier
}

type fxPoint struct {
	x, y float64
}

type fxBoltBranch struct {
	pts    []fxPoint
	cum    []float64
	fork   float64
	parent int
	anchor float64
	start  float64
	level  int
}

type fxBolt struct {
	main     []fxPoint
	cum      []float64
	total    float64
	branches []fxBoltBranch
}

type fxLeaderStep struct {
	t0, t1, p0, p1 float64
}

type fxSpark struct {
	t, a, v, life, size, heat float64
}

type fxCell struct {
	x, y  float64
	tc    float64
	phase float64
}

type fxMote struct {
	cell   fxCell
	cx, cy float64
	fly    float64
}

type fxLabel struct {
	cells []fxPoint
	size  float64
	color fxRGB
	alpha float64
	at    float64
}

type fxStroke struct {
	off, amp, tau float64
}

type fxBurstParticle struct {
	a, v, life, size, tone float64
	heart                  bool
}

// fxSurface is a reusable linear HDR accumulation buffer with precomputed circular mask.
type fxSurface struct {
	w, h        int
	acc         []float32 // len = w * h * 3
	mask        []float32 // len = w * h
	circleAlpha []float32 // len = w * h (anti-aliased circular OLED clip)
	rgb8        []uint8   // len = w * h * 3 (reusable tone-mapped scratch for 2x upscale)
	upW, upH    int
	upMask      []uint8 // len = upW * upH (0..255 full-res circular OLED clip)
	bx0, by0    int
	bx1, by1    int
}

func newFxSurface(w, h int) *fxSurface {
	s := &fxSurface{
		w:           w,
		h:           h,
		acc:         make([]float32, w*h*3),
		mask:        make([]float32, w*h),
		circleAlpha: make([]float32, w*h),
		bx0:         w,
		by0:         h,
		bx1:         -1,
		by1:         -1,
	}
	cx := float64(w) / 2.0
	cy := float64(h) / 2.0
	rad := float64(min(w, h)) / 2.0
	for y := 0; y < h; y++ {
		dy := float64(y) + 0.5 - cy
		for x := 0; x < w; x++ {
			dx := float64(x) + 0.5 - cx
			d := math.Hypot(dx, dy)
			m := fxClamp(rad-d+0.5, 0, 1)
			s.circleAlpha[y*w+x] = float32(m)
		}
	}
	return s
}

func (s *fxSurface) ensureSize(w, h int) *fxSurface {
	if s != nil && s.w == w && s.h == h {
		return s
	}
	return newFxSurface(w, h)
}

func (s *fxSurface) clear() {
	clear(s.acc)
	s.bx0, s.by0, s.bx1, s.by1 = s.w, s.h, -1, -1
}

func (s *fxSurface) touch(x0, y0, x1, y1 int) {
	if x0 < s.bx0 {
		s.bx0 = x0
	}
	if y0 < s.by0 {
		s.by0 = y0
	}
	if x1 > s.bx1 {
		s.bx1 = x1
	}
	if y1 > s.by1 {
		s.by1 = y1
	}
}

func (s *fxSurface) bbox(minX, minY, maxX, maxY float64) (int, int, int, int) {
	x0 := max(0, int(math.Floor(minX)))
	y0 := max(0, int(math.Floor(minY)))
	x1 := min(s.w-1, int(math.Ceil(maxX)))
	y1 := min(s.h-1, int(math.Ceil(maxY)))
	return x0, y0, x1, y1
}

func (s *fxSurface) flush(c fxRGB, alpha float64) {
	if s.bx1 < s.bx0 || s.by1 < s.by0 {
		return
	}
	a := float32(alpha)
	cr, cg, cb := c[0]*a, c[1]*a, c[2]*a
	w := s.w
	acc := s.acc
	mask := s.mask
	for y := s.by0; y <= s.by1; y++ {
		row := y * w
		for x := s.bx0; x <= s.bx1; x++ {
			i := row + x
			v := mask[i]
			if v > 0 {
				i3 := i * 3
				acc[i3] += cr * v
				acc[i3+1] += cg * v
				acc[i3+2] += cb * v
				mask[i] = 0
			}
		}
	}
	s.bx0, s.by0, s.bx1, s.by1 = s.w, s.h, -1, -1
}

func (s *fxSurface) stampSegment(ax, ay, bx, by, half, sigma, gg float64) {
	reach := half + 0.5
	if sigma > 0 {
		reach += sigma * 2.5
	}
	x0, y0, x1, y1 := s.bbox(min(ax, bx)-reach, min(ay, by)-reach, max(ax, bx)+reach, max(ay, by)+reach)
	if x1 < x0 || y1 < y0 {
		return
	}
	s.touch(x0, y0, x1, y1)
	dx := bx - ax
	dy := by - ay
	len2 := dx*dx + dy*dy
	if len2 == 0 {
		len2 = 1
	}
	invLen2 := 1.0 / len2
	invSig := float32(0)
	if sigma > 0 {
		invSig = float32(1.0 / (2.0 * sigma * sigma))
	}
	gg32 := float32(gg)
	halfPlus := float32(half + 0.5)
	reach2 := float32(reach * reach)
	w := s.w
	mask := s.mask

	for y := y0; y <= y1; y++ {
		py := float64(y) + 0.5 - ay
		row := y * w
		for x := x0; x <= x1; x++ {
			px := float64(x) + 0.5 - ax
			t := (px*dx + py*dy) * invLen2
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			ex := float32(px - dx*t)
			ey := float32(py - dy*t)
			d2 := ex*ex + ey*ey
			if d2 > reach2 {
				continue
			}
			d := float32(math.Sqrt(float64(d2)))
			v := halfPlus - d
			if v < 0 {
				v = 0
			} else if v > 1 {
				v = 1
			}
			if invSig > 0 {
				v += gg32 * fastExpNeg(d2*invSig)
			}
			i := row + x
			if v > mask[i] {
				mask[i] = v
			}
		}
	}
}

func (s *fxSurface) drawLine(pts []fxPoint, ox, oy, width float64, c fxRGB, alpha, glow, gg float64) {
	if len(pts) == 0 || alpha <= 0.002 {
		return
	}
	half := width / 2.0
	sigma := glow * 0.5
	if len(pts) == 1 {
		s.stampSegment(pts[0].x+ox, pts[0].y+oy, pts[0].x+ox, pts[0].y+oy, half, sigma, gg)
	} else {
		for i := 1; i < len(pts); i++ {
			s.stampSegment(pts[i-1].x+ox, pts[i-1].y+oy, pts[i].x+ox, pts[i].y+oy, half, sigma, gg)
		}
	}
	s.flush(c, alpha)
}

func (s *fxSurface) drawDot(x, y, ox, oy, r float64, c fxRGB, alpha, glow, gg float64, box bool) {
	if alpha <= 0.002 {
		return
	}
	cx := x + ox
	cy := y + oy
	sigma := glow * 0.5
	reach := r + 0.5 + sigma*2.5
	x0, y0, x1, y1 := s.bbox(cx-reach, cy-reach, cx+reach, cy+reach)
	if x1 < x0 || y1 < y0 {
		return
	}
	s.touch(x0, y0, x1, y1)
	invSig := float32(0)
	if sigma > 0 {
		invSig = float32(1.0 / (2.0 * sigma * sigma))
	}
	r32 := float32(r)
	rPlus := float32(r + 0.5)
	gg32 := float32(gg)
	w := s.w
	mask := s.mask

	for py := y0; py <= y1; py++ {
		dy := float32(float64(py) + 0.5 - cy)
		ady := dy
		if ady < 0 {
			ady = -ady
		}
		row := py * w
		for px := x0; px <= x1; px++ {
			dx := float32(float64(px) + 0.5 - cx)
			var d float32
			if box {
				adx := dx
				if adx < 0 {
					adx = -adx
				}
				if adx > ady {
					d = adx
				} else {
					d = ady
				}
			} else {
				d = float32(math.Sqrt(float64(dx*dx + dy*dy)))
			}
			v := rPlus - d
			if v < 0 {
				v = 0
			} else if v > 1 {
				v = 1
			}
			if invSig > 0 {
				g := d - r32
				if g < 0 {
					g = 0
				}
				v += gg32 * fastExpNeg(g*g*invSig)
			}
			i := row + px
			if v > mask[i] {
				mask[i] = v
			}
		}
	}
	s.flush(c, alpha)
}

func (s *fxSurface) drawCells(pts []fxPoint, ox, oy, size float64, c fxRGB, alpha, glow float64) {
	if len(pts) == 0 || alpha <= 0.002 {
		return
	}
	lin := fxToLinear(c)
	r := size / 2.0
	for _, p := range pts {
		s.drawDot(p.x, p.y, ox, oy, r, lin, alpha, glow, 0.5, true)
	}
}

func (s *fxSurface) drawRing(x, y, ox, oy, rx, ry, width float64, c fxRGB, alpha, glow float64) {
	if alpha <= 0.002 || rx <= 0 || ry <= 0 {
		return
	}
	cx := x + ox
	cy := y + oy
	half := width / 2.0
	sigma := glow * 0.5
	circ := math.Pi * (3*(rx+ry) - math.Sqrt((3*rx+ry)*(rx+3*ry)))
	n := int(math.Ceil(circ / 8.0))
	if n < 32 {
		n = 32
	} else if n > 128 {
		n = 128
	}
	px := cx + rx
	py := cy
	for i := 1; i <= n; i++ {
		th := (float64(i) / float64(n)) * 2 * math.Pi
		nx := cx + math.Cos(th)*rx
		ny := cy + math.Sin(th)*ry
		s.stampSegment(px, py, nx, ny, half, sigma, 0.6)
		px, py = nx, ny
	}
	s.flush(c, alpha)
}

func (s *fxSurface) drawPoly(pts []fxPoint, ox, oy float64, edgeCol, coreCol fxRGB, alpha, glow float64) {
	n := len(pts)
	if n < 3 || alpha <= 0.002 {
		return
	}
	edge := fxToLinear(edgeCol)
	core := fxToLinear(coreCol)
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	shifted := make([]fxPoint, n)
	for i, p := range pts {
		sx, sy := p.x+ox, p.y+oy
		shifted[i] = fxPoint{sx, sy}
		if sx < minX {
			minX = sx
		}
		if sx > maxX {
			maxX = sx
		}
		if sy < minY {
			minY = sy
		}
		if sy > maxY {
			maxY = sy
		}
	}
	sigma := glow * 0.5
	reach := 0.5 + sigma*2.5
	x0, y0, x1, y1 := s.bbox(minX-reach, minY-reach, maxX+reach, maxY+reach)
	if x1 < x0 || y1 < y0 {
		return
	}
	cx := (minX + maxX) / 2.0
	cy := (minY + maxY) / 2.0
	rad := max(maxX-minX, maxY-minY) / 2.0
	if rad <= 0 {
		rad = 1
	}
	invSig := float32(0)
	if sigma > 0 {
		invSig = float32(1.0 / (2.0 * sigma * sigma))
	}
	a32 := float32(alpha)
	w := s.w
	acc := s.acc

	for y := y0; y <= y1; y++ {
		py := float64(y) + 0.5
		row := y * w
		for x := x0; x <= x1; x++ {
			px := float64(x) + 0.5
			inside := false
			d2 := math.Inf(1)
			for i, j := 0, n-1; i < n; j, i = i, i+1 {
				ax, ay := shifted[j].x, shifted[j].y
				bx, by := shifted[i].x, shifted[i].y
				if (ay > py) != (by > py) && px < ((bx-ax)*(py-ay))/(by-ay)+ax {
					inside = !inside
				}
				ex, ey := bx-ax, by-ay
				l2 := ex*ex + ey*ey
				if l2 == 0 {
					l2 = 1
				}
				t := fxClamp(((px-ax)*ex+(py-ay)*ey)/l2, 0, 1)
				qx := px - (ax + ex*t)
				qy := py - (ay + ey*t)
				dd := qx*qx + qy*qy
				if dd < d2 {
					d2 = dd
				}
			}
			d := math.Sqrt(d2)
			var v float32
			if inside {
				v = float32(fxClamp(d+0.5, 0, 1))
			} else {
				v = float32(fxClamp(0.5-d, 0, 1))
				if invSig > 0 {
					v += 0.7 * fastExpNeg(float32(d2)*invSig)
				}
			}
			if v <= 0.002 {
				continue
			}
			k := float32(fxClamp(math.Hypot(px-cx, py-cy)/rad, 0, 1))
			m := k * k // fast smooth radial gradient approximation to k^1.2
			av := a32 * v
			i3 := (row + x) * 3
			acc[i3] += (core[0] + (edge[0]-core[0])*m) * av
			acc[i3+1] += (core[1] + (edge[1]-core[1])*m) * av
			acc[i3+2] += (core[2] + (edge[2]-core[2])*m) * av
		}
	}
}

func (s *fxSurface) addSky(cx, cy, r float64, c fxRGB, alpha float64) {
	if alpha <= 0.002 || r <= 0 {
		return
	}
	inv := float32(2.2 / (r * r))
	a32 := float32(alpha)
	w, h := s.w, s.h
	acc := s.acc
	for y := 0; y < h; y++ {
		dy := float32(float64(y) + 0.5 - cy)
		dy2 := dy * dy
		row := y * w
		for x := 0; x < w; x++ {
			dx := float32(float64(x) + 0.5 - cx)
			v := a32 * fastExpNeg((dx*dx+dy2)*inv)
			if v < 0.002 {
				continue
			}
			i3 := (row + x) * 3
			acc[i3] += c[0] * v
			acc[i3+1] += c[1] * v
			acc[i3+2] += c[2] * v
		}
	}
}

func (s *fxSurface) ensureUpscaleMask(dstW, dstH int) []uint8 {
	if s.upW == dstW && s.upH == dstH && len(s.upMask) == dstW*dstH {
		return s.upMask
	}
	s.upW = dstW
	s.upH = dstH
	s.upMask = make([]uint8, dstW*dstH)
	cx := float64(dstW) / 2.0
	cy := float64(dstH) / 2.0
	rad := float64(min(dstW, dstH)) / 2.0
	for y := 0; y < dstH; y++ {
		dy := float64(y) + 0.5 - cy
		row := y * dstW
		for x := 0; x < dstW; x++ {
			dx := float64(x) + 0.5 - cx
			d := math.Hypot(dx, dy)
			m := fxClamp(rad-d+0.5, 0, 1)
			s.upMask[row+x] = uint8(math.Round(m * 255.0))
		}
	}
	return s.upMask
}

func (s *fxSurface) blit2xToCanvas(dst *Canvas, flashCol fxRGB, flashAlpha float64) {
	sw, sh := s.w, s.h
	dw, dh := dst.Width, dst.Height
	if len(s.rgb8) != sw*sh*3 {
		s.rgb8 = make([]uint8, sw*sh*3)
	}
	upMask := s.ensureUpscaleMask(dw, dh)

	hasFlash := flashAlpha > 0.004
	fa := float32(flashAlpha)
	fr, fg, fb := flashCol[0]*fa*255.0, flashCol[1]*fa*255.0, flashCol[2]*fa*255.0
	acc := s.acc
	rgb := s.rgb8

	// Pass 1: tone-map low-res HDR surface once (4x fewer tone-maps than native).
	nPix := sw * sh
	if hasFlash {
		for i := 0; i < nPix; i++ {
			i3 := i * 3
			r := float32(fastToneMap(acc[i3])) + fr
			g := float32(fastToneMap(acc[i3+1])) + fg
			b := float32(fastToneMap(acc[i3+2])) + fb
			if r > 255 {
				r = 255
			}
			if g > 255 {
				g = 255
			}
			if b > 255 {
				b = 255
			}
			rgb[i3] = uint8(r)
			rgb[i3+1] = uint8(g)
			rgb[i3+2] = uint8(b)
		}
	} else {
		for i := 0; i < nPix; i++ {
			i3 := i * 3
			rgb[i3] = fastToneMap(acc[i3])
			rgb[i3+1] = fastToneMap(acc[i3+1])
			rgb[i3+2] = fastToneMap(acc[i3+2])
		}
	}

	// Pass 2: fast integer 2x bilinear upscale with razor-sharp full-res circular OLED mask.
	dstPix := dst.Pixels
	writeMasked := func(dIdx int, r, g, b uint32) {
		m := uint32(upMask[dIdx])
		off := dIdx * 3
		if m == 0 {
			dstPix[off] = 0
			dstPix[off+1] = 0
			dstPix[off+2] = 0
			return
		}
		if m == 255 {
			dstPix[off] = uint8(r)
			dstPix[off+1] = uint8(g)
			dstPix[off+2] = uint8(b)
			return
		}
		dstPix[off] = uint8((r * m) >> 8)
		dstPix[off+1] = uint8((g * m) >> 8)
		dstPix[off+2] = uint8((b * m) >> 8)
	}

	for sy := 0; sy < sh; sy++ {
		syNext := sy + 1
		if syNext >= sh {
			syNext = sh - 1
		}
		row0 := sy * sw
		row1 := syNext * sw
		dy0 := sy * 2
		dRow0 := dy0 * dw
		dRow1 := (dy0 + 1) * dw
		for sx := 0; sx < sw; sx++ {
			sxNext := sx + 1
			if sxNext >= sw {
				sxNext = sw - 1
			}
			dx0 := sx * 2
			i00 := (row0 + sx) * 3
			i10 := (row0 + sxNext) * 3
			i01 := (row1 + sx) * 3
			i11 := (row1 + sxNext) * 3

			r00, g00, b00 := uint32(rgb[i00]), uint32(rgb[i00+1]), uint32(rgb[i00+2])
			r10, g10, b10 := uint32(rgb[i10]), uint32(rgb[i10+1]), uint32(rgb[i10+2])
			r01, g01, b01 := uint32(rgb[i01]), uint32(rgb[i01+1]), uint32(rgb[i01+2])
			r11, g11, b11 := uint32(rgb[i11]), uint32(rgb[i11+1]), uint32(rgb[i11+2])

			writeMasked(dRow0+dx0, r00, g00, b00)
			writeMasked(dRow0+dx0+1, (r00+r10)>>1, (g00+g10)>>1, (b00+b10)>>1)
			writeMasked(dRow1+dx0, (r00+r01)>>1, (g00+g01)>>1, (b00+b01)>>1)
			writeMasked(dRow1+dx0+1, (r00+r10+r01+r11)>>2, (g00+g10+g01+g11)>>2, (b00+b10+b01+b11)>>2)
		}
	}
}

func (s *fxSurface) blitToCanvas(dst *Canvas, flashCol fxRGB, flashAlpha float64) {
	if s.w*2 == dst.Width && s.h*2 == dst.Height {
		s.blit2xToCanvas(dst, flashCol, flashAlpha)
		return
	}
	w := min(s.w, dst.Width)
	h := min(s.h, dst.Height)
	hasFlash := flashAlpha > 0.004
	fa := float32(flashAlpha)
	fr, fg, fb := flashCol[0]*fa*255.0, flashCol[1]*fa*255.0, flashCol[2]*fa*255.0
	acc := s.acc
	circ := s.circleAlpha

	for y := 0; y < h; y++ {
		sRow := y * s.w
		dRow := y * dst.Width
		for x := 0; x < w; x++ {
			m := circ[sRow+x]
			dOff := (dRow + x) * 3
			if m <= 0 {
				dst.Pixels[dOff] = 0
				dst.Pixels[dOff+1] = 0
				dst.Pixels[dOff+2] = 0
				continue
			}
			i3 := (sRow + x) * 3
			r := float32(fastToneMap(acc[i3]))
			g := float32(fastToneMap(acc[i3+1]))
			b := float32(fastToneMap(acc[i3+2]))
			if hasFlash {
				r += fr
				g += fg
				b += fb
			}
			r *= m
			g *= m
			b *= m
			if r > 255 {
				r = 255
			}
			if g > 255 {
				g = 255
			}
			if b > 255 {
				b = 255
			}
			dst.Pixels[dOff] = uint8(r)
			dst.Pixels[dOff+1] = uint8(g)
			dst.Pixels[dOff+2] = uint8(b)
		}
	}
}

// 5x7 text cell extraction using the watch's own font5x7 table.
func fxTextCells(str string, cell, cx, cy float64) []fxPoint {
	runes := []rune(strings.ToUpper(str))
	n := len(runes)
	if n == 0 {
		return nil
	}
	width := float64(n*6-1) * cell
	height := 7.0 * cell
	x0 := cx - width/2.0
	y0 := cy - height/2.0
	out := make([]fxPoint, 0, n*14)
	for i, ch := range runes {
		glyph, ok := font5x7[ch]
		if !ok {
			glyph = font5x7['?']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if bits&(1<<(4-col)) != 0 {
					out = append(out, fxPoint{
						x: x0 + (float64(i*6+col)+0.5)*cell,
						y: y0 + (float64(row)+0.5)*cell,
					})
				}
			}
		}
	}
	return out
}

func fxFitCell(str string, maxWidth, maxCell float64) float64 {
	n := len([]rune(str))
	if n == 0 {
		return 2
	}
	span := float64(n*6 - 1)
	c := math.Floor(maxWidth / span)
	if c > maxCell {
		c = maxCell
	}
	if c < 2 {
		c = 2
	}
	return c
}

func fxEllipsize(s string, maxChars int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxChars || maxChars <= 0 {
		return string(r)
	}
	if maxChars <= 2 {
		return string(r[:maxChars])
	}
	return string(r[:maxChars-2]) + ".."
}

func fxDisplace(a, b fxPoint, rng *fxRNG, depth int, rough float64, out *[]fxPoint) {
	if depth == 0 {
		*out = append(*out, b)
		return
	}
	dx := b.x - a.x
	dy := b.y - a.y
	l := math.Hypot(dx, dy)
	if l == 0 {
		l = 1
	}
	off := (rng.next() - 0.5) * 2 * l * rough
	mid := fxPoint{
		x: (a.x+b.x)/2 - (dy/l)*off,
		y: fxClamp((a.y+b.y)/2+(dx/l)*off, min(a.y, b.y), max(a.y, b.y)),
	}
	fxDisplace(a, mid, rng, depth-1, rough*0.62, out)
	fxDisplace(mid, b, rng, depth-1, rough*0.62, out)
}

func fxJaggedPath(a, b fxPoint, rng *fxRNG, depth int, rough float64) []fxPoint {
	out := make([]fxPoint, 1, (1<<depth)+1)
	out[0] = a
	fxDisplace(a, b, rng, depth, rough, &out)
	return out
}

func fxCumulative(pts []fxPoint) []float64 {
	cum := make([]float64, len(pts))
	for i := 1; i < len(pts); i++ {
		cum[i] = cum[i-1] + math.Hypot(pts[i].x-pts[i-1].x, pts[i].y-pts[i-1].y)
	}
	return cum
}

func fxPrefix(pts []fxPoint, cum []float64, dist float64) []fxPoint {
	if len(pts) == 0 {
		return nil
	}
	if dist <= 0 {
		return []fxPoint{pts[0]}
	}
	out := make([]fxPoint, 1, len(pts))
	out[0] = pts[0]
	for i := 1; i < len(pts); i++ {
		if cum[i] <= dist {
			out = append(out, pts[i])
		} else {
			seg := cum[i] - cum[i-1]
			if seg == 0 {
				seg = 1
			}
			f := (dist - cum[i-1]) / seg
			out = append(out, fxPoint{
				x: fxLerp(pts[i-1].x, pts[i].x, f),
				y: fxLerp(pts[i-1].y, pts[i].y, f),
			})
			break
		}
	}
	return out
}

func fxJitterArc(a, b fxPoint, rng *fxRNG, segments int, amp float64) []fxPoint {
	pts := make([]fxPoint, 0, segments+1)
	pts = append(pts, a)
	dx, dy := b.x-a.x, b.y-a.y
	l := math.Hypot(dx, dy)
	if l == 0 {
		l = 1
	}
	for i := 1; i < segments; i++ {
		f := float64(i) / float64(segments)
		off := (rng.next() - 0.5) * 2 * amp * math.Sin(math.Pi*f)
		pts = append(pts, fxPoint{
			x: a.x + dx*f - (dy/l)*off,
			y: a.y + dy*f + (dx/l)*off,
		})
	}
	pts = append(pts, b)
	return pts
}

func fxHeartPoints(cx, cy, s float64, n int) []fxPoint {
	pts := make([]fxPoint, n)
	for i := 0; i < n; i++ {
		th := math.Pi + (float64(i)/float64(n))*2*math.Pi
		sinT := math.Sin(th)
		x := 16 * sinT * sinT * sinT
		y := 13*math.Cos(th) - 5*math.Cos(2*th) - 2*math.Cos(3*th) - math.Cos(4*th)
		pts[i] = fxPoint{
			x: cx + (s*x)/17.0,
			y: cy - (s*y)/17.0 + s*0.31,
		}
	}
	return pts
}

func fxBubblePoints(cx, cy, rx, ry float64, n int) []fxPoint {
	// Smooth rounded speech bubble outline with a subtle bottom-left pointer tail.
	pts := make([]fxPoint, 0, n+4)
	for i := 0; i < n; i++ {
		th := (float64(i) / float64(n)) * 2 * math.Pi
		// Superellipse (squircle) for crisp modern OLED bubble look.
		ct, st := math.Cos(th), math.Sin(th)
		sx := math.Copysign(math.Pow(math.Abs(ct), 0.72), ct)
		sy := math.Copysign(math.Pow(math.Abs(st), 0.72), st)
		x := cx + rx*sx
		y := cy + ry*sy
		// Insert tail notch around bottom-left (theta ~ 2.2 rad).
		if math.Abs(th-2.25) < 0.14 {
			pull := 1.0 - math.Abs(th-2.25)/0.14
			x -= rx * 0.24 * pull
			y += ry * 0.36 * pull
		}
		pts = append(pts, fxPoint{x: x, y: y})
	}
	pts = append(pts, pts[0])
	return pts
}

// FxEffect is a pure-function procedural animation instance for SpellboundOS.
type FxEffect struct {
	opts     FxOptions
	scale    int
	renderW  int
	renderH  int
	theme    fxTheme
	seed     uint32
	tier     int
	unit     float64
	duration float64
	text     string
	known    bool

	// Zap geometry
	strikeT  float64
	leader0  float64
	ignite0  float64
	ignite1  float64
	impactX  float64
	impactY  float64
	digitsY  float64
	bolt     fxBolt
	leader   []fxLeaderStep
	strokes  []fxStroke
	sparks   []fxSpark
	cellSize float64
	cells    []fxCell
	motes    []fxMote

	// Like / Comment geometry
	heartCX   float64
	heartCY   float64
	heartSize float64
	burst     []fxBurstParticle
	floatSeed uint32
	bubblePts []fxPoint
	bubbleCum []float64

	labels []fxLabel
}

// NewFxEffect constructs a deterministic SpellboundFx animation for the given options.
func NewFxEffect(opts FxOptions) *FxEffect {
	if opts.Width <= 0 {
		opts.Width = defaultWatchSize
	}
	if opts.Height <= 0 {
		opts.Height = defaultWatchSize
	}
	if opts.Kind == "" {
		opts.Kind = FxZap
	}
	theme := fxThemeOf(opts.Client)
	seed := opts.Seed
	if seed == 0 {
		switch opts.Kind {
		case FxZap:
			seed = fxHash2(uint32(opts.AmountSats), 0x5a9)
		case FxLike:
			seed = 0x11ce
		case FxComment:
			seed = 0xc0ffee
		default:
			seed = 0x7e11
		}
	}
	scale := opts.InternalScale
	if scale <= 0 {
		if opts.Width >= 360 && opts.Height >= 360 && opts.Width%2 == 0 && opts.Height%2 == 0 {
			scale = 2
		} else {
			scale = 1
		}
	}
	if scale > 2 || opts.Width%scale != 0 || opts.Height%scale != 0 {
		scale = 1
	}
	renderW := opts.Width / scale
	renderH := opts.Height / scale
	u := float64(min(renderW, renderH)) / 390.0
	fx := &FxEffect{
		opts:    opts,
		scale:   scale,
		renderW: renderW,
		renderH: renderH,
		theme:   theme,
		seed:    seed,
		unit:    u,
	}
	switch opts.Kind {
	case FxZap:
		fx.initZap()
	case FxLike:
		fx.initLike()
	case FxComment:
		fx.initComment()
	default:
		fx.initMention()
	}
	return fx
}

// Duration returns the animation playback duration before settling into the notification card.
func (fx *FxEffect) Duration() time.Duration {
	return time.Duration(fx.duration * float64(time.Second))
}

func (fx *FxEffect) initZap() {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	rng := newFxRNG(fx.seed)
	fx.known = fx.opts.AmountSats > 0 && !fx.opts.HideZapAmount
	if fx.opts.DisableSatsScaling {
		fx.tier = 1
	} else if fx.known {
		fx.tier = ZapTier(fx.opts.AmountSats)
	} else {
		fx.tier = 1
	}
	if fx.opts.LowBattery && fx.tier > 1 {
		fx.tier = 1
	}

	// Snappy wearable timeline tuned to Section 19 (total ~2.4s).
	fx.leader0 = 0.12
	fx.strikeT = 0.42
	fx.ignite0 = 0.54
	fx.ignite1 = 1.48
	fx.duration = 2.40

	fx.impactY = math.Round(H * 0.58)
	fx.digitsY = math.Round(H * 0.72)
	x0 := W * (0.30 + 0.40*rng.next())
	fx.impactX = W * (0.42 + 0.16*rng.next())

	// Generate jagged main bolt and downward-fanning branches.
	mainPts := fxJaggedPath(fxPoint{x0, -6 * U}, fxPoint{fx.impactX, fx.impactY}, rng, 5, 0.28)
	mainCum := fxCumulative(mainPts)
	total := mainCum[len(mainCum)-1]
	branchCount := 3 + fx.tier*2
	if fx.opts.LowBattery {
		branchCount = max(2, branchCount/2)
	}
	used := make(map[int]bool)
	branches := make([]fxBoltBranch, 0, branchCount*2)
	for k := 0; k < branchCount; k++ {
		idx := 1
		for tries := 0; tries < 8; tries++ {
			idx = int(float64(len(mainPts)) * (0.14 + rng.next()*0.68))
			if idx < 1 {
				idx = 1
			}
			if idx >= len(mainPts)-1 {
				idx = len(mainPts) - 2
			}
			if !used[idx] {
				break
			}
		}
		used[idx] = true
		orig := mainPts[idx]
		sign := 1.0
		if rng.next() < 0.5 {
			sign = -1.0
		}
		phi := sign * (0.35 + rng.next()*0.68)
		reach := (52 + rng.next()*78 + float64(fx.tier)*11) * U
		end := fxPoint{
			x: fxClamp(orig.x+math.Sin(phi)*reach, 24*U, W-24*U),
			y: min(orig.y+math.Cos(phi)*reach, fx.impactY-6*U),
		}
		if end.y <= orig.y+6*U {
			continue
		}
		pts := fxJaggedPath(orig, end, rng, 4, 0.25)
		parentIdx := len(branches)
		branches = append(branches, fxBoltBranch{
			pts: pts, cum: fxCumulative(pts), fork: mainCum[idx] / total, parent: -1, level: 0,
		})
		if fx.tier >= 2 && !fx.opts.LowBattery && rng.next() < 0.55 && len(pts) > 6 {
			at := int(float64(len(pts)) * (0.4 + rng.next()*0.3))
			o2 := pts[at]
			s2 := 1.0
			if rng.next() < 0.5 {
				s2 = -1.0
			}
			e2 := fxPoint{
				x: fxClamp(o2.x+s2*(22+rng.next()*36)*U, 24*U, W-24*U),
				y: min(o2.y+(18+rng.next()*42)*U, fx.impactY-6*U),
			}
			if e2.y > o2.y+4*U {
				p2 := fxJaggedPath(o2, e2, rng, 3, 0.24)
				branches = append(branches, fxBoltBranch{
					pts: p2, cum: fxCumulative(p2), fork: mainCum[idx] / total,
					parent: parentIdx, anchor: branches[parentIdx].cum[at], level: 1,
				})
			}
		}
	}
	fx.bolt = fxBolt{main: mainPts, cum: mainCum, total: total, branches: branches}

	// Build stepped leader schedule.
	steps := 8 + int(rng.next()*3)
	const move = 0.012
	adv := make([]float64, steps)
	pau := make([]float64, steps)
	var sa, sp float64
	for i := 0; i < steps; i++ {
		adv[i] = 0.4 + rng.next()*1.2
		if i == steps-1 {
			pau[i] = 0.7
		} else {
			pau[i] = 0.3 + rng.next()*1.2
		}
		sa += adv[i]
		sp += pau[i]
	}
	budget := (fx.strikeT - fx.leader0) - float64(steps)*move
	if budget < 0.01 {
		budget = 0.01
	}
	fx.leader = make([]fxLeaderStep, 0, steps)
	curT, curP := fx.leader0, 0.0
	for i := 0; i < steps; i++ {
		p1 := curP + adv[i]/sa
		fx.leader = append(fx.leader, fxLeaderStep{t0: curT, t1: curT + move, p0: curP, p1: p1})
		curT += move + (pau[i]/sp)*budget
		curP = p1
	}
	grow := 320 * U
	for i := range fx.bolt.branches {
		b := &fx.bolt.branches[i]
		if b.parent < 0 {
			b.start = fx.leaderTimeAt(b.fork)
		} else {
			b.start = fx.bolt.branches[b.parent].start + b.anchor/grow
		}
	}

	// Return strokes.
	fx.strokes = []fxStroke{{0, 1.0, 0.26}, {0.10, 0.82, 0.20}}
	if fx.tier >= 2 {
		fx.strokes = append(fx.strokes, fxStroke{0.19, 0.68, 0.18})
	}
	if fx.tier >= 4 {
		fx.strokes = append(fx.strokes, fxStroke{0.29, 0.58, 0.22})
	}

	// Sparks thrown from impact.
	sparkCount := 20 + fx.tier*16
	if fx.opts.LowBattery {
		sparkCount = 12
	}
	fx.sparks = make([]fxSpark, 0, sparkCount)
	for i := 0; i < sparkCount; i++ {
		burst := 0.0
		if i%2 == 1 {
			burst = 0.10
		}
		fx.sparks = append(fx.sparks, fxSpark{
			t:    fx.strikeT + burst + rng.next()*0.04,
			a:    -math.Pi/2 + (rng.next()-0.5)*2.4,
			v:    (85 + rng.next()*(200+float64(fx.tier)*45)) * U,
			life: 0.40 + rng.next()*0.75,
			size: 1.0 + rng.next()*1.5,
			heat: rng.next(),
		})
	}

	// Build energy cells for the exact sats amount (or "ZAP" if hidden/unknown).
	if fx.known {
		fx.text = FormatZapAmount(fx.opts.AmountSats)
	} else {
		fx.text = "ZAP"
	}
	fx.cellSize = fxFitCell(fx.text, float64(fx.opts.Width)*0.72, 8.0) * U
	pts := fxTextCells(fx.text, fx.cellSize, W/2.0, fx.digitsY)
	fx.cells = make([]fxCell, len(pts))
	maxDist := 1.0
	for i, p := range pts {
		d := math.Hypot(p.x-fx.impactX, p.y-fx.impactY)
		if d > maxDist {
			maxDist = d
		}
		fx.cells[i] = fxCell{x: p.x, y: p.y, phase: rng.next()}
	}
	for i := range fx.cells {
		d := math.Hypot(fx.cells[i].x-fx.impactX, fx.cells[i].y-fx.impactY) / maxDist
		fx.cells[i].tc = fx.ignite0 + (fx.ignite1-fx.ignite0)*math.Pow(d, 0.8) + (rng.next()-0.5)*0.04
	}
	step := 3
	if fx.opts.LowBattery {
		step = 5
	}
	for i := 0; i < len(fx.cells); i += step {
		c := fx.cells[i]
		mx := (fx.impactX + c.x) / 2
		my := (fx.impactY + c.y) / 2
		sway := (rng.next() - 0.5) * 95 * U
		fx.motes = append(fx.motes, fxMote{cell: c, cx: mx + sway, cy: my - 24*U*rng.next(), fly: 0.18})
	}

	// Status labels under the amount inside the circular watch safe area.
	lc := 2.0 * U
	if fx.known {
		subLabel := "SATS"
		if fx.opts.VerificationStatus != "" && fx.opts.VerificationStatus != VerifyVerifiedProtocol {
			subLabel = "SATS (NOTIFY)"
		}
		fx.labels = append(fx.labels, fxLabel{
			cells: fxTextCells(subLabel, lc, W/2, H*0.82), size: lc, color: fxGold, alpha: 0.88, at: 1.05,
		})
	}
	author := fxEllipsize(fx.opts.Author, 16)
	if author != "" {
		fx.labels = append(fx.labels, fxLabel{
			cells: fxTextCells(author, lc, W/2, H*0.875), size: lc, color: fxRGB{0.86, 0.88, 0.95}, alpha: 0.85, at: 1.22,
		})
	}
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells(fx.theme.name, lc, W/2, H*0.925), size: lc, color: fx.theme.accent, alpha: 0.95, at: 1.35,
	})
}

func (fx *FxEffect) initLike() {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	rng := newFxRNG(fx.seed)
	fx.heartCX = W / 2.0
	fx.heartCY = H * 0.40
	fx.heartSize = float64(min(fx.renderW, fx.renderH)) * 0.24
	fx.duration = 2.10
	fx.floatSeed = fxHash2(fx.seed, 0xf10a7)

	count := 26
	if fx.opts.LowBattery {
		count = 12
	}
	fx.burst = make([]fxBurstParticle, count)
	for i := 0; i < count; i++ {
		fx.burst[i] = fxBurstParticle{
			a:     rng.next() * 2 * math.Pi,
			v:     (55 + rng.next()*175) * U,
			life:  0.65 + rng.next()*0.65,
			size:  1.0 + rng.next()*1.6,
			heart: rng.next() < 0.35,
			tone:  rng.next(),
		}
	}
	lc := 2.0 * U
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells("LIKE", 3*U, W/2, H*0.72), size: 3 * U, color: fx.theme.heartEdge, alpha: 0.95, at: 0.72,
	})
	if author := fxEllipsize(fx.opts.Author, 16); author != "" {
		fx.labels = append(fx.labels, fxLabel{
			cells: fxTextCells(author, lc, W/2, H*0.81), size: lc, color: fxRGB{0.92, 0.92, 0.96}, alpha: 0.88, at: 0.86,
		})
	}
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells(fx.theme.name, lc, W/2, H*0.89), size: lc, color: fx.theme.accent, alpha: 0.95, at: 0.98,
	})
}

func (fx *FxEffect) initComment() {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	fx.heartCX = W / 2.0
	fx.heartCY = H * 0.41
	fx.duration = 1.90
	fx.bubblePts = fxBubblePoints(fx.heartCX, fx.heartCY, W*0.24, H*0.16, 64)
	fx.bubbleCum = fxCumulative(fx.bubblePts)

	lc := 2.0 * U
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells("REPLY", 2.5*U, W/2, H*0.71), size: 2.5 * U, color: fx.theme.accent, alpha: 0.95, at: 0.55,
	})
	if author := fxEllipsize(fx.opts.Author, 16); author != "" {
		fx.labels = append(fx.labels, fxLabel{
			cells: fxTextCells(author, lc, W/2, H*0.79), size: lc, color: fxRGB{0.94, 0.94, 0.97}, alpha: 0.9, at: 0.70,
		})
	}
	if sum := fxEllipsize(fx.opts.Summary, 18); sum != "" {
		fx.labels = append(fx.labels, fxLabel{
			cells: fxTextCells(sum, lc, W/2, H*0.855), size: lc, color: fxRGB{0.66, 0.68, 0.74}, alpha: 0.85, at: 0.82,
		})
	}
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells(fx.theme.name, lc, W/2, H*0.92), size: lc, color: fx.theme.accent, alpha: 0.95, at: 0.95,
	})
}

func (fx *FxEffect) initMention() {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	fx.heartCX = W / 2.0
	fx.heartCY = H / 2.0
	fx.duration = 1.60
	lc := 2.0 * U
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells("MENTION", 3*U, W/2, H*0.42), size: 3 * U, color: fx.theme.accent, alpha: 0.95, at: 0.12,
	})
	if author := fxEllipsize(fx.opts.Author, 16); author != "" {
		fx.labels = append(fx.labels, fxLabel{
			cells: fxTextCells(author, lc, W/2, H*0.56), size: lc, color: fxRGB{0.94, 0.94, 0.98}, alpha: 0.92, at: 0.22,
		})
	}
	fx.labels = append(fx.labels, fxLabel{
		cells: fxTextCells(fx.theme.name, lc, W/2, H*0.72), size: lc, color: fx.theme.accent2, alpha: 0.95, at: 0.30,
	})
}

func (fx *FxEffect) leaderProgress(t float64) float64 {
	if len(fx.leader) == 0 || t < fx.leader[0].t0 {
		return 0
	}
	p := 0.0
	for _, s := range fx.leader {
		if t < s.t0 {
			return p
		}
		if t < s.t1 {
			return fxLerp(s.p0, s.p1, (t-s.t0)/(s.t1-s.t0))
		}
		p = s.p1
	}
	return p
}

func (fx *FxEffect) leaderTimeAt(f float64) float64 {
	for _, s := range fx.leader {
		if f <= s.p1 {
			return s.t0 + ((f-s.p0)/(s.p1-s.p0))*(s.t1-s.t0)
		}
	}
	if len(fx.leader) == 0 {
		return fx.strikeT
	}
	return fx.leader[len(fx.leader)-1].t1
}

func (fx *FxEffect) channelBrightness(t float64) float64 {
	s := t - fx.strikeT
	if s < 0 {
		return 0
	}
	b := 0.0
	for _, st := range fx.strokes {
		u := s - st.off
		if u >= 0 {
			val := st.amp * math.Exp(-u/st.tau)
			if val > b {
				b = val
			}
		}
	}
	n := fxFrameRNG(fx.seed, 21, uint32(max(0, int(t*45)))).next()
	return b*(0.86+0.14*n) + 0.18*math.Exp(-s/1.5)
}

// RenderAt draws frame `t` (seconds since start) into `dst` using reusable `surf`.
func (fx *FxEffect) RenderAt(dst *Canvas, surf *fxSurface, t float64) *fxSurface {
	if dst == nil {
		return surf
	}
	if t < 0 {
		t = 0
	}
	rw, rh := fx.renderW, fx.renderH
	if rw <= 0 || rh <= 0 || (rw != dst.Width && rw*2 != dst.Width) || (rh != dst.Height && rh*2 != dst.Height) {
		rw, rh = dst.Width, dst.Height
	}
	surf = surf.ensureSize(rw, rh)
	surf.clear()

	if fx.opts.ReducedMotion {
		fx.renderReducedMotion(surf, t)
		surf.blitToCanvas(dst, fxRGB{}, 0)
		return surf
	}

	var flashCol fxRGB
	var flashAlpha float64
	switch fx.opts.Kind {
	case FxZap:
		flashCol, flashAlpha = fx.renderZap(surf, t)
	case FxLike:
		flashCol, flashAlpha = fx.renderLike(surf, t)
	case FxComment:
		fx.renderComment(surf, t)
	default:
		fx.renderMention(surf, t)
	}
	if fx.opts.NoFlash {
		flashAlpha = 0
	}
	surf.blitToCanvas(dst, flashCol, flashAlpha)
	return surf
}

func (fx *FxEffect) renderReducedMotion(s *fxSurface, t float64) {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	fade := fxSmoothstep(0.0, 0.25, t)
	s.drawRing(W/2, H/2, 0, 0, min(W, H)*0.45, min(W, H)*0.45, 3*U, fx.theme.accent, 0.75*fade, 4*U)
	switch fx.opts.Kind {
	case FxZap:
		pts := make([]fxPoint, len(fx.cells))
		for i, c := range fx.cells {
			pts[i] = fxPoint{c.x, c.y - H*0.22}
		}
		s.drawCells(pts, 0, 0, fx.cellSize*0.88, fxGold, 0.95*fade, fx.cellSize*0.3)
	case FxLike:
		pts := fxHeartPoints(fx.heartCX, fx.heartCY, fx.heartSize*0.85, 56)
		s.drawPoly(pts, 0, 0, fx.theme.heartEdge, fx.theme.heartCore, 0.95*fade, 4*U)
	case FxComment:
		s.drawLine(fx.bubblePts, 0, 0, 2.4*U, fx.theme.accent, 0.9*fade, 4*U, 0.5)
	case FxMention:
		s.drawRing(W/2, H/2, 0, 0, min(W, H)*0.39, min(W, H)*0.39, 2*U, fx.theme.accent2, 0.65*fade, 3*U)
	}
	for _, lab := range fx.labels {
		s.drawCells(lab.cells, 0, 0, lab.size*0.86, lab.color, lab.alpha*fade, lab.size*0.4)
	}
}

func (fx *FxEffect) renderZap(s *fxSurface, t float64) (fxRGB, float64) {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	rel := t - fx.strikeT
	b := fx.channelBrightness(t)

	// Damped camera shake on return strokes.
	var ox, oy float64
	if rel >= 0 && rel < 0.35 {
		r := fxFrameRNG(fx.seed, 11, uint32(t*60))
		amp := (1.0 + float64(fx.tier)*1.1) * U * math.Exp(-rel/0.18)
		ox = (r.next() - 0.5) * 2 * amp
		oy = (r.next() - 0.5) * 2 * amp
	}

	// Sky glow above bolt origin.
	var skyA float64
	if t < fx.strikeT {
		r := fxFrameRNG(fx.seed, 3, uint32(t*24))
		skyA = 0.03 + 0.08*fxSmoothstep(0, fx.strikeT, t)*(0.4+r.next())
	} else {
		skyA = 0.06 + 0.18*min(1.0, b)
	}
	s.addSky(fx.bolt.main[0].x, -0.05*H, H*0.48, fxMixColor(fx.theme.sky, fxRGB{0.5, 0.6, 1.0}, 0.4), min(1.0, skyA))

	// Restrained flash (capped at 0.35 for OLED eye comfort; disabled completely if NoFlash).
	var flashA float64
	for _, st := range fx.strokes {
		u := rel - st.off
		if u >= 0 {
			flashA += 0.14 * (1 + 0.08*float64(fx.tier)) * st.amp * st.amp * math.Exp(-u/0.045)
		}
	}
	if flashA > 0.35 {
		flashA = 0.35
	}

	// Charge crackle at top origin.
	if t >= 0.02 && t < fx.strikeT {
		r := fxFrameRNG(fx.seed, 4, uint32(t*30))
		charge := fxSmoothstep(0.02, fx.leader0, t)
		o := fx.bolt.main[0]
		s.drawDot(o.x, max(2*U, o.y+4*U), ox, oy, (1+3*charge)*U, fxBoltCore, 0.55+0.4*r.next(), 12*U, 0.9, false)
		for i := 0; i < 3; i++ {
			ang := math.Pi * (0.15 + 0.7*r.next())
			l := (6 + 12*r.next()) * U * (0.4 + charge)
			dir := 1.0
			if r.next() < 0.5 {
				dir = -1.0
			}
			s.drawLine([]fxPoint{{o.x, o.y + 2*U}, {o.x + math.Cos(ang)*l*dir, o.y + 2*U + math.Sin(ang)*l}},
				ox, oy, 1.1*U, fxBoltMid, 0.5*charge+0.1, 5*U, 0.6)
		}
	}

	// Descending stepped leader + branches + upward streamer.
	if t >= fx.leader0 && t < fx.strikeT {
		p := fx.leaderProgress(t)
		ch := fxPrefix(fx.bolt.main, fx.bolt.cum, p*fx.bolt.total)
		s.drawLine(ch, ox, oy, 1.6*U, fxRGB{0.7, 0.85, 1.0}, 0.65, 8*U, 0.7)
		tip := ch[len(ch)-1]
		r := fxFrameRNG(fx.seed, 5, uint32(t*40))
		s.drawDot(tip.x, tip.y, ox, oy, 2.5*U, fxBoltCore, 0.95, 12*U, 0.9, false)
		for i := 0; i < 2; i++ {
			ang := math.Pi * (0.25 + 0.5*r.next())
			l := (5 + 10*r.next()) * U
			dir := 1.0
			if r.next() < 0.5 {
				dir = -1.0
			}
			s.drawLine([]fxPoint{tip, {tip.x + math.Cos(ang)*l*dir, tip.y + math.Sin(ang)*l}},
				ox, oy, 1.0*U, fxBoltMid, 0.7, 4*U, 0.6)
		}
		grow := 320 * U
		for _, br := range fx.bolt.branches {
			if t <= br.start {
				continue
			}
			reveal := min(br.cum[len(br.cum)-1], (t-br.start)*grow)
			s.drawLine(fxPrefix(br.pts, br.cum, reveal), ox, oy, 1.0*U, fxRGB{0.6, 0.78, 1.0}, 0.45, 5*U, 0.6)
		}
		lead := fx.strikeT - t
		if lead < 0.06 {
			sr := fxFrameRNG(fx.seed, 6, uint32(t*60))
			top := fxPoint{fx.impactX + (sr.next()-0.5)*8*U, fx.impactY - (24+14*(1-lead/0.06))*U}
			s.drawLine(fxJitterArc(fxPoint{fx.impactX, fx.impactY}, top, sr, 4, 5*U), ox, oy, 1.4*U, fxBoltCore, 0.85, 7*U, 0.6)
		}
	}

	// Return stroke and glowing ionized channel.
	if t >= fx.strikeT && b > 0.015 {
		wob := 4.8 + float64(fx.tier)*0.8
		s.drawLine(fx.bolt.main, ox, oy, wob*U, fxBoltOuter, 0.55*b, (12+float64(fx.tier)*2.5)*U, 0.7)
		s.drawLine(fx.bolt.main, ox, oy, (2.6+float64(fx.tier)*0.45)*U, fxBoltMid, min(1.0, 0.95*b), 6*U, 0.7)
		s.drawLine(fx.bolt.main, ox, oy, (1.3+float64(fx.tier)*0.25)*U, fxBoltCore, min(1.0, 1.15*b), 2*U, 0.5)
		for _, br := range fx.bolt.branches {
			k := 1.0
			if br.level > 0 {
				k = 0.7
			}
			s.drawLine(br.pts, ox, oy, (2.0+float64(fx.tier)*0.25)*U, fxBoltMid, 0.7*b*k, 5*U, 0.6)
			s.drawLine(br.pts, ox, oy, 1.0*U, fxBoltCore, min(1.0, 0.9*b*k), 1.5*U, 0.4)
		}
		s.drawDot(fx.impactX, fx.impactY, ox, oy, (6.5+float64(fx.tier)*1.8)*U, fxBoltCore, min(1.0, b), 24*U, 1.0, false)
	}

	// Shock rings, ground arcs, and ballistic sparks.
	if rel >= 0 {
		for i := 0; i < 2; i++ {
			tau := rel - float64(i)*0.09
			if tau < 0 || tau > 0.95 {
				continue
			}
			rx := (12 + float64(fx.opts.Width)*0.44*fxEaseOutCubic(tau/0.95)) * U
			fade := math.Pow(1-tau/0.95, 1.5)
			col := fxGoldHot
			if i == 1 {
				col = fx.theme.accent
			}
			s.drawRing(fx.impactX, fx.impactY, ox, oy, rx, rx*0.16, 2.0*U, col, 0.85*fade, 6*U)
		}
		for _, side := range []float64{-1, 1} {
			maxLen := (fx.impactX - 28*U)
			if side > 0 {
				maxLen = (W - fx.impactX) - 28*U
			}
			l := min(maxLen, 380*U*rel)
			decay := math.Exp(-rel / 0.65)
			if rel < 0.02 || l < 4*U || decay < 0.05 {
				continue
			}
			tag := uint32(7)
			if side > 0 {
				tag = 8
			}
			r := fxFrameRNG(fx.seed, tag, uint32(t*30))
			pts := []fxPoint{{fx.impactX, fx.impactY}}
			step := 14 * U
			for d := step; d < l; d += step {
				amp := 10 * U * (1 - 0.4*(d/max(1.0, maxLen)))
				pts = append(pts, fxPoint{fx.impactX + side*d, fx.impactY + (r.next()-0.5)*2*amp})
			}
			s.drawLine(pts, ox, oy, 3.0*U, fxGold, 0.55*decay, 8*U, 0.7)
			s.drawLine(pts, ox, oy, 1.2*U, fxBoltCore, 0.9*decay, 2*U, 0.5)
		}
		for _, sp := range fx.sparks {
			age := t - sp.t
			if age < 0 || age > sp.life {
				continue
			}
			px := func(a float64) float64 { return fx.impactX + math.Cos(sp.a)*sp.v*a }
			py := func(a float64) float64 { return min(fx.impactY+math.Sin(sp.a)*sp.v*a+0.5*580*U*a*a, fx.impactY+3*U) }
			fade := 1 - age/sp.life
			heat := sp.heat*(1-fade) + (1-fade)*0.3
			col := fxMixColor(fxMixColor(fxGoldHot, fxGold, fxClamp(heat*2, 0, 1)), fxEmber, fxClamp(heat*2-1, 0, 1))
			prevA := max(0.0, age-0.032)
			s.drawLine([]fxPoint{{px(prevA), py(prevA)}, {px(age), py(age)}}, ox, oy, sp.size*U, col, 0.9*fade, 3*U, 0.6)
		}
	}

	// Progressive electricity-written sats amount (cell-by-cell ignition wavefront).
	lit := make([]fxCell, 0, len(fx.cells))
	for _, c := range fx.cells {
		age := t - c.tc
		if age < 0 {
			continue
		}
		lit = append(lit, c)
		flash := math.Exp(-age / 0.13)
		breathe := 0.90 + 0.10*math.Sin(2*math.Pi*(t*1.3+c.phase))
		col := fxMixColor(fxGold, fxGoldHot, flash)
		s.drawDot(c.x, c.y, ox, oy, fx.cellSize*0.44*(1+0.45*flash), col, min(1.0, breathe), fx.cellSize*0.95, 0.5+0.6*flash, false)
	}

	// Energy motes flying from impact into digits.
	for _, m := range fx.motes {
		land := m.cell.tc
		launch := max(fx.strikeT+0.02, land-m.fly)
		if t < launch || t > land+0.02 {
			continue
		}
		bez := func(u float64) fxPoint {
			k := fxClamp(u, 0, 1)
			e := k * k * (3 - 2*k)
			return fxPoint{
				x: (1-e)*(1-e)*fx.impactX + 2*(1-e)*e*m.cx + e*e*m.cell.x,
				y: (1-e)*(1-e)*fx.impactY + 2*(1-e)*e*m.cy + e*e*m.cell.y,
			}
		}
		u := (t - launch) / max(0.04, land-launch)
		head := bez(u)
		tail := bez(u - 0.22)
		s.drawLine([]fxPoint{tail, head}, ox, oy, 1.5*U, fxGoldHot, 0.72, 4.5*U, 0.6)
		s.drawDot(head.x, head.y, ox, oy, 2.0*U, fxBoltCore, 0.95, 7*U, 0.85, false)
	}

	// Feeder arcs to currently igniting wavefront cells.
	if t > fx.ignite0-0.04 && t < fx.ignite1+0.12 {
		r := fxFrameRNG(fx.seed, 31, uint32(t*30))
		var front []fxCell
		for _, c := range fx.cells {
			if math.Abs(t-c.tc) < 0.05 {
				front = append(front, c)
			}
		}
		want := min(len(front), 2+fx.tier)
		for i := 0; i < want; i++ {
			c := front[int(r.next()*float64(len(front)))]
			s.drawLine(fxJitterArc(fxPoint{fx.impactX, fx.impactY}, fxPoint{c.x, c.y}, r, 5, 12*U),
				ox, oy, 1.1*U, fxGoldHot, 0.55, 4.5*U, 0.6)
		}
	}

	// Idle micro-arc crackle between lit digit cells.
	if t > fx.ignite1-0.15 && len(lit) > 8 {
		r := fxFrameRNG(fx.seed, 41, uint32(t*14))
		sparksNow := 1 + fx.tier/2
		for i := 0; i < sparksNow; i++ {
			a := lit[int(r.next()*float64(len(lit)))]
			bcell := lit[int(r.next()*float64(len(lit)))]
			if math.Hypot(a.x-bcell.x, a.y-bcell.y) < fx.cellSize*7 && a != bcell {
				s.drawLine(fxJitterArc(fxPoint{a.x, a.y}, fxPoint{bcell.x, bcell.y}, r, 3, fx.cellSize*0.85),
					ox, oy, 0.9*U, fxGoldHot, 0.55, 3*U, 0.6)
			}
		}
	}

	for _, lab := range fx.labels {
		a := fxSmoothstep(lab.at, lab.at+0.30, t)
		if a > 0.01 {
			s.drawCells(lab.cells, ox, oy, lab.size*0.86, lab.color, lab.alpha*a, lab.size*0.5)
		}
	}
	return fxRGB{0.85, 0.90, 1.0}, flashA
}

func (fx *FxEffect) renderLike(s *fxSurface, t float64) (fxRGB, float64) {
	U := fx.unit
	const tTrace, tBloom, tBurst, tBeat = 0.36, 0.28, 0.48, 0.88
	beat := 0.0
	if t >= tBeat {
		u := math.Mod(t-tBeat, 1.0)
		beat = math.Exp(-math.Pow(u/0.07, 2)) + 0.6*math.Exp(-math.Pow((u-0.22)/0.08, 2))
	}
	bloom := fxClamp((t-tBloom)/0.42, 0, 1)
	scale := 0.55
	if t >= tBloom {
		scale = 0.55 + 0.45*fxEaseOutBack(bloom) + 0.075*beat
	}
	sz := fx.heartSize * scale

	s.addSky(fx.heartCX, fx.heartCY, fx.heartSize*2.2, fxMixColor(fx.theme.heartEdge, fx.theme.accent, 0.4),
		0.05+0.10*fxSmoothstep(tBloom, tBurst, t)+0.06*beat)

	var flashA float64
	if t >= tBurst && t < tBurst+0.25 {
		flashA = 0.14 * math.Exp(-(t-tBurst)/0.09)
	}

	// Energy comet tracing the heart outline.
	if t < tTrace+0.30 {
		outline := fxHeartPoints(fx.heartCX, fx.heartCY, fx.heartSize*0.80, 72)
		prog := fxClamp(t/tTrace, 0, 1)
		eased := prog * prog * (3 - 2*prog)
		head := max(1, int(eased*float64(len(outline))))
		tailLen := int(float64(len(outline)) * 0.28)
		fadeOut := 1.0 - fxSmoothstep(tTrace, tTrace+0.30, t)
		for k := 0; k < 5; k++ {
			from := max(0, head-(tailLen*(k+1))/5)
			to := max(1, head-(tailLen*k)/5)
			if to-from < 1 || to >= len(outline) {
				continue
			}
			col := fx.theme.accent2
			if k == 0 {
				col = fxBoltCore
			}
			s.drawLine(outline[from:to+1], 0, 0, (3.0-float64(k)*0.42)*U, col, (0.95-float64(k)*0.17)*fadeOut, 8*U, 0.7)
		}
		if prog < 1 {
			h := outline[min(head, len(outline)-1)]
			s.drawDot(h.x, h.y, 0, 0, 3.2*U, fxBoltCore, 1.0, 14*U, 0.95, false)
		}
	}

	// Blooming heart + neon rim.
	if t >= tBloom {
		pts := fxHeartPoints(fx.heartCX, fx.heartCY, sz, 56)
		s.drawPoly(pts, 0, 0, fx.theme.heartEdge, fx.theme.heartCore, fxSmoothstep(tBloom, tBloom+0.18, t), (6+5*beat)*U)
		rim := append(append([]fxPoint(nil), pts...), pts[0])
		s.drawLine(rim, 0, 0, 1.5*U, fx.theme.cream, 0.75*fxSmoothstep(tBloom+0.08, tBloom+0.30, t), 4.5*U, 0.5)
	}

	// Expanding burst rings and sparks.
	bs := t - tBurst
	if bs >= 0 {
		for i := 0; i < 2; i++ {
			tau := bs - float64(i)*0.10
			if tau < 0 || tau > 0.75 {
				continue
			}
			r := fx.heartSize * (0.85 + 1.5*fxEaseOutCubic(tau/0.75))
			col := fx.theme.accent
			if i == 1 {
				col = fx.theme.accent2
			}
			s.drawRing(fx.heartCX, fx.heartCY+fx.heartSize*0.1, 0, 0, r, r, (2.2-float64(i)*0.5)*U, col,
				0.82*math.Pow(1-tau/0.75, 1.4), 7*U)
		}
		for _, p := range fx.burst {
			if bs > p.life {
				continue
			}
			drag := (1 - math.Exp(-2.2*bs)) / 2.2
			r0 := fx.heartSize * 0.58
			x := fx.heartCX + math.Cos(p.a)*(r0+p.v*drag)
			y := fx.heartCY + fx.heartSize*0.1 + math.Sin(p.a)*(r0+p.v*drag) - 28*U*bs*bs
			fade := 1 - bs/p.life
			col := fxMixColor(fxMixColor(fx.theme.cream, fx.theme.accent, p.tone), fx.theme.accent2, p.tone*0.5)
			if p.heart {
				s.drawPoly(fxHeartPoints(x, y, (3.5+p.size*2.2)*U, 14), 0, 0, col, col, 0.88*fade, 3.5*U)
			} else {
				s.drawDot(x, y, 0, 0, p.size*U*1.2, col, fade, 5*U, 0.8, false)
			}
		}
	}

	// Little hearts drifting up while the main heart beats.
	if t > tBeat {
		const spacing, life = 0.34, 1.5
		k0 := max(0, int(math.Floor((t-life-tBeat)/spacing)))
		k1 := int(math.Floor((t - tBeat) / spacing))
		for k := k0; k <= k1; k++ {
			age := t - (tBeat + float64(k)*spacing)
			if age < 0 || age > life {
				continue
			}
			r := newFxRNG(fxHash2(fx.floatSeed, uint32(k)))
			ph := r.next() * 6.28
			x := fx.heartCX + (r.next()-0.5)*fx.heartSize*1.2 + math.Sin(age*4+ph)*8*U
			y := fx.heartCY - fx.heartSize*0.25 - age*58*U
			fade := fxSmoothstep(0, 0.22, age) * (1 - fxSmoothstep(life*0.6, life, age))
			col := fxMixColor(fx.theme.heartCore, fx.theme.accent, r.next())
			s.drawPoly(fxHeartPoints(x, y, (3.8+r.next()*3.2)*U, 14), 0, 0, col, col, 0.85*fade, 4*U)
		}
	}

	for _, lab := range fx.labels {
		a := fxSmoothstep(lab.at, lab.at+0.30, t)
		if a > 0.01 {
			s.drawCells(lab.cells, 0, 0, lab.size*0.86, lab.color, lab.alpha*a, lab.size*0.5)
		}
	}
	return fx.theme.heartCore, flashA
}

func (fx *FxEffect) renderComment(s *fxSurface, t float64) {
	U := fx.unit
	total := fx.bubbleCum[len(fx.bubbleCum)-1]
	prog := fxEaseOutCubic(fxClamp(t/0.60, 0, 1))
	traced := fxPrefix(fx.bubblePts, fx.bubbleCum, prog*total)

	s.addSky(fx.heartCX, fx.heartCY, float64(fx.renderW)*0.38, fx.theme.accent, 0.08*fxSmoothstep(0, 0.4, t))
	s.drawLine(traced, 0, 0, 2.8*U, fx.theme.accent, 0.92, 8*U, 0.7)
	s.drawLine(traced, 0, 0, 1.2*U, fxBoltCore, 0.75, 2*U, 0.5)

	if prog < 1 && len(traced) > 0 {
		tip := traced[len(traced)-1]
		s.drawDot(tip.x, tip.y, 0, 0, 3.2*U, fxBoltCore, 1.0, 12*U, 0.95, false)
	}

	// Three animated reply dots inside the speech bubble.
	if t > 0.35 {
		for i := -1; i <= 1; i++ {
			phase := t*5.0 - float64(i+1)*0.7
			pulse := 0.55 + 0.45*math.Sin(phase)
			dx := float64(i) * 24 * U
			dy := -3 * U * math.Sin(phase)
			s.drawDot(fx.heartCX+dx, fx.heartCY+dy, 0, 0, (4.0+1.2*pulse)*U, fx.theme.accent2, 0.9*fxSmoothstep(0.35, 0.55, t), 6*U, 0.7, false)
		}
	}

	for _, lab := range fx.labels {
		a := fxSmoothstep(lab.at, lab.at+0.28, t)
		if a > 0.01 {
			s.drawCells(lab.cells, 0, 0, lab.size*0.86, lab.color, lab.alpha*a, lab.size*0.5)
		}
	}
}

func (fx *FxEffect) renderMention(s *fxSurface, t float64) {
	W, H, U := float64(fx.renderW), float64(fx.renderH), fx.unit
	baseR := float64(min(fx.renderW, fx.renderH)) * 0.44
	s.addSky(W/2, H/2, baseR, fx.theme.accent, 0.09*fxSmoothstep(0, 0.3, t))
	for i := 0; i < 3; i++ {
		tau := math.Mod(t+float64(i)*0.45, 1.35) / 1.35
		r := baseR * (0.55 + 0.44*fxEaseOutCubic(tau))
		fade := math.Pow(1-tau, 1.3)
		s.drawRing(W/2, H/2, 0, 0, r, r, 2.4*U, fx.theme.accent, 0.85*fade, 7*U)
	}
	s.drawRing(W/2, H/2, 0, 0, baseR, baseR, 2.0*U, fx.theme.accent2, 0.75*fxSmoothstep(0, 0.2, t), 5*U)
	for _, lab := range fx.labels {
		a := fxSmoothstep(lab.at, lab.at+0.25, t)
		if a > 0.01 {
			s.drawCells(lab.cells, 0, 0, lab.size*0.86, lab.color, lab.alpha*a, lab.size*0.5)
		}
	}
}

func runFxCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil {
		return errors.New("runtime unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		cfg := defaultOSConfig()
		if rt.store != nil {
			cfg = rt.store.Config()
		}
		fmt.Fprintf(out, "SpellboundFx: enabled=%v reduced_motion=%v no_flash=%v sats_scaling=%v hide_amount=%v\n",
			!cfg.FxDisabled, cfg.FxReducedMotion, cfg.FxNoFlash, !cfg.FxDisableSatsScaling, cfg.FxHideZapAmount)
		return nil
	}
	switch args[0] {
	case "play":
		if len(args) < 2 || len(args) > 5 {
			return errors.New("usage: fx play <zap|like|comment|mention> [client] [sats] [output.ppm]")
		}
		kind := FxKind(strings.ToLower(args[1]))
		switch kind {
		case FxZap, FxLike, FxComment, FxMention:
		default:
			return fmt.Errorf("unknown fx kind %q (use zap|like|comment|mention)", args[1])
		}
		client := "Outkast"
		if len(args) >= 3 && args[2] != "" {
			client = args[2]
		}
		var sats uint64
		if len(args) >= 4 && args[3] != "" {
			n, err := strconv.ParseUint(args[3], 10, 64)
			if err != nil {
				return errors.New("sats must be an unsigned integer")
			}
			sats = n
		}
		if len(args) == 5 {
			w, h := defaultWatchSize, defaultWatchSize
			if rt.display != nil {
				info := rt.display.Info()
				if info.Width > 0 && info.Height > 0 {
					w, h = info.Width, info.Height
				}
			}
			cfg := defaultOSConfig()
			if rt.store != nil {
				cfg = rt.store.Config()
			}
			fx := NewFxEffect(FxOptions{
				Kind:               kind,
				Client:             client,
				Author:             "satoshi",
				Summary:            "spellbound native fx",
				AmountSats:         sats,
				VerificationStatus: VerifyVerifiedProtocol,
				Width:              w,
				Height:             h,
				ReducedMotion:      cfg.FxReducedMotion,
				NoFlash:            cfg.FxNoFlash,
				DisableSatsScaling: cfg.FxDisableSatsScaling,
				HideZapAmount:      cfg.FxHideZapAmount,
			})
			c := newCanvas(w, h)
			sampleT := 0.85
			if kind == FxZap {
				sampleT = 1.25
			}
			fx.RenderAt(c, nil, sampleT)
			if err := os.WriteFile(args[4], c.EncodePPM(), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(out, "Rendered native SpellboundFx %s (%s, %d sats) to %s\n", kind, client, sats, args[4])
			return nil
		}
		if rt.ui != nil {
			rt.ui.ShowNotificationOverlay(CachedAlert{
				Timestamp:          time.Now(),
				Category:           string(kind),
				Source:             "fx-cli",
				SourceClient:       client,
				Author:             "satoshi",
				Summary:            "native spellboundfx",
				Sats:               sats,
				AmountMsat:         sats * 1000,
				VerificationStatus: VerifyVerifiedProtocol,
			})
		}
		fmt.Fprintf(out, "Playing native SpellboundFx %s (client=%s sats=%d)\n", kind, client, sats)
		return nil
	default:
		return errors.New("usage: fx status | fx play <zap|like|comment|mention> [client] [sats] [output.ppm]")
	}
}
