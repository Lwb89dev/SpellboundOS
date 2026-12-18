//go:build linux

package main

import (
	_ "embed"
	"image"
	"math"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// System typography: Inter 4.0 (SIL OFL 1.1, see fonts/OFL-Inter.txt), four
// weights subset to Latin, Greek and Cyrillic, rasterised on demand by x/image
// into cached coverage masks. Chinese and Japanese come from Noto Sans CJK in one
// weight (ui_cjk.go). The 5×7 bitmap font in display.go stays as the emergency renderer and
// is used here only if the fonts fail to load.

//go:embed fonts/Inter-Regular.subset.ttf
var fontRegularTTF []byte

//go:embed fonts/Inter-Medium.subset.ttf
var fontMediumTTF []byte

//go:embed fonts/Inter-SemiBold.subset.ttf
var fontSemiBoldTTF []byte

//go:embed fonts/Inter-Bold.subset.ttf
var fontBoldTTF []byte

// FontWeight selects one of the four embedded weights.
type FontWeight uint8

const (
	WeightRegular FontWeight = iota
	WeightMedium
	WeightSemiBold
	WeightBold
	weightCount
)

// TextStyle is a type token: weight and design size in dp. Tabular fixes the
// width of every digit so numbers do not jitter as they change.
type TextStyle struct {
	Weight  FontWeight
	Size    float64
	Tabular bool
}

// The type scale. Sizes are dp at 456 px and grow with the text-size setting.
var (
	tsClock    = TextStyle{WeightBold, 100, true}
	tsClockSm  = TextStyle{WeightSemiBold, 72, true}
	tsDisplay  = TextStyle{WeightBold, 52, true}
	tsTitle    = TextStyle{WeightSemiBold, 34, false}
	tsLabel    = TextStyle{WeightMedium, 28, false}
	tsLabelNum = TextStyle{WeightSemiBold, 28, true}
	tsBody     = TextStyle{WeightRegular, 24, false}
	tsBodyNum  = TextStyle{WeightMedium, 24, true}
	tsCaption  = TextStyle{WeightRegular, 20, false}
	tsSmall    = TextStyle{WeightMedium, 18, false}
)

const (
	glyphSubpixels  = 4    // horizontal sub-pixel positions kept per glyph
	glyphCacheLimit = 8000 // entries across all faces; the cache restarts when full
	capHeightEm     = 0.727
	missingGlyph    = '�'
	ellipsisRune    = '…'
)

type glyphKey struct {
	r rune
	q uint8
}

type glyph struct {
	ox, oy, w, h int
	a            []uint8
}

type textFace struct {
	face     font.Face
	px       int
	ascent   int
	descent  int
	digitAdv fixed.Int26_6
	glyphs   map[glyphKey]*glyph
	adv      map[rune]fixed.Int26_6
	has      map[rune]bool
	cjk      map[rune]*cjkFace // runes Inter lacks and a CJK font has
	engine   *textEngine
	cjkFaces [2]*cjkFace

	// Measuring is the hot path of every layout (wrapping asks for the width of
	// each candidate line), and each face lookup is a font table walk: the
	// Latin range lives in arrays, kerning pairs in a map.
	advLat   [256]fixed.Int26_6
	advKnown [256]bool
	hasLat   [256]uint8 // 0 not asked yet, 1 the font has it, 2 it does not
	kern     map[[2]rune]fixed.Int26_6
}

type faceKey struct {
	w  FontWeight
	px int
}

type textEngine struct {
	mu     sync.Mutex
	fonts  [weightCount]*opentype.Font
	faces  map[faceKey]*textFace
	cached int
	ok     bool
	jp     bool // Japanese shapes before Chinese ones
}

var (
	uiTextOnce sync.Once
	uiText     *textEngine
)

// textEngineInstance parses the embedded fonts once. If any weight fails to
// parse the engine is marked unusable and callers fall back to the bitmap font.
func textEngineInstance() *textEngine {
	uiTextOnce.Do(func() {
		e := &textEngine{faces: map[faceKey]*textFace{}, ok: true}
		for i, raw := range [][]byte{fontRegularTTF, fontMediumTTF, fontSemiBoldTTF, fontBoldTTF} {
			f, err := opentype.Parse(raw)
			if err != nil {
				e.ok = false
				break
			}
			e.fonts[i] = f
		}
		uiText = e
	})
	return uiText
}

// faceFor returns the face for (weight, px), creating it on first use.
// Callers hold e.mu.
func (e *textEngine) faceFor(w FontWeight, px int) *textFace {
	k := faceKey{w, px}
	if f, ok := e.faces[k]; ok {
		return f
	}
	face, err := opentype.NewFace(e.fonts[w], &opentype.FaceOptions{Size: float64(px), DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	m := face.Metrics()
	tf := &textFace{
		face:    face,
		px:      px,
		ascent:  m.Ascent.Ceil(),
		descent: m.Descent.Ceil(),
		glyphs:  map[glyphKey]*glyph{},
		adv:     map[rune]fixed.Int26_6{},
		has:     map[rune]bool{},
		cjk:     map[rune]*cjkFace{},
		engine:  e,
		kern:    map[[2]rune]fixed.Int26_6{},
	}
	for d := '0'; d <= '9'; d++ {
		if a, ok := face.GlyphAdvance(d); ok && a > tf.digitAdv {
			tf.digitAdv = a
		}
	}
	e.faces[k] = tf
	return tf
}

// resolve maps a rune to one the font can draw: control characters become
// spaces, anything the subset lacks becomes U+FFFD rather than disappearing.
func (tf *textFace) resolve(r rune) rune {
	if r == '\t' || r == ' ' {
		return ' '
	}
	if r == zeroWidthJoiner || (r >= toneFirst && r <= toneLast) || isVariation(r) {
		return -1 // what is left of an emoji the pack does not know
	}
	if emojiIndex(r) >= 0 {
		return r
	}
	if r < ' ' || r == 0x7F || unicode.Is(unicode.Mn, r) || r == '​' || r == '️' {
		return -1
	}
	if r < 256 {
		switch tf.hasLat[r] {
		case 1:
			return r
		case 2:
			return missingGlyph
		}
	}
	if ok, seen := tf.has[r]; seen {
		if ok {
			return r
		}
		return missingGlyph
	}
	_, ok := tf.face.GlyphAdvance(r)
	if !ok {
		ok = tf.findCJK(r)
	}
	tf.has[r] = ok
	if r < 256 {
		tf.hasLat[r] = 2
		if ok {
			tf.hasLat[r] = 1
		}
	}
	if ok {
		return r
	}
	return missingGlyph
}

// kernOf is the kerning between two runes, remembered per face.
func (tf *textFace) kernOf(a, b rune) fixed.Int26_6 {
	if a >= emojiBase || b >= emojiBase {
		return 0
	}
	k := [2]rune{a, b}
	if v, ok := tf.kern[k]; ok {
		return v
	}
	v := fixed.Int26_6(0)
	if tf.cjk[a] == nil && tf.cjk[b] == nil {
		v = tf.face.Kern(a, b)
	}
	tf.kern[k] = v
	return v
}

func (tf *textFace) advance(r rune, tabular bool) fixed.Int26_6 {
	if tabular && r >= '0' && r <= '9' {
		return tf.digitAdv
	}
	if r >= 0 && r < 256 && tf.advKnown[r] {
		return tf.advLat[r]
	}
	if a, ok := tf.adv[r]; ok {
		return a
	}
	if r >= emojiBase {
		_, a := emojiBox(tf.px)
		tf.adv[r] = a
		return a
	}
	a, _ := tf.faceOf(r).GlyphAdvance(r)
	tf.adv[r] = a
	if r >= 0 && r < 256 {
		tf.advLat[r], tf.advKnown[r] = a, true
	}
	return a
}

// glyphAt rasterises (or fetches) r with its pen at quarter-pixel q.
func (e *textEngine) glyphAt(tf *textFace, r rune, q uint8) *glyph {
	k := glyphKey{r, q}
	if g, ok := tf.glyphs[k]; ok {
		return g
	}
	if e.cached >= glyphCacheLimit {
		for _, f := range e.faces {
			f.glyphs = map[glyphKey]*glyph{}
		}
		e.cached = 0
	}
	dot := fixed.Point26_6{X: fixed.Int26_6(int(q) * 64 / glyphSubpixels)}
	dr, mask, maskp, _, ok := tf.faceOf(r).Glyph(dot, r)
	g := &glyph{}
	if ok && dr.Dx() > 0 && dr.Dy() > 0 {
		g.ox, g.oy, g.w, g.h = dr.Min.X, dr.Min.Y, dr.Dx(), dr.Dy()
		g.a = make([]uint8, g.w*g.h)
		if am, isAlpha := mask.(*image.Alpha); isAlpha {
			for j := 0; j < g.h; j++ {
				src := am.PixOffset(maskp.X, maskp.Y+j)
				copy(g.a[j*g.w:(j+1)*g.w], am.Pix[src:src+g.w])
			}
		}
	}
	tf.glyphs[k] = g
	e.cached++
	return g
}

// pxSize is the pixel size of a style at the given metrics.
func (m Metrics) pxSize(ts TextStyle) int {
	return max(6, int(math.Round(ts.Size*m.S*m.TextScale)))
}

// fallbackScale is the bitmap-font magnification used when Inter is missing.
func fallbackScale(px int) int { return max(1, int(math.Round(float64(px)/9.0))) }

// TextWidth is the width in pixels of s on one line.
func (m Metrics) TextWidth(ts TextStyle, s string) int {
	e := textEngineInstance()
	px := m.pxSize(ts)
	if !e.ok {
		return utf8.RuneCountInString(s)*6*fallbackScale(px) - fallbackScale(px)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	tf := e.faceFor(ts.Weight, px)
	if tf == nil {
		return 0
	}
	return e.measureLocked(tf, ts.Tabular, s).Ceil()
}

func (e *textEngine) measureLocked(tf *textFace, tabular bool, s string) fixed.Int26_6 {
	var w fixed.Int26_6
	prev := rune(-1)
	for _, r := range foldEmoji(s) {
		r = tf.resolve(r)
		if r < 0 {
			continue
		}
		if prev >= 0 {
			w += tf.kernOf(prev, r)
		}
		w += tf.advance(r, tabular)
		prev = r
	}
	return w
}

// LineHeight is the distance between baselines for the style.
func (m Metrics) LineHeight(ts TextStyle) int {
	px := m.pxSize(ts)
	e := textEngineInstance()
	if !e.ok {
		return 9 * fallbackScale(px)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	tf := e.faceFor(ts.Weight, px)
	if tf == nil {
		return px
	}
	return int(math.Round(float64(px) * 1.25))
}

// CapHeight is the height of capital letters and digits above the baseline.
func (m Metrics) CapHeight(ts TextStyle) int {
	px := m.pxSize(ts)
	if !textEngineInstance().ok {
		return 7 * fallbackScale(px)
	}
	return int(math.Round(float64(px) * capHeightEm))
}

// Align places text relative to an anchor or rectangle.
type Align uint8

const (
	AlignLeft Align = iota
	AlignCenter
	AlignRight
)

// Text draws one line; x is the left edge, baseline the y of the baseline.
func (p *Painter) Text(m Metrics, x, baseline int, s string, ts TextStyle, col RGB) {
	p.textAt(m, float64(x), baseline, s, ts, col, 255)
}

// TextAligned draws one line aligned inside r, vertically centred on cap height.
func (p *Painter) TextAligned(m Metrics, r Rect, s string, ts TextStyle, col RGB, al Align) {
	w := m.TextWidth(ts, s)
	x := r.X
	switch al {
	case AlignCenter:
		x = r.X + (r.W-w)/2
	case AlignRight:
		x = r.Right() - w
	}
	base := r.Y + (r.H+m.CapHeight(ts))/2
	p.Clipped(r).textAt(m, float64(x), base, s, ts, col, 255)
}

// TextAlpha is Text with an opacity, used by transitions.
func (p *Painter) TextAlpha(m Metrics, x, baseline int, s string, ts TextStyle, col RGB, alpha uint8) {
	p.textAt(m, float64(x), baseline, s, ts, col, alpha)
}

func (p *Painter) textAt(m Metrics, x float64, baseline int, s string, ts TextStyle, col RGB, alpha uint8) {
	e := textEngineInstance()
	px := m.pxSize(ts)
	if !e.ok {
		p.bitmapText(int(x), baseline, s, fallbackScale(px), col, alpha)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	tf := e.faceFor(ts.Weight, px)
	if tf == nil {
		return
	}
	pen := fixed.Int26_6(math.Round(x * 64))
	prev := rune(-1)
	for _, r := range foldEmoji(s) {
		r = tf.resolve(r)
		if r < 0 {
			continue
		}
		if prev >= 0 {
			pen += tf.kernOf(prev, r)
		}
		adv := tf.advance(r, ts.Tabular)
		if id := emojiIndex(r); id >= 0 {
			p.drawEmoji(id, int((pen+32)>>6), baseline, px, alpha)
			pen += adv
			prev = r
			continue
		}
		gx := pen
		if ts.Tabular && r >= '0' && r <= '9' {
			if natural, ok := tf.face.GlyphAdvance(r); ok {
				gx += (adv - natural) / 2 // centre the digit in its fixed cell
			}
		}
		ix := int(gx >> 6)
		q := uint8(int(gx&63) * glyphSubpixels / 64)
		g := e.glyphAt(tf, r, q)
		if g.w > 0 {
			p.BlendMask(ix+g.ox, baseline+g.oy, g.w, g.h, g.a, col, alpha)
		}
		pen += adv
		prev = r
	}
}

// bitmapText is the emergency path: the 5×7 uppercase font, magnified.
func (p *Painter) bitmapText(x, y int, s string, scale int, col RGB, alpha uint8) {
	top := y - 7*scale
	for _, r := range s {
		r = unicode.ToUpper(r)
		glyphBits, ok := font5x7[r]
		if !ok {
			glyphBits = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			for bit := 0; bit < 5; bit++ {
				if glyphBits[row]&(1<<(4-bit)) != 0 {
					for dy := 0; dy < scale; dy++ {
						p.hspan(top+row*scale+dy, x+bit*scale, x+(bit+1)*scale, col, alpha)
					}
				}
			}
		}
		x += 6 * scale
	}
}

// Ellipsize shortens s so it fits in maxW, ending with an ellipsis. It
// measures the text once, prefix by prefix, so a long message costs a single
// pass however much has to be cut.
func (m Metrics) Ellipsize(ts TextStyle, s string, maxW int) string {
	s = foldEmoji(s)
	if m.TextWidth(ts, s) <= maxW {
		return s
	}
	runes := []rune(strings.TrimRight(s, " "))
	if e := textEngineInstance(); e.ok {
		if out, ok := m.ellipsizeFast(e, ts, runes, maxW); ok {
			return out
		}
	}
	for len(runes) > 0 {
		runes = runes[:len(runes)-1]
		cand := strings.TrimRight(string(runes), " ") + string(ellipsisRune)
		if m.TextWidth(ts, cand) <= maxW {
			return cand
		}
	}
	return string(ellipsisRune)
}

// ellipsizeFast finds the longest prefix whose width plus the ellipsis fits.
// Runes the font cannot place are skipped exactly as measureLocked skips them.
func (m Metrics) ellipsizeFast(e *textEngine, ts TextStyle, runes []rune, maxW int) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	tf := e.faceFor(ts.Weight, m.pxSize(ts))
	if tf == nil {
		return "", false
	}
	ell := tf.resolve(ellipsisRune)
	if ell < 0 {
		return "", false
	}
	ellAdv := tf.advance(ell, ts.Tabular)
	// widths[i] is the width of runes[:i] and lastRune[i] the last rune it placed.
	widths := make([]fixed.Int26_6, len(runes)+1)
	last := make([]rune, len(runes)+1)
	var w fixed.Int26_6
	prev := rune(-1)
	for i, r := range runes {
		if rr := tf.resolve(r); rr >= 0 {
			if prev >= 0 {
				w += tf.kernOf(prev, rr)
			}
			w += tf.advance(rr, ts.Tabular)
			prev = rr
		}
		widths[i+1], last[i+1] = w, prev
	}
	for i := len(runes) - 1; i >= 0; i-- {
		total := widths[i]
		if last[i] >= 0 {
			total += tf.kernOf(last[i], ell)
		}
		if (total + ellAdv).Ceil() <= maxW {
			return strings.TrimRight(string(runes[:i]), " ") + string(ellipsisRune), true
		}
	}
	return string(ellipsisRune), true
}

// Wrap breaks s into lines no wider than maxW. Explicit newlines are kept;
// words longer than a line are split by character. When maxLines > 0 and text
// is left over, the last line ends with an ellipsis. The text is never altered
// otherwise: nothing is dropped from what the sender wrote.
func (m Metrics) Wrap(ts TextStyle, s string, maxW, maxLines int) []string {
	k := wrapKey{ts.Weight, m.pxSize(ts), ts.Tabular, maxW, maxLines, s}
	wrapMemo.Lock()
	lines, ok := wrapMemo.m[k]
	wrapMemo.Unlock()
	if ok {
		return lines
	}
	lines = m.wrapLines(ts, s, maxW, maxLines)
	lines = lines[:len(lines):len(lines)] // a caller that appends gets a copy, not the cached array
	wrapMemo.Lock()
	if wrapMemo.m == nil || len(wrapMemo.m) >= wrapMemoLimit {
		wrapMemo.m = map[wrapKey][]string{}
	}
	wrapMemo.m[k] = lines
	wrapMemo.Unlock()
	return lines
}

// wrapKey is everything a wrap depends on; the result is shared and never
// modified.
type wrapKey struct {
	w        FontWeight
	px       int
	tabular  bool
	maxW     int
	maxLines int
	s        string
}

const wrapMemoLimit = 512

var wrapMemo struct {
	sync.Mutex
	m map[wrapKey][]string
}

func (m Metrics) wrapLines(ts TextStyle, s string, maxW, maxLines int) []string {
	s = foldEmoji(s)
	var lines []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		words := lineWords(para)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		cur := ""
		for _, word := range words {
			w, gap := word.text, word.gap()
			for m.TextWidth(ts, w) > maxW { // hard-split an oversized word
				head, rest := m.splitToFit(ts, w, maxW)
				if cur != "" {
					lines = append(lines, cur)
					cur = ""
				}
				lines = append(lines, head)
				w = rest
				if w == "" {
					break
				}
			}
			if w == "" {
				continue
			}
			if cur == "" {
				cur = w
			} else if m.TextWidth(ts, cur+gap+w) <= maxW {
				cur += gap + w
			} else {
				lines = append(lines, cur)
				cur = w
			}
		}
		if cur != "" {
			lines = append(lines, cur)
		}
	}
	if maxLines > 0 && len(lines) > maxLines {
		last := joinLines(lines[maxLines-1:])
		lines = append(lines[:maxLines-1], m.Ellipsize(ts, last, maxW))
	}
	return lines
}

// splitToFit returns the longest prefix of w that fits maxW (at least one rune).
func (m Metrics) splitToFit(ts TextStyle, w string, maxW int) (string, string) {
	runes := []rune(foldEmoji(w))
	n := 1
	for n < len(runes) && m.TextWidth(ts, string(runes[:n+1])) <= maxW {
		n++
	}
	return string(runes[:n]), string(runes[n:])
}
