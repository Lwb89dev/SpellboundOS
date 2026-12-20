//go:build linux

package main

import "testing"

// The circle copy takes what is inside the circle and leaves the rest.
func TestBlitCircleCopiesOnlyInside(t *testing.T) {
	dst, src := newCanvas(100, 100), newCanvas(100, 100)
	dst.Clear(RGB{})
	src.Clear(RGB{200, 100, 50})
	blitCircle(dst, src, 50, 50, 20)
	px := func(x, y int) RGB {
		o := (y*100 + x) * 3
		return RGB{dst.Pixels[o], dst.Pixels[o+1], dst.Pixels[o+2]}
	}
	if px(50, 50) != (RGB{200, 100, 50}) || px(50, 32) != (RGB{200, 100, 50}) {
		t.Fatalf("inside: %v %v", px(50, 50), px(50, 32))
	}
	if px(50, 25) != (RGB{}) || px(10, 10) != (RGB{}) || px(72, 50) != (RGB{}) {
		t.Fatalf("outside: %v %v %v", px(50, 25), px(10, 10), px(72, 50))
	}
}

// The end of the guide closes into the logo, then opens onto the face; the
// guide is marked done and input is held while the way in runs.
func TestGuideEndsByGoingIntoTheWatch(t *testing.T) {
	fx, _ := pairingFixture(t)
	fx.ui.mu.Lock()
	fx.ui.manual = true
	fx.ui.mu.Unlock()
	openGuide(fx)
	fx.ui.with(func() { fx.ui.onboardGoLocked(onboardDone); fx.ui.anim.finishAll() })
	fx.tapItem("onboard-start")
	fx.ui.mu.Lock()
	busy, route := fx.ui.introBusyLocked(), fx.ui.topRouteLocked()
	fx.ui.mu.Unlock()
	if !busy || route != routeOnboard {
		t.Fatalf("at the start of the way in: busy %v route %q", busy, route)
	}
	if fx.ui.backLocked(); fx.snap().Route != routeOnboard {
		t.Fatal("back must not interrupt the way in")
	}
	for _, at := range []float64{0.2, burrowCloseEnd + 0.01, 0.9} {
		fx.ui.mu.Lock()
		fx.ui.anim.step(fx.now + uiTime(at*float64(burrowDur)))
		fx.ui.mu.Unlock()
	}
	fx.ui.mu.Lock()
	fx.ui.anim.finishAll()
	busy, route = fx.ui.introBusyLocked(), fx.ui.topRouteLocked()
	fx.ui.mu.Unlock()
	if busy || route != "" || fx.rt.store.Config().Onboarding != onboardingDoneValue {
		t.Fatalf("after the way in: busy %v route %q onboarding %q", busy, route, fx.rt.store.Config().Onboarding)
	}
}
