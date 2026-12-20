//go:build linux

package main

import (
	"math"
	"time"
)

// The way into SpellboundOS. While the watch starts, the logo breathes on
// black (it takes over from the bootloader's logo as soon as the display
// driver is up). When the start is far enough, the logo takes a breath in and
// the screen opens from it in a widening circle, like coming out of a round
// burrow into the watch. The end of the first-start guide goes the other way
// first: the guide closes into the logo, then the watch opens from it.
// The pages of the guide follow each other in circles too.

var brandOrange = RGB{0xFF, 0x7A, 0x18}

const (
	breathPeriod = 3200 * time.Millisecond
	// bootMinShown: the logo breathes at least this long on a real display,
	// so the opening never follows the first frame at once.
	bootMinShown = 1600 * time.Millisecond
	// bootMaxWait opens the watch even if the bring-up never says it is ready.
	bootMaxWait = 75 * time.Second
	irisOpenDur = 1100 * time.Millisecond
	// The end of the guide: closing into the logo, a beat, then the opening.
	burrowDur      = 1900 * time.Millisecond
	burrowCloseEnd = 0.36 // of burrowDur: the circle has closed on the logo
	burrowOpenFrom = 0.44 // of burrowDur: the opening starts
	pageTurnDur    = 460 * time.Millisecond
	introLogoDP    = 132
)

type introState struct {
	// The start: breathing until the bring-up is ready.
	waiting   bool
	ready     bool
	startedAt uiTime // when the breathing began (UI clock)
	shownAt   uiTime // first frame on a real display; 0 until then
	then      func() // what the opening leads to (guide or face), run at its start

	// The opening (and, at the end of the guide, the closing before it).
	irisOn     bool
	irisP      float64 // 0..1 over the whole tween
	burrow     bool    // closes over the screen first
	switched   bool    // the screen under the circle has become the destination
	switchTo   func()  // the navigation change, done once the circle is closed
	breathAtGo float64 // breath (0..1) when the opening began, so it does not jump

	// A page of the guide turning.
	pageOn   bool
	pageFrom int
	pageTo   int
	pageP    float64
	pageX    float64 // where the circle grows from
	pageY    float64
}

// introBusyLocked: the start or a transition covers the screen and takes no input.
func (u *WatchUIShell) introBusyLocked() bool {
	return u.intro.waiting || u.intro.irisOn
}

// breath is 0 (out) .. 1 (in) at t on the breathing cycle.
func breath(t uiTime) float64 {
	ph := float64(t%breathPeriod) / float64(breathPeriod)
	return 0.5 - 0.5*math.Cos(2*math.Pi*ph)
}

// startBootLocked shows the breathing logo until bootReadyLocked; then opens
// onto whatever then() navigates to.
func (u *WatchUIShell) startBootLocked(waitForBringUp bool, then func()) {
	u.intro = introState{waiting: true, ready: !waitForBringUp, startedAt: u.clk(), then: then}
	u.dirty = true
	go warmIntroLogos(u.introLogoBase())
	// Bounded even if the bring-up never reports, or no display ever shows
	// up: then the intro just ends, so it cannot keep the watch awake.
	time.AfterFunc(bootMaxWait, func() {
		u.BootReady()
		time.AfterFunc(bootMinShown+irisOpenDur+time.Second, func() {
			u.with(func() {
				if u.intro.waiting {
					u.beginOpeningLocked(u.clk())
				}
				if u.intro.irisOn && !u.intro.burrow {
					u.anim.cancel("iris")
					u.intro.irisOn = false
				}
			})
		})
	})
}

// BootReady tells the start that the watch is usable: the breathing gives
// way to the opening at the next frame on a real display.
func (u *WatchUIShell) BootReady() {
	u.with(func() {
		if u.intro.waiting {
			u.intro.ready = true
			u.dirty = true
		}
	})
	u.requestRender()
}

// realDisplay reports whether frames reach a panel (not the memory stand-in
// used until the display driver is loaded). Call it without u.mu held.
func (u *WatchUIShell) realDisplay() bool {
	if u.rt == nil || u.rt.display == nil || !u.rt.bootWaits {
		return true // no autostart (tests, a bare shell): no driver to wait for
	}
	return u.rt.display.Info().Backend != "memory"
}

