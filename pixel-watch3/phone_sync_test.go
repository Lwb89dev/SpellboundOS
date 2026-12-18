//go:build linux

package main

import (
	"math"
	"strings"
	"testing"
)

func TestPhoneLanguageSetsTheWatch(t *testing.T) {
	fx := newUIFixture(t, 456)
	dev := &osWatchBridge{rt: fx.rt}
	send := func(code string) uint8 {
		return dispatchControl(dev, controlFrame{kind: msgLanguage, seq: 1, payload: []byte(code)}).kind
	}
	if send("it") != msgAck || fx.rt.store.Config().Language != "it" || fx.ui.langSnapshot() != "it" {
		t.Fatalf("an Italian app makes the watch Italian: %q", fx.ui.langSnapshot())
	}
	// A choice made on the watch holds while the phone keeps its language.
	fx.ui.setConfig(func(c *OSConfig) { c.Language = "en" }, nil)
	if send("it") != msgAck || fx.ui.langSnapshot() != "en" {
		t.Fatal("a reconnect must not undo the choice made on the watch")
	}
	if send("en") != msgAck || send("it") != msgAck || fx.ui.langSnapshot() != "it" {
		t.Fatal("a new language on the phone is followed")
	}
	for _, bad := range []string{"mt", "ga", "", "ita"} {
		if send(bad) != msgNack || fx.ui.langSnapshot() != "it" {
			t.Fatalf("%q should change nothing", bad)
		}
	}
}

func TestFailedReplyIsShown(t *testing.T) {
	fx := newUIFixture(t, 456)
	dev := &osWatchBridge{rt: fx.rt}
	send := func(p ...byte) uint8 {
		return dispatchControl(dev, controlFrame{kind: msgNotifyResult, seq: 1, payload: p}).kind
	}
	if send(11, 0, 0, 0, 0, 1) != msgAck || fx.snap().Toast != "" {
		t.Fatal("a reply that went through says nothing more")
	}
	if send(11, 0, 0, 0, 0, 0) != msgAck || fx.snap().Toast != tr(fx.ui.langSnapshot(), "notif.action.failed") {
		t.Fatalf("toast %q", fx.snap().Toast)
	}
	if send(11, 0, 0) != msgNack {
		t.Fatal("short result accepted")
	}
}

// A toast is there to be read: it takes two lines rather than being cut, and
// stays inside the round screen.
func TestToastsAreNotCut(t *testing.T) {
	m := newMetrics(456, 456, 1)
	for _, lang := range []string{"en", "it"} {
		for _, key := range []string{"call.answered", "notif.action.failed", "calls.pair.hint", "notif.reply.sent"} {
			s := tr(lang, key)
			lines, r := toastLines(m, s)
			if strings.Join(lines, " ") != s {
				t.Errorf("%s %s is cut: %q", lang, key, lines)
			}
			for _, c := range [][2]int{{r.X + m.dp(14), r.Bottom()}, {r.Right() - m.dp(14), r.Bottom()}} {
				if math.Hypot(float64(c[0])-m.CX, float64(c[1])-m.CY) > m.R {
					t.Errorf("%s %s leaves the screen: %+v", lang, key, r)
				}
			}
		}
	}
}
