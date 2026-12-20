//go:build linux

package main

import (
	"testing"
	"time"
)

func openGuide(fx *uiFix) {
	fx.ui.with(func() { fx.ui.startOnboardingLocked() })
}

func guidePage(fx *uiFix) int {
	fx.ui.mu.Lock()
	defer fx.ui.mu.Unlock()
	return fx.ui.onboard.page
}

// A brand-new watch asks for the guide; one configured before the guide
// existed (no "onboarding" key) does not, nor one that finished it.
func TestOnboardingOnlyOnABrandNewWatch(t *testing.T) {
	if !onboardingPending(defaultOSConfig()) {
		t.Fatal("a brand-new configuration must start the guide")
	}
	cfg, ok := decodeOSConfig([]byte(`{"accent_color":"#FF7A18","language":"it"}`))
	if !ok || onboardingPending(cfg) {
		t.Fatalf("an existing watch would see the guide again: %+v", cfg.Onboarding)
	}
	cfg.Onboarding = onboardingDoneValue
	if onboardingPending(cfg) {
		t.Fatal("a finished guide came back")
	}
}

func TestOnboardingWalksToPairingAndFinishes(t *testing.T) {
	fx, h := pairingFixture(t)
	openGuide(fx)
	if fx.snap().Route != routeOnboard || fx.item("onboard-next") == nil || fx.item("onboard-lang") == nil {
		t.Fatalf("welcome page: route %q, layers %s", fx.snap().Route, fx.ui.describeLayers())
	}
	fx.tapItem("onboard-next")
	if guidePage(fx) != onboardApp {
		t.Fatalf("page %d after Next, want the app page", guidePage(fx))
	}
	fx.ui.mu.Lock()
	qr := fx.ui.onboard.qr
	fx.ui.mu.Unlock()
	if qr == nil {
		t.Fatal("the app page drew no QR code")
	}
	fx.tapItem("onboard-next")
	if guidePage(fx) != onboardPair || fx.item("onboard-pair") == nil || fx.item("onboard-later") == nil {
		t.Fatalf("pairing page: %d", guidePage(fx))
	}
	fx.tapItem("onboard-pair")
	if st := h.hub.Status(); st.Phase != pairWaiting || fx.snap().Route != routePair {
		t.Fatalf("Pair did not open the window: %+v route %q", st, fx.snap().Route)
	}

	p := newTestPhone(t)
	h.run(t, p)
	fx.tapItem("pair-same")
	if reply, err := h.hub.handle(p.confirm()); err != nil || !p.checkDone(reply) {
		t.Fatalf("the phone's proof: %x %v", reply, err)
	}
	fx.ui.with(func() {})
	if fx.snap().Route != routeOnboard || guidePage(fx) != onboardDone {
		t.Fatalf("after the pairing: route %q page %d, want the last page", fx.snap().Route, guidePage(fx))
	}
	fx.tapItem("onboard-start")
	if fx.snap().Route != "" {
		t.Fatalf("Start left route %q", fx.snap().Route)
	}
	if got := fx.rt.store.Config().Onboarding; got != onboardingDoneValue {
		t.Fatalf("the guide was not marked done: %q", got)
	}
}

// The number shows up on top of the guide when the phone starts first.
func TestOnboardingShowsTheNumberOverTheGuide(t *testing.T) {
	fx, h := pairingFixture(t)
	openGuide(fx)
	h.hub.Open(0)
	h.run(t, newTestPhone(t))
	fx.ui.with(func() {})
	if fx.snap().Route != routePair || fx.item("pair-same") == nil {
		t.Fatalf("the number is not on screen: route %q", fx.snap().Route)
	}
	fx.ui.with(func() { fx.ui.backLocked() })
	if fx.snap().Route != routeOnboard {
		t.Fatalf("back from the number left the guide: route %q", fx.snap().Route)
	}
}