// stepIntroLocked runs once per frame; true while the intro needs frames.
func (u *WatchUIShell) stepIntroLocked(now uiTime, real bool) bool {
	in := &u.intro
	if in.waiting {
		if !real {
			return false // nothing to animate on the memory stand-in: save the CPU
		}
		if in.shownAt == 0 {
			in.shownAt = now
		}
		if in.ready && now-in.shownAt >= bootMinShown {
			u.beginOpeningLocked(now)
		}
		return true
	}
	return in.irisOn || in.pageOn
}

// beginOpeningLocked ends the breathing and opens the watch from the logo.
func (u *WatchUIShell) beginOpeningLocked(now uiTime) {
	in := &u.intro
	in.waiting = false
	in.irisOn, in.burrow, in.switched, in.irisP = true, false, true, 0
	in.breathAtGo = breath(now - in.shownAt)
	if in.then != nil {
		in.then()
		in.then = nil
	}
	u.anim.start("iris", now, 0, 1, irisOpenDur, easeLinear, func(v float64) { u.intro.irisP = v }, func() {
		u.intro.irisOn = false
		u.dirty = true
	})
	// Ends even if no frame finishes the tween (reduced motion ends it at once).
	time.AfterFunc(irisOpenDur+600*time.Millisecond, func() {
		u.with(func() {
			if u.intro.irisOn && !u.intro.burrow {
				u.anim.cancel("iris")
				u.intro.irisOn = false
				u.dirty = true
			}
		})
	})
	u.dirty = true
}

// startBurrowLocked closes the current screen into the logo, runs switchTo
// (the navigation change) while the circle is shut, then opens onto it.
func (u *WatchUIShell) startBurrowLocked(switchTo func()) {
	in := &u.intro
	*in = introState{irisOn: true, burrow: true, switchTo: switchTo, breathAtGo: 0.5}
	go warmIntroLogos(u.introLogoBase())
	doSwitch := func() {
		if !u.intro.switched {
			u.intro.switched = true
			if u.intro.switchTo != nil {
				u.intro.switchTo()
				u.intro.switchTo = nil
			}
		}
	}
	u.anim.start("iris", u.clk(), 0, 1, burrowDur, easeLinear, func(v float64) {
		u.intro.irisP = v
		if v >= burrowCloseEnd {
			doSwitch()
		}
	}, func() {
		doSwitch()
		u.intro.irisOn = false
		u.dirty = true
	})
	time.AfterFunc(burrowDur+600*time.Millisecond, func() {
		u.with(func() {
			if u.intro.irisOn && u.intro.burrow {
				u.anim.cancel("iris")
				doSwitch()
				u.intro.irisOn = false
				u.dirty = true
			}
		})
	})
	u.dirty = true
}

// startPageTurnLocked shows the guide moving from page from to page to, the
// new page growing in a circle from (x, y); going back, the old page shrinks
// into that point.
func (u *WatchUIShell) startPageTurnLocked(from, to int, x, y float64) {
	in := &u.intro
	in.pageOn, in.pageFrom, in.pageTo, in.pageX, in.pageY, in.pageP = true, from, to, x, y, 0
	u.anim.start("page-turn", u.clk(), 0, 1, pageTurnDur, easeInOutCubic, func(v float64) { u.intro.pageP = v }, func() {
		u.intro.pageOn = false
		u.dirty = true
	})
	u.dirty = true
}

func (u *WatchUIShell) introLogoBase() int {
	w, h := u.displaySizeLocked()
	return newMetrics(w, h, u.theme.TextScale).dp(introLogoDP)
}

// introLogoStep quantizes logo sizes so the scaled copies can be cached.
const introLogoStep = 6

func introLogoSize(px float64) int {
	return max(introLogoStep, int(math.Round(px/introLogoStep))*introLogoStep)
}

// warmIntroLogos scales the logo to every size the intro uses, off the UI
// goroutine, so no frame waits for a resize.
func warmIntroLogos(base int) {
	b := float64(base)
	for px := b * 0.9; px <= b*1.1+introLogoStep; px += introLogoStep {
		logoAt(introLogoSize(px))
	}
	for px := b; px <= b*irisLogoGrow+introLogoStep; px += introLogoStep {
		logoAt(introLogoSize(px))
	}
}

