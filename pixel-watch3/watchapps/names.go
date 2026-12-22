package watchapps

// Names and texts of strangers. An app's name is how people recognise it, so a
// name must not be able to pass for another: no invisible characters, no
// letters of two alphabets mixed ("Теа" with Cyrillic letters is not "Tea"),
// no pile of accents. Skeleton folds what still looks alike, so that a second
// "Tea" by another author is noticed.

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// invisible tells the characters that show nothing, or change how the text
// around them is shown: controls (also C1), format characters (zero-width,
// direction marks, tags), private use, surrogates, line and paragraph
// separators, non-characters.
func invisible(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Zl, unicode.Zp) ||
		(r >= 0xfdd0 && r <= 0xfdef) || r&0xfffe == 0xfffe || r == 0x115f || r == 0x1160 || r == 0x3164 || r == 0xffa0
}

// scriptsAllowed are the mixtures of alphabets that people really write: one
// alphabet, or Latin with the ones that go with Chinese, Japanese and Korean.
var scriptsAllowed = [][]*unicode.RangeTable{
	{unicode.Latin, unicode.Han, unicode.Hiragana, unicode.Katakana},
	{unicode.Latin, unicode.Han, unicode.Bopomofo},
	{unicode.Latin, unicode.Han, unicode.Hangul},
}

var scriptTables = func() []*unicode.RangeTable {
	var out []*unicode.RangeTable
	for name, t := range unicode.Scripts {
		if name != "Common" && name != "Inherited" {
			out = append(out, t)
		}
	}
	return out
}()

func scriptOf(r rune) *unicode.RangeTable {
	for _, t := range scriptTables {
		if unicode.Is(t, r) {
			return t
		}
	}
	return nil
}

// oneWritingSystem refuses names that mix alphabets to look like another word.
func oneWritingSystem(s string) bool {
	var used []*unicode.RangeTable
	for _, r := range s {
		if t := scriptOf(r); t != nil && !contains(used, t) {
			used = append(used, t)
		}
	}
	if len(used) <= 1 {
		return true
	}
	for _, set := range scriptsAllowed {
		all := true
		for _, t := range used {
			all = all && contains(set, t)
		}
		if all {
			return true
		}
	}
	return false
}

func contains(list []*unicode.RangeTable, t *unicode.RangeTable) bool {
	for _, x := range list {
		if x == t {
			return true
		}
	}
	return false
}

// fewMarks refuses more than two combining marks on one letter.
func fewMarks(s string) bool {
	run := 0
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
			if run++; run > 2 {
				return false
			}
		} else {
			run = 0
		}
	}
	return true
}

// lookAlike maps the letters of other alphabets, and the digits, that pass for
// Latin ones. It is not complete; together with oneWritingSystem it covers the
// tricks that cost nothing.
var lookAlike = map[rune]string{
	// Cyrillic
	'а': "a", 'в': "b", 'е': "e", 'ё': "e", 'з': "3", 'і': "i", 'ї': "i", 'ј': "j", 'к': "k", 'м': "m", 'н': "h", 'о': "o",
	'р': "p", 'с': "c", 'т': "t", 'у': "y", 'х': "x", 'ѕ': "s", 'ԁ': "d", 'һ': "h", 'ӏ': "l", 'ԛ': "q", 'ԝ': "w", 'ь': "b", 'п': "n",
	// Greek
	'α': "a", 'β': "b", 'γ': "y", 'ε': "e", 'η': "n", 'ι': "i", 'κ': "k", 'ν': "v", 'ο': "o", 'ρ': "p", 'τ': "t", 'υ': "u",
	'χ': "x", 'ω': "w", 'ϲ': "c", 'ϳ': "j",
	// Armenian, Cherokee and others that copy Latin shapes
	'օ': "o", 'ս': "u", 'հ': "h", 'ո': "n", 'ց': "g", 'Ꭺ': "a", 'Ꮯ': "c", 'Ꭼ': "e", 'Ꮋ': "h", 'Ꭻ': "j", 'Ꮶ': "k", 'Ꮇ': "m",
	'Ꮲ': "p", 'Ꮪ': "s", 'Ꭲ': "t", 'Ꮃ': "w", 'ı': "i", 'ȷ': "j", 'ɑ': "a", 'ɡ': "g", 'ʟ': "l", 'ɴ': "n", 'ꞵ': "b",
	// digits and signs
	'0': "o", '1': "l", '|': "l", '5': "s", '$': "s", '@': "a", '€': "e",
}

// Skeleton is what a name looks like, with the differences people do not see
// folded away: case, accents, width, spaces and punctuation, and letters of
// other alphabets that copy Latin ones. Two names with one skeleton can pass
// for each other.
func Skeleton(name string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(strings.ToLower(name)) {
		r = unicode.ToLower(r)
		switch {
		case unicode.Is(unicode.Mn, r), invisible(r):
		case lookAlike[r] != "":
			b.WriteString(lookAlike[r])
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	s := b.String()
	for _, pair := range [][2]string{{"rn", "m"}, {"vv", "w"}, {"cl", "d"}, {"i", "l"}} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}
