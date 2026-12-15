package main

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"image"
	"image/png"
	"math"
	"sync"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Emoji in text. Inter has none, so they come from a pack of small pictures
// made from Noto Color Emoji (tools/build_emoji.py). An emoji is often several
// code points (a skin tone, a family, a flag): before measuring or drawing,
// foldEmoji turns each one into a single private rune, so the wrapping and
// shortening code can keep working rune by rune and never cuts one in half.

//go:embed fonts/emoji.pack
var emojiPackRaw []byte

// emojiBase is where the private runes start (plane 16, private use): rune
// emojiBase+i is the i-th sequence of the pack.
const emojiBase = 0x100000

const (
	zeroWidthJoiner = 0x200D
	variationText   = 0xFE0E
	variationEmoji  = 0xFE0F
	toneFirst       = 0x1F3FB
	toneLast        = 0x1F3FF
)

type emojiEntry struct {
	off uint32
	n   uint16
}

// emojiNode is one step of the sequence tree: which rune may come next, and
// the sequence that ends here (-1: none).
type emojiNode struct {
	next map[rune]*emojiNode
	id   int
}

type emojiPack struct {
	size    int // side of a picture in the pack
	entries []emojiEntry
	data    []byte
	root    *emojiNode
	// textual are single code points Inter can draw (©, ™, ↔): they stay
	// text unless the sender asked for the emoji with U+FE0F.
	textual map[rune]bool
}

var (
	emojiOnce sync.Once
	emojiSet  *emojiPack
)

// emojis parses the pack once; nil when it is damaged (text then shows the
// missing-glyph mark, as before).
func emojis() *emojiPack {
	emojiOnce.Do(func() { emojiSet = parseEmojiPack(emojiPackRaw) })
	return emojiSet
}

func parseEmojiPack(raw []byte) *emojiPack {
	if len(raw) < 10 || string(raw[:4]) != "SBEM" || binary.LittleEndian.Uint16(raw[4:]) != 1 {
		return nil
	}
	count := int(binary.LittleEndian.Uint16(raw[6:]))
	p := &emojiPack{size: int(binary.LittleEndian.Uint16(raw[8:])), root: &emojiNode{id: -1}, textual: map[rune]bool{}}
	if p.size < 8 || p.size > 256 {
		return nil
	}
	inter := textEngineInstance().fonts[WeightRegular]
	var buf sfnt.Buffer
	o := 10
	for i := 0; i < count; i++ {
		if o >= len(raw) {
			return nil
		}
		n := int(raw[o])
		o++
		if n == 0 || o+4*n+6 > len(raw) {
			return nil
		}
		node := p.root
		for j := 0; j < n; j++ {
			r := rune(binary.LittleEndian.Uint32(raw[o+4*j:]))
			if node.next == nil {
				node.next = map[rune]*emojiNode{}
			}
			nx := node.next[r]
			if nx == nil {
				nx = &emojiNode{id: -1}
				node.next[r] = nx
			}
			node = nx
			if n == 1 && inter != nil {
				if g, err := inter.GlyphIndex(&buf, r); err == nil && g != 0 {
					p.textual[r] = true
				}
			}
		}
		node.id = i
		o += 4 * n
		p.entries = append(p.entries, emojiEntry{binary.LittleEndian.Uint32(raw[o:]), binary.LittleEndian.Uint16(raw[o+4:])})
		o += 6
	}
	p.data = raw[o:]
	for _, e := range p.entries {
		if int64(e.off)+int64(e.n) > int64(len(p.data)) {
			return nil
		}
	}
	return p
}

func isVariation(r rune) bool { return r == variationText || r == variationEmoji }

// match finds the longest emoji at the start of rs: its index in the pack and
// how many runes it takes. The variation selectors are skipped on the way.
func (p *emojiPack) match(rs []rune) (id, n int) {
	id = -1
	node := p.root
	for i := 0; i < len(rs); i++ {
		if i > 0 && isVariation(rs[i]) {
			if id >= 0 && n == i {
				n = i + 1 // the selector belongs to the emoji just matched
			}
			continue
		}
		node = node.next[rs[i]]
		if node == nil {
			break
		}
		if node.id >= 0 {
			id, n = node.id, i+1
		}
	}
	if id < 0 {
		return -1, 0
	}
	if p.textual[rs[0]] && (n == 1 || (n == 2 && isVariation(rs[1]))) {
		if n == 1 || rs[1] == variationText {
			return -1, 0
		}
	}
	return id, n
}

// mayHoldEmoji is the cheap test most strings fail: every emoji, and every
// selector that asks for one, is at U+2000 or above (first byte 0xE2 and up).
func mayHoldEmoji(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0xE2 {
			return true
		}
	}
	return false
}

// foldEmoji replaces each emoji of s with its private rune. Text without any
// comes back as it is; folding twice changes nothing.
func foldEmoji(s string) string {
	if !mayHoldEmoji(s) {
		return s
	}
	p := emojis()
	if p == nil {
		return s
	}
	rs := []rune(s)
	out := make([]rune, 0, len(rs))
	changed := false
	for i := 0; i < len(rs); {
		if id, n := p.match(rs[i:]); id >= 0 {
			out = append(out, emojiBase+rune(id))
			i += n
			changed = true
			// A tone or a joined part the pack does not know: the emoji
			// alone stands for the whole, instead of stray pieces.
			for i < len(rs) && (isVariation(rs[i]) || (rs[i] >= toneFirst && rs[i] <= toneLast)) {
				i++
			}
			continue
		}
		out = append(out, rs[i])
		i++
	}
	if !changed {
		return s
	}
	return string(out)
}