// irisLogoGrow is how much the logo grows as the watch opens through it.
const irisLogoGrow = 2.6

// ---- composition ------------------------------------------------------------

// introLayersLocked replaces the layer stack while the intro covers the
// screen. base is the stack the screen would show without it.
func (u *WatchUIShell) introLayersLocked(c *sceneCtx, base []uiLayer) []uiLayer {
	in := &u.intro
	m := c.m
	cx, cy := m.CX, m.CY-float64(c.dp(18)) // the logo's centre
	full := math.Hypot(float64(m.W)/2, float64(m.H)/2) + float64(c.dp(30))
	logoBase := float64(c.dp(introLogoDP))
	hole := logoBase * 0.62

	if in.waiting {
		t := c.now - in.shownAt
		if in.shownAt == 0 {
			t = 0
		}
		return []uiLayer{{sc: c.breathScene(breath(t), clampF(float64(t)/float64(900*time.Millisecond), 0, 1)), modal: true, name: "intro"}}
	}

	// The iris: how far it is open, and what is drawn around it.
	p := in.irisP
	var r, ringA, logoScale, logoA, wordA, dark float64
	open := func(q float64) {
		e := easeInOutCubic(q)
		r = hole + (full-hole)*e
		if !in.burrow {
			r = full * e
		}
		ringA = 230 * (1 - q) * math.Min(1, q*8)
		grow := 1 + (irisLogoGrow-1)*q*q
		logoScale = (0.95 + 0.07*in.breathAtGo) * grow
		logoA = 255 * math.Pow(1-q, 3)
		wordA = 255 * math.Max(0, 1-q*4)
	}
	switch {
	case in.burrow && p < burrowCloseEnd:
		q := easeInOutCubic(p / burrowCloseEnd)
		r = full + (hole-full)*q
		ringA = 220 * math.Min(1, q*5)
		dark = q // the inside of the burrow goes dark as it closes
		logoScale = 0.7 + 0.3*q
		logoA = 255 * q * q
	case in.burrow && p < burrowOpenFrom:
		q := (p - burrowCloseEnd) / (burrowOpenFrom - burrowCloseEnd)
		r, ringA, dark = hole, 220, 1
		logoScale = 1 + 0.05*math.Sin(math.Pi*q) // one small breath in the dark
		logoA = 255
	case in.burrow:
		in.breathAtGo = 0.5
		open((p - burrowOpenFrom) / (1 - burrowOpenFrom))
	default:
		open(p)
		if p < 0.18 { // the breath in that starts the opening, before the circle shows
			r = 0
		} else {
			open((p - 0.18) / 0.82)
		}
	}

	layers := []uiLayer{{sc: &uiScene{id: "intro-black", opaque: true}, name: "intro-black"}}
	for _, l := range base {
		if l.ox != 0 || l.oy != 0 {
			continue // a screen in mid-slide is not what the circle reveals
		}
		l.clip, l.clipX, l.clipY, l.clipR = true, cx, cy, r
		l.modal = false
		layers = append(layers, l)
	}
	fx := &uiScene{id: "intro-fx"}
	fx.chrome = func(dc *drawCtx, ox, oy int) {
		if dark > 0 {
			dc.p.FillCircle(cx, cy, r+1, RGB{}, uint8(255*dark))
		}
		if ringA > 0 && r > 0 {
			thick := float64(c.dp(5))
			dc.p.StrokeRing(cx, cy, r+thick, thick, 0, 1, brandOrange, uint8(ringA), false)
			dc.p.StrokeRing(cx, cy, r+thick*3, thick*2, 0, 1, brandOrange, uint8(ringA*0.18), false)
		}
		if logoA > 1 {
			sz := introLogoSize(logoBase * logoScale)
			drawLogo(dc.p, Rect{int(cx) - sz/2, int(cy) - sz/2, sz, sz}, uint8(logoA))
		}
		if wordA > 1 {
			drawWordmark(c, dc, uint8(wordA))
		}
	}
	return append(layers, uiLayer{sc: fx, modal: true, name: "intro-fx"})
}