func TestOnboardingBackAndLater(t *testing.T) {
	fx, _ := pairingFixture(t)
	openGuide(fx)
	fx.ui.with(func() { fx.ui.backLocked() })
	if fx.snap().Route != routeOnboard || guidePage(fx) != onboardWelcome {
		t.Fatal("back on the first page must keep the guide")
	}
	fx.ui.with(func() { fx.ui.onboardGoLocked(onboardPair) })
	fx.ui.with(func() { fx.ui.backLocked() })
	if guidePage(fx) != onboardApp {
		t.Fatalf("back from pairing: page %d", guidePage(fx))
	}
	fx.swipe("left")
	if guidePage(fx) != onboardPair {
		t.Fatalf("a left swipe did not turn the page: %d", guidePage(fx))
	}
	fx.swipe("right")
	if fx.snap().Route != routeOnboard || guidePage(fx) != onboardApp {
		t.Fatalf("a right swipe: route %q page %d", fx.snap().Route, guidePage(fx))
	}
	fx.ui.with(func() { fx.ui.onboardGoLocked(onboardPair) })
	fx.tapItem("onboard-later")
	if fx.snap().Route != "" || fx.rt.store.Config().Onboarding != onboardingDoneValue {
		t.Fatalf("Later: route %q onboarding %q", fx.snap().Route, fx.rt.store.Config().Onboarding)
	}
}

// Pairing is the first Settings entry, and the phone chip of the quick
// settings opens it while no phone is connected.
func TestPairingIsEasyToFind(t *testing.T) {
	if settingsPages[0].route != routePair {
		t.Fatalf("first Settings entry is %q", settingsPages[0].route)
	}
	fx, _ := pairingFixture(t)
	fx.open("quick")
	fx.tapItem("qs-link")
	if fx.snap().Route != routePair {
		t.Fatalf("the phone chip opened %q", fx.snap().Route)
	}
}

// The breathing logo opens by itself even when no frame moves its animation,
// and the guide follows it.
func TestBreathingLogoGivesWayToTheGuide(t *testing.T) {
	fx, _ := pairingFixture(t)
	fx.ui.mu.Lock()
	fx.ui.manual = true // the fixture clock stands still: no frame finishes the animation
	fx.ui.mu.Unlock()
	fx.ui.with(func() { fx.ui.startStartupLocked(true, true) })
	busy := func() bool {
		fx.ui.mu.Lock()
		defer fx.ui.mu.Unlock()
		return fx.ui.introBusyLocked()
	}
	if !busy() {
		t.Fatal("the logo is not on screen")
	}
	deadline := time.Now().Add(bootMinShown + irisOpenDur + 3*time.Second)
	for time.Now().Before(deadline) && busy() {
		time.Sleep(50 * time.Millisecond)
	}
	if busy() || fx.snap().Route != routeOnboard {
		t.Fatalf("after the logo: still on %v, route %q", busy(), fx.snap().Route)
	}
}

// On a watch that already has a phone the pairing page says so and goes on,
// with pairing another phone as the second choice.
func TestOnboardingPairingPageKnowsAPairedPhone(t *testing.T) {
	fx, h := pairingFixture(t)
	openGuide(fx)
	fx.ui.with(func() { fx.ui.onboardGoLocked(onboardPair) })
	if fx.item("onboard-pair") == nil || fx.item("onboard-pair-again") != nil {
		t.Fatal("a watch with no phone must ask for the pairing")
	}
	fx.swipe("left")
	if guidePage(fx) != onboardPair {
		t.Fatal("with no phone a swipe must not skip the pairing")
	}

	// A phone that sent its language earlier counts as paired.
	if _, err := fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.PhoneLanguage = "it"; return nil }); err != nil {
		t.Fatal(err)
	}
	if fx.item("onboard-pair") != nil || fx.item("onboard-next") == nil || fx.item("onboard-pair-again") == nil {
		t.Fatalf("paired watch: layers %s", fx.ui.describeLayers())
	}
	fx.swipe("left")
	if guidePage(fx) != onboardDone {
		t.Fatalf("a swipe on the done pairing page: page %d", guidePage(fx))
	}
	fx.ui.with(func() { fx.ui.onboardGoLocked(onboardPair) })
	fx.tapItem("onboard-pair-again")
	if st := h.hub.Status(); st.Phase != pairWaiting || fx.snap().Route != routePair {
		t.Fatalf("Pair another: %+v route %q", st, fx.snap().Route)
	}

	// A live link alone is enough too.
	fx2, _ := pairingFixture(t)
	openGuide(fx2)
	fx2.ui.with(func() { fx2.ui.onboardGoLocked(onboardPair) })
	fx2.rt.touchLink()
	fx2.tapItem("onboard-next")
	if guidePage(fx2) != onboardDone {
		t.Fatalf("Next on the done pairing page: page %d", guidePage(fx2))
	}
}