// emojiIndex is the pack index of a private rune, or -1.
func emojiIndex(r rune) int {
	if r < emojiBase {
		return -1
	}
	p := emojis()
	if i := int(r - emojiBase); p != nil && i < len(p.entries) {
		return i
	}
	return -1
}

// emojiBox is the side in pixels of an emoji in text of px pixels, and the
// space it takes on the line.
func emojiBox(px int) (side int, adv fixed.Int26_6) {
	side = max(1, int(math.Round(float64(px)*1.12)))
	return side, fixed.I(side + max(1, px/14))
}

// emojiBitmap is a picture ready to draw: premultiplied RGBA.
type emojiBitmap struct {
	side int
	pix  []uint8
}

type emojiKey struct {
	id, side int
}

// emojiCacheLimit bounds the scaled pictures kept (about 4 kB each).
const emojiCacheLimit = 160

var emojiCache struct {
	sync.Mutex
	m map[emojiKey]*emojiBitmap
}

// bitmap decodes picture id and scales it to side pixels.
func (p *emojiPack) bitmap(id, side int) *emojiBitmap {
	k := emojiKey{id, side}
	emojiCache.Lock()
	defer emojiCache.Unlock()
	if b, ok := emojiCache.m[k]; ok {
		return b
	}
	if emojiCache.m == nil || len(emojiCache.m) >= emojiCacheLimit {
		emojiCache.m = map[emojiKey]*emojiBitmap{}
	}
	b := &emojiBitmap{}
	e := p.entries[id]
	if img, err := png.Decode(bytes.NewReader(p.data[e.off : e.off+uint32(e.n)])); err == nil {
		b = scaleEmoji(img, side)
	}
	emojiCache.m[k] = b
	return b
}

// scaleEmoji resamples img to side×side: the average of the area under each
// pixel when shrinking, linear when growing.
func scaleEmoji(img image.Image, side int) *emojiBitmap {
	bd := img.Bounds()
	w, h := bd.Dx(), bd.Dy()
	out := &emojiBitmap{side: side, pix: make([]uint8, side*side*4)}
	if w == 0 || h == 0 {
		return out
	}
	src := make([]float32, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, a := img.At(bd.Min.X+x, bd.Min.Y+y).RGBA() // premultiplied
			o := (y*w + x) * 4
			src[o], src[o+1], src[o+2], src[o+3] = float32(r)/257, float32(g)/257, float32(b)/257, float32(a)/257
		}
	}
	type tap struct {
		i int
		w float32
	}
	taps := func(n int) [][]tap {
		scale := float64(n) / float64(side)
		radius := math.Max(1, scale) // triangle filter
		all := make([][]tap, side)
		for i := range all {
			c := (float64(i)+0.5)*scale - 0.5
			var sum float64
			lo, hi := int(math.Ceil(c-radius)), int(math.Floor(c+radius))
			for j := lo; j <= hi; j++ {
				wt := 1 - math.Abs(float64(j)-c)/radius
				if wt <= 0 {
					continue
				}
				sum += wt
				all[i] = append(all[i], tap{min(max(j, 0), n-1), float32(wt)})
			}
			for t := range all[i] {
				all[i][t].w /= float32(sum)
			}
		}
		return all
	}
	tx, ty := taps(w), taps(h)
	mid := make([]float32, side*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < side; x++ {
			o := (y*side + x) * 4
			for _, t := range tx[x] {
				s := (y*w + t.i) * 4
				for c := 0; c < 4; c++ {
					mid[o+c] += src[s+c] * t.w
				}
			}
		}
	}
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			var v [4]float32
			for _, t := range ty[y] {
				s := (t.i*side + x) * 4
				for c := range v {
					v[c] += mid[s+c] * t.w
				}
			}
			o := (y*side + x) * 4
			for c := range v {
				out.pix[o+c] = uint8(min(max(v[c]+0.5, 0), 255))
			}
		}
	}
	return out
}

// drawEmoji paints emoji id with its left edge at x on the line at baseline,
// in text of px pixels.
func (p *Painter) drawEmoji(id, x, baseline, px int, alpha uint8) {
	set := emojis()
	if set == nil || alpha == 0 {
		return
	}
	side, _ := emojiBox(px)
	bm := set.bitmap(id, side)
	if bm.side == 0 {
		return
	}
	// Centred on the capitals (0.73 em in Inter), like an emoji in a chat.
	top := baseline - int(math.Round(float64(px)*0.365+float64(side)/2))
	for j := 0; j < side; j++ {
		yy := top + j
		x0, x1, ok := p.span(yy, x, x+side)
		if !ok {
			continue
		}
		dst := p.c.Pixels
		o := (yy*p.c.Width + x0) * 3
		s := (j*side + x0 - x) * 4
		for xx := x0; xx < x1; xx++ {
			r, g, b, a := uint32(bm.pix[s]), uint32(bm.pix[s+1]), uint32(bm.pix[s+2]), uint32(bm.pix[s+3])
			if alpha != 255 {
				al := uint32(alpha)
				r, g, b, a = (r*al+127)/255, (g*al+127)/255, (b*al+127)/255, (a*al+127)/255
			}
			if a != 0 {
				ic := 255 - a
				dst[o] = uint8(min((uint32(dst[o])*ic+127)/255+r, 255))
				dst[o+1] = uint8(min((uint32(dst[o+1])*ic+127)/255+g, 255))
				dst[o+2] = uint8(min((uint32(dst[o+2])*ic+127)/255+b, 255))
			}
			o += 3
			s += 4
		}
	}
}
