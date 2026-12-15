package main

import (
	"strings"
	"testing"
)

func TestEmojiFold(t *testing.T) {
	p := emojis()
	if p == nil {
		t.Fatal("the emoji pack does not parse")
	}
	for _, s := range []string{
		"😂", "❤️", "👍🏽", "👨‍👩‍👧‍👦", "🇮🇹", "🏳️‍🌈", "🤷🏻‍♀️", "8️⃣", "☀️", "🥳", "#️⃣", "©️",
	} {
		f := []rune(foldEmoji(s))
		if len(f) != 1 || emojiIndex(f[0]) < 0 {
			t.Errorf("%q folds to %d runes, want one emoji", s, len(f))
		}
	}
	for _, s := range []string{"Perché no?", "100 % © 2026", "a → b", "8 # *", "", "naïve – “ok” …"} {
		if foldEmoji(s) != s {
			t.Errorf("%q changed", s)
		}
	}
	mixed := "Ciao 😂😂, ok 👍🏽!"
	once := foldEmoji(mixed)
	if n := len([]rune(once)); n != len([]rune("Ciao xx, ok x!")) {
		t.Errorf("mixed text folds to %d runes", n)
	}
	if foldEmoji(once) != once {
		t.Error("folding twice changes the text")
	}
	// A private rune sent by somebody is never an index outside the pack.
	if emojiIndex(emojiBase+rune(len(p.entries))) != -1 || emojiIndex(0x10FFFF) != -1 {
		t.Error("index out of the pack accepted")
	}
}

func TestEmojiTextIsMeasuredWrappedAndDrawn(t *testing.T) {
	m := newMetrics(456, 456, 1)
	family := "👨‍👩‍👧‍👦"
	if one, two := m.TextWidth(tsBody, family), m.TextWidth(tsBody, family+family); one <= 0 || two != 2*one {
		t.Fatalf("widths %d and %d", one, two)
	}
	for _, ln := range m.Wrap(tsBody, strings.Repeat(family, 40), 200, 50) {
		if m.TextWidth(tsBody, ln) > 200 {
			t.Fatal("a line of emoji is wider than the space")
		}
		for _, r := range ln {
			if r < emojiBase && r != '…' {
				t.Fatalf("an emoji was cut: rune %U", r)
			}
		}
	}
	cv := newCanvas(64, 64)
	newPainter(cv).Text(m, 4, 44, "😂", tsTitle, RGB{255, 255, 255})
	coloured := false
	for i := 0; i+2 < len(cv.Pixels); i += 3 {
		if cv.Pixels[i] > 150 && cv.Pixels[i+2] < 100 {
			coloured = true
		}
	}
	if !coloured {
		t.Fatal("the emoji is not drawn in colour")
	}
}

func TestEmojiPackRejectsDamage(t *testing.T) {
	for _, n := range []int{0, 5, 9, 11, 200, 90000} {
		if parseEmojiPack(emojiPackRaw[:n]) != nil {
			t.Errorf("a pack cut at %d bytes was accepted", n)
		}
	}
}
