//go:build linux

package main

import (
	"testing"
	"time"
)

// pairingFixture is a watch UI whose pairing hub keeps keys in memory.
func pairingFixture(t *testing.T) (*uiFix, *hubFixture) {
	t.Helper()
	fx := newUIFixture(t, 456)
	h := newHubFixture()
	fx.rt.pairing = h.hub
	h.hub.changed = fx.rt.pairingChanged
	return fx, h
}

func TestPairScreenFollowsTheWholeExchange(t *testing.T) {
	fx, h := pairingFixture(t)
	fx.open("settings/pair")
	if fx.item("pair-start") == nil || fx.item("pair-stop") != nil {
		t.Fatal("an idle screen must offer to start and nothing else")
	}
	fx.tapItem("pair-start")
	if st := h.hub.Status(); st.Phase != pairWaiting {
		t.Fatalf("start did not open the window: %+v", st)
	}
	if fx.item("pair-stop") == nil || fx.item("pair-start") != nil {
		t.Fatal("while waiting the screen must offer Stop")
	}

	p := newTestPhone(t)
	h.run(t, p)
	if fx.item("pair-same") == nil || fx.item("pair-differ") == nil || fx.item("pair-stop") != nil {
		t.Fatal("with a number on screen the owner must be able to say same or different")
	}
	fx.tapItem("pair-same")
	if st := h.hub.Status(); st.Phase != pairAccepted {
		t.Fatalf("tapping Same: %+v", st)
	}
	if fx.item("pair-same") != nil {
		t.Fatal("Same must not be offered twice")
	}
	if reply, err := h.hub.handle(p.confirm()); err != nil || !p.checkDone(reply) {
		t.Fatalf("the phone's proof after Same: %x %v", reply, err)
	}
	if st := h.hub.Status(); st.Phase != pairSucceeded {
		t.Fatalf("after DONE: %+v", st)
	}
	fx.ui.with(func() {})
	if fx.item("pair-start") == nil {
		t.Fatal("after success the owner can pair another phone")
	}
}

func TestPairScreenDifferentEndsThePairing(t *testing.T) {
	fx, h := pairingFixture(t)
	fx.open("settings/pair")
	fx.tapItem("pair-start")
	p := newTestPhone(t)
	h.run(t, p)
	fx.tapItem("pair-differ")
	st := h.hub.Status()
	if st.Phase != pairFailed || st.Reason != "rejected" || h.kept != nil {
		t.Fatalf("Different: %+v kept=%x", st, h.kept)
	}
	if len(h.pushed) != 1 || h.pushed[0][0] != wirePairAbort {
		t.Fatalf("the phone was not told: %x", h.pushed)
	}
	// Even a later, valid proof cannot make the pairing happen.
	reply, _ := h.hub.handle(p.confirm())
	if p.checkDone(reply) || h.kept != nil {
		t.Fatal("a pairing the owner refused went through")
	}
}

// The number appears by itself: the owner may be on the watch face when the
// phone arrives, and a number nobody sees would end in a timeout.
func TestPairScreenComesUpWhenANumberIsReady(t *testing.T) {
	fx, h := pairingFixture(t)
	fx.open("home")
	h.hub.Open(0) // for instance from the console
	if got := fx.snap().Route; got == routePair {
		t.Fatal("waiting alone must not take over the screen")
	}
	h.run(t, newTestPhone(t))
	if got := fx.snap().Route; got != routePair {
		t.Fatalf("a number is ready but the screen shows %q", got)
	}
	if fx.item("pair-same") == nil {
		t.Fatal("the buttons are missing on the screen that came up")
	}
	// Back leaves the screen; the pairing stays open until Stop, the answer or the time.
	fx.ui.with(func() { fx.ui.popLocked(false) })
}

func TestPairScreenIsInSettingsAndNamed(t *testing.T) {
	fx, _ := pairingFixture(t)
	fx.open("settings")
	if fx.item("nav-"+routePair) == nil {
		fx.scrollToItem("nav-" + routePair)
	}
	if fx.item("nav-"+routePair) == nil {
		t.Fatal("Settings has no Pair phone row")
	}
	for _, lang := range []string{"en", "it"} {
		for _, key := range []string{"set.pair", "pair.intro", "pair.start", "pair.waiting", "pair.time", "pair.compare",
			"pair.same", "pair.differ", "pair.cancel", "pair.accepted", "pair.done", "pair.done.sub", "pair.again", "pair.fail",
			"pair.why.timeout", "pair.why.rejected", "pair.why.phone", "pair.why.proof", "pair.why.attempts", "pair.why.storage"} {
			if got := tr(lang, key); got == "" || got == key {
				t.Errorf("%s: no text for %q", lang, key)
			}
		}
	}
}

func TestPairScreenWindowRunsOutOnItsOwn(t *testing.T) {
	fx, h := pairingFixture(t)
	fx.open("settings/pair")
	fx.tapItem("pair-start")
	*h.clock = h.clock.Add(pairWindow + time.Second)
	fx.ui.with(func() {})
	if st := h.hub.Status(); st.Phase != pairFailed || st.Reason != "timeout" {
		t.Fatalf("after the window: %+v", st)
	}
	if fx.item("pair-start") == nil {
		t.Fatal("after a timeout the owner must be able to start again")
	}
}