// breathScene is the logo breathing on black, with its name fading in.
func (c *sceneCtx) breathScene(b, word float64) *uiScene {
	m := c.m
	sc := &uiScene{id: "intro", opaque: true}
	reduced := c.th.ReducedMotion
	if reduced {
		b = 0.6
	}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.p.FillRect(Rect{0, 0, m.W, m.H}, RGB{})
		cx, cy := m.CX, m.CY-float64(c.dp(18))
		base := float64(c.dp(introLogoDP))
		// A warm halo that swells with each breath.
		for k := 0; k < 3; k++ {
			rad := base*(0.62+0.14*b) + float64(k)*base*0.13
			a := (34 - float64(k)*10) * (0.35 + 0.65*b)
			dc.p.FillCircle(cx, cy, rad, brandOrange, uint8(a))
		}
		sz := introLogoSize(base * (0.95 + 0.07*b))
		drawLogo(dc.p, Rect{int(cx) - sz/2, int(cy) - sz/2, sz, sz}, uint8(205+50*b))
		drawWordmark(c, dc, uint8(255*word))
	}
	return sc
}

// drawWordmark writes "SpellboundOS" under the logo, "OS" in the brand colour.
func drawWordmark(c *sceneCtx, dc *drawCtx, a uint8) {
	m, th := c.m, c.th
	name, os := "Spellbound", "OS"
	w := m.TextWidth(tsTitle, name+os)
	x := m.W/2 - w/2
	base := m.H/2 + c.dp(introLogoDP)/2 + c.dp(34)
	dc.p.TextAlpha(m, x, base, name, tsTitle, th.TextPrimary, a)
	dc.p.TextAlpha(m, x+m.TextWidth(tsTitle, name), base, os, tsTitle, brandOrange, a)
}

// ---- painting a layer inside a circle ---------------------------------------

// blitCircle copies the pixels of src that lie inside the circle (cx, cy, r)
// onto dst, on the same place, with a one-pixel soft edge.
func blitCircle(dst, src *Canvas, cx, cy, r float64) {
	if r <= 0 || dst.Width != src.Width || dst.Height != src.Height {
		return
	}
	w := dst.Width
	edge := func(x, y int, dy float64) {
		dx := float64(x) + 0.5 - cx
		cov := r + 0.5 - math.Sqrt(dx*dx+dy*dy)
		if cov <= 0 {
			return
		}
		o := (y*w + x) * 3
		if cov >= 1 {
			copy(dst.Pixels[o:o+3], src.Pixels[o:o+3])
			return
		}
		a := uint32(cov * 255)
		for k := 0; k < 3; k++ {
			dst.Pixels[o+k] = uint8((uint32(dst.Pixels[o+k])*(255-a) + uint32(src.Pixels[o+k])*a + 127) / 255)
		}
	}
	y0, y1 := max(0, int(cy-r-1)), min(dst.Height, int(cy+r+2))
	for y := y0; y < y1; y++ {
		dy := float64(y) + 0.5 - cy
		outer := (r+0.5)*(r+0.5) - dy*dy
		if outer <= 0 {
			continue
		}
		ho := math.Sqrt(outer)
		x0, x1 := max(0, int(math.Floor(cx-ho))), min(w, int(math.Ceil(cx+ho)))
		// The solid middle of the row in one copy; only the rims are blended.
		s0, s1 := x1, x1
		if inner := (r-1)*(r-1) - dy*dy; inner > 0 && r > 1 {
			hi := math.Sqrt(inner)
			s0, s1 = max(x0, int(math.Ceil(cx-hi))), min(x1, int(math.Floor(cx+hi)))
			if s1 < s0 {
				s0, s1 = x1, x1
			}
		}
		for x := x0; x < s0; x++ {
			edge(x, y, dy)
		}
		if s1 > s0 {
			o0, o1 := (y*w+s0)*3, (y*w+s1)*3
			copy(dst.Pixels[o0:o1], src.Pixels[o0:o1])
		}
		for x := max(s1, s0); x < x1; x++ {
			edge(x, y, dy)
		}
	}
}
