//go:build linux

package main

import (
	_ "embed"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

// Chinese and Japanese. Inter has no such characters, so they come from two
// subsets of Noto Sans CJK Medium (SIL OFL 1.1, fonts/OFL-NotoSansCJK.txt, made
// by tools/build_cjk_fonts.py). Many code points are drawn differently in the two
// countries: the language of the interface decides which font is asked first. The
// fonts are parsed when the first such character appears.

//go:embed fonts/NotoSansSC-Medium.subset.otf
var fontSC []byte

//go:embed fonts/NotoSansJP-Medium.subset.otf
var fontJP []byte

type cjkFace struct{ face font.Face }

var cjkFonts [2]struct {
	parsed bool
	font   *opentype.Font
}

// cjkFont parses font i (0 Chinese, 1 Japanese) once. Callers hold e.mu.
func cjkFont(i int) *opentype.Font {
	f := &cjkFonts[i]
	if !f.parsed {
		f.parsed = true
		if parsed, err := opentype.Parse([][]byte{fontSC, fontJP}[i]); err == nil {
			f.font = parsed
		}
	}
	return f.font
}

// findCJK looks for r in the CJK fonts and remembers where it is.
func (tf *textFace) findCJK(r rune) bool {
	if r < 0x2E80 {
		return false
	}
	order := [2]int{0, 1}
	if tf.engine.jp {
		order = [2]int{1, 0}
	}
	for _, i := range order {
		if tf.cjkFaces[i] == nil {
			f := cjkFont(i)
			if f == nil {
				continue
			}
			face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(tf.px), DPI: 72, Hinting: font.HintingNone})
			if err != nil {
				continue
			}
			tf.cjkFaces[i] = &cjkFace{face}
		}
		if _, ok := tf.cjkFaces[i].face.GlyphAdvance(r); ok {
			tf.cjk[r] = tf.cjkFaces[i]
			return true
		}
	}
	return false
}

func (tf *textFace) faceOf(r rune) font.Face {
	if r >= 0x2E80 {
		if c := tf.cjk[r]; c != nil {
			return c.face
		}
	}
	return tf.face
}

// setTextLanguage picks the shapes of the characters the two countries share.
func setTextLanguage(lang string) {
	e := textEngineInstance()
	e.mu.Lock()
	defer e.mu.Unlock()
	if jp := lang == "ja"; jp != e.jp {
		e.jp = jp
		e.faces, e.cached = map[faceKey]*textFace{}, 0
	}
}

// ---- line breaking ---------------------------------------------------------

// lineWord is a piece of text that stays on one line.
type lineWord struct {
	text  string
	glued bool // no space before it: Chinese and Japanese are written without
}

func (w lineWord) gap() string {
	if w.glued {
		return ""
	}
	return " "
}

func joinWords(words []lineWord) string {
	var b strings.Builder
	for _, w := range words {
		if w.text == "\n" {
			b.WriteString(" ")
			continue
		}
		b.WriteString(w.gap() + w.text)
	}
	return b.String()
}

// ideographic tells characters between which a line may break.
func ideographic(r rune) bool {
	return r >= 0x2E80 && r <= 0x9FFF || r >= 0xF900 && r <= 0xFAFF || r >= 0xFF00 && r <= 0xFFEF
}

const (
	// notFirst never begin a line, notLast never end one (a short form of the
	// Japanese kinsoku rules, good for Chinese too).
	notFirst = "、。，．・：；？！゛゜ヽヾゝゞ々ー’”）〕］｝〉》」』】°′″℃％‰ぁぃぅぇぉっゃゅょゎァィゥェォッャュョヮヵヶ…,.:;?!)]}%"
	notLast  = "‘“（〔［｛〈《「『【([{"
)

// joinLines undoes a wrap, for a text that is cut after all.
func joinLines(lines []string) string {
	var b strings.Builder
	last := rune(-1)
	for _, l := range lines {
		if first, _ := utf8.DecodeRuneInString(l); b.Len() > 0 && !(ideographic(last) || ideographic(first)) {
			b.WriteByte(' ')
		}
		b.WriteString(l)
		last, _ = utf8.DecodeLastRuneInString(l)
	}
	return b.String()
}

// lineWords splits a paragraph where a line may break: at spaces, and around
// each ideograph or kana.
func lineWords(para string) []lineWord {
	var out []lineWord
	for _, field := range strings.Fields(para) {
		if strings.IndexFunc(field, ideographic) < 0 {
			out = append(out, lineWord{text: field})
			continue
		}
		start := 0
		glued := false
		prev := rune(-1)
		for i, r := range field {
			if prev >= 0 && (ideographic(r) || ideographic(prev)) &&
				!strings.ContainsRune(notFirst, r) && !strings.ContainsRune(notLast, prev) {
				out = append(out, lineWord{field[start:i], glued})
				start, glued = i, true
			}
			prev = r
		}
		out = append(out, lineWord{field[start:], glued})
	}
	return out
}
