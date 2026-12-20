//go:build linux

package main

import (
	"math"
	"strings"
	"time"
)

// First start: a splash, then a short guide that gets the owner to the phone
// app and through the pairing. Every start shows the splash; the guide comes
// only on a watch that has never finished it (OSConfig.Onboarding "pending",
// which only a brand-new configuration has).
//
// Pages: 0 welcome (and the language), 1 the app's QR code and link,
// 2 pairing, 3 done. "Later" ends the guide at once; pairing stays one tap
// away from the quick settings and first in Settings.

const (
	routeOnboard = "onboard"
	// onboardKeepLit keeps the screen lit this long after the last tap while
	// the guide is open: its pages are read, not glanced at.
	onboardKeepLit = 90 * time.Second

	onboardWelcome = 0
	onboardApp     = 1
	onboardPair    = 2
	onboardDone    = 3
	onboardPages   = 4
)

// companionAppURL is where the phone app is published; the QR code and the
// link under it point here.
var companionAppURL = "https://zapstore.dev/apps/dev.spellboundfit"

type onboardState struct {
	active   bool
	page     int
	litUntil time.Time
	qr       *qrCode
	qrFor    string
}

// onboardingPending reports whether this watch has never finished the guide.
func onboardingPending(cfg OSConfig) bool { return cfg.Onboarding == onboardingPendingValue }

// startStartupLocked shows the breathing logo (ui_intro.go), then opens the
// watch onto the guide when guide is set, else onto the face. With the screen
// not fully on (always-on face, dark) there is no intro: only the guide, which
// waits on the stack for the screen to light.
func (u *WatchUIShell) startStartupLocked(guide, splash bool) {
	then := func() {
		if guide {
			u.startOnboardingLocked()
		}
	}
	if !splash {
		then()
		return
	}
	wait := u.rt != nil && u.rt.bootWaits && !u.rt.bootDone.Load()
	u.startBootLocked(wait, then)
	if !wait {
		// Nothing to wait for (a restart of the shell, a bare UI): the logo
		// breathes a moment and opens, even if no frame moves the clock.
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
	}
}

func (u *WatchUIShell) startOnboardingLocked() {
	u.logf("info", "first-start guide open")
	u.onboard.active, u.onboard.page = true, onboardWelcome
	u.onboard.litUntil = u.now().Add(onboardKeepLit)
	u.goHomeLocked()
	u.pushLocked(routeOnboard, false)
}

// StartOnboarding opens the guide from its first page (console `ui onboarding`).
func (u *WatchUIShell) StartOnboarding() {
	u.with(func() { u.startOnboardingLocked() })
	if u.rt != nil && u.rt.power != nil {
		u.rt.power.NotifyActivity("onboarding")
	}
}

func (u *WatchUIShell) onboardGoLocked(page int) {
	w, h := u.displaySizeLocked()
	x, y := float64(w)/2, float64(h)-float64(newMetrics(w, h, u.theme.TextScale).dp(120))
	if page < u.onboard.page {
		x, y = float64(w), float64(h)/2
	}
	u.onboardTurnLocked(page, x, y)
}

// onboardTurnLocked goes to page with the page turn growing from (x, y).
func (u *WatchUIShell) onboardTurnLocked(page int, x, y float64) {
	page = clampInt(page, 0, onboardPages-1)
	if page != u.onboard.page && u.onboard.active && u.topRouteLocked() == routeOnboard {
		u.startPageTurnLocked(u.onboard.page, page, x, y)
	}
	u.onboard.page = page
	u.onboard.litUntil = u.now().Add(onboardKeepLit)
	u.dirty = true
}

// finishOnboarding closes the guide for good and goes into the watch: the
// guide closes into the logo, and the face opens from it (ui_intro.go).
func (u *WatchUIShell) finishOnboarding(how string) {
	u.logf("info", "first-start guide finished (%s)", how)
	u.setConfig(func(c *OSConfig) { c.Onboarding = onboardingDoneValue }, nil)
	u.with(func() {
		if u.intro.irisOn {
			return // already on the way in
		}
		u.startBurrowLocked(func() {
			u.onboard.active = false
			u.goHomeLocked()
		})
	})
	// Held back while the guide was open; asks only if still unanswered, and
	// only once the way in is over.
	time.AfterFunc(burrowDur+300*time.Millisecond, u.initConsoleSetup)
}

// onboardBackLocked moves one page back; false when there is nothing to go back to.
func (u *WatchUIShell) onboardBackLocked() bool {
	if !u.onboard.active || u.topRouteLocked() != routeOnboard {
		return false
	}
	if u.onboard.page > onboardWelcome && u.onboard.page != onboardDone {
		u.onboardGoLocked(u.onboard.page - 1)
	}
	return true // the first page has nowhere to go back to: stay
}

// onboardOpenLocked reports whether the guide is on the navigation stack: a
// button press may have left it for the face.
func (u *WatchUIShell) onboardOpenLocked() bool {
	if !u.onboard.active {
		return false
	}
	for _, r := range u.navS.stack {
		if r == routeOnboard {
			return true
		}
	}
	return false
}

// onboardSwipeLocked turns a page for a sideways swipe: right goes back,
// left goes on, except past the pairing page of a watch with no phone yet,
// whose way on is a button.
func (u *WatchUIShell) onboardSwipeLocked(dx int, vx float64, w int) {
	far := abs(dx) > w/4 || math.Abs(vx) > 700
	switch {
	case !far:
	case dx > 0:
		u.onboardBackLocked()
	case u.onboard.page < onboardPair,
		u.onboard.page == onboardPair && phoneKnown(u.data):
		w, h := u.displaySizeLocked()
		u.onboardTurnLocked(u.onboard.page+1, float64(w), float64(h)/2)
	}
}

// phoneKnown reports whether this watch already has a phone: one is connected
// now, or one has sent its language over an authenticated link before. The
// guide then shows the pairing as done instead of asking for it again (on
// 2026-12-20 the owner had to skip the page on a watch paired long before).
func phoneKnown(d *frameData) bool {
	return d != nil && (d.linked || d.cfg.PhoneLanguage != "")
}

// onboardPairedLocked: the pairing finished while the guide was open.
func (u *WatchUIShell) onboardPairedLocked() {
	if !u.onboardOpenLocked() {
		return
	}
	if u.topRouteLocked() == routePair {
		u.popLocked(true)
	}
	u.onboardGoLocked(onboardDone)
}

// onboardKeepLitLocked reports whether the guide keeps the screen on.
func (u *WatchUIShell) onboardKeepLitLocked(now time.Time) bool {
	return u.onboardOpenLocked() && now.Before(u.onboard.litUntil)
}

func (c *sceneCtx) onboardScene() *uiScene { return c.onboardSceneFor(c.u.onboard.page) }

// onboardLayersLocked is the guide on screen: its page, or two pages while
// one turns into the other, and the page dots above them.
func (u *WatchUIShell) onboardLayersLocked(c *sceneCtx) []uiLayer {
	in := &u.intro
	if !in.pageOn {
		return []uiLayer{{sc: c.onboardSceneFor(u.onboard.page), name: "route"}, {sc: c.onboardDotsScene(float64(u.onboard.page)), name: "dots"}}
	}
	m := c.m
	far := 0.0
	for _, pt := range [][2]float64{{0, 0}, {float64(m.W), 0}, {0, float64(m.H)}, {float64(m.W), float64(m.H)}} {
		far = math.Max(far, math.Hypot(pt[0]-in.pageX, pt[1]-in.pageY))
	}
	p := in.pageP
	under, over, r := in.pageFrom, in.pageTo, far*p
	if in.pageTo < in.pageFrom { // back: the page being left shrinks into the point
		under, over, r = in.pageTo, in.pageFrom, far*(1-p)
	}
	dots := float64(in.pageFrom) + (float64(in.pageTo)-float64(in.pageFrom))*p
	ring := &uiScene{id: "page-ring"}
	ring.chrome = func(dc *drawCtx, ox, oy int) {
		if r > 1 && r < far {
			a := 200 * math.Sin(math.Pi*p)
			dc.p.StrokeRing(in.pageX, in.pageY, r+float64(c.dp(3)), float64(c.dp(3)), 0, 1, c.th.Accent, uint8(a), false)
		}
	}
	return []uiLayer{
		{sc: c.onboardSceneFor(under), scrim: 0, name: "route-under"},
		{sc: c.onboardSceneFor(over), clip: true, clipX: in.pageX, clipY: in.pageY, clipR: r, name: "route"},
		{sc: ring, name: "page-ring"},
		{sc: c.onboardDotsScene(dots), name: "dots"},
	}
}

// onboardDotsScene draws the page dots with the current page at pos, which
// moves between two dots while a page turns. None on the last page.
func (c *sceneCtx) onboardDotsScene(pos float64) *uiScene {
	m, th := c.m, c.th
	sc := &uiScene{id: "onboard-dots"}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		n, gap, r := onboardPages-1, c.dp(16), float64(c.dp(4))
		fade := clampF(float64(onboardDone)-pos, 0, 1) // fades out towards the last page
		if fade <= 0 {
			return
		}
		cx := m.W / 2
		x0 := float64(cx - gap*(n-1)/2)
		y := float64(c.dp(30))
		for i := 0; i < n; i++ {
			dc.p.FillCircle(x0+float64(i*gap), y, r, th.TextSecondary, uint8(110*fade))
		}
		// The current page: a dot that stretches as it travels.
		at := x0 + pos*float64(gap)
		stretch := math.Sin(math.Pi*(pos-math.Floor(pos))) * float64(gap) * 0.5
		dc.p.FillRoundRect(Rect{int(at - r - stretch/2), int(y - r), int(2*r + stretch), int(2 * r)}, int(r), th.Accent, uint8(255*fade))
	}
	return sc
}

func (c *sceneCtx) onboardSceneFor(page int) *uiScene {
	u, m, th := c.u, c.m, c.th
	sc := &uiScene{id: routeOnboard, opaque: true}
	cx := m.W / 2
	wide := m.FitRect(c.dp(200), c.dp(30), c.dp(40)).W
	primaryW, primaryH := c.dp(220), c.dp(64)
	primaryY := m.H - c.dp(152)
	// A button as wide as its words need, inside the circle at its height.
	fit := func(label string, minW, y, h int) Rect {
		w := max(minW, m.TextWidth(tsLabel, label)+c.dp(56))
		w = min(w, m.FitRect(y, h, c.dp(10)).W)
		return Rect{cx - w/2, y, w, h}
	}
	primary := func(id, label string, tap func()) *uiItem {
		return &uiItem{id: id, kind: kButton, primary: true, enabled: true, label: label, small: true,
			r: fit(label, primaryW, primaryY, primaryH), tap: tap}
	}
	secondary := func(id string, icon IconID, label string, tap func()) *uiItem {
		w := c.dp(44) + m.TextWidth(tsSmall, label) + c.dp(24)
		w = clampInt(w, c.dp(120), c.dp(220))
		return &uiItem{id: id, kind: kButton, enabled: true, icon: icon, label: label, small: true,
			r: Rect{cx - w/2, m.H - c.dp(84), w, c.dp(52)}, tap: tap}
	}
	next := func(to int) func() { return func() { u.with(func() { u.onboardGoLocked(to) }) } }
	dots := func(dc *drawCtx, ox, oy int) {} // drawn by the dots layer (onboardDotsScene)
	text := func(dc *drawCtx, ox, y int, lines []string, ts TextStyle, col RGB) int {
		for _, ln := range lines {
			dc.p.TextAligned(m, Rect{ox + c.dp(20), y, m.W - c.dp(40), m.LineHeight(ts)}, ln, ts, col, AlignCenter)
			y += m.LineHeight(ts)
		}
		return y
	}

	switch page {
	case onboardWelcome:
		title := m.Wrap(tsTitle, c.t("onboard.welcome"), wide, 1)
		body := m.Wrap(tsBody, c.t("onboard.welcome.sub"), wide, 3)
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			dots(dc, ox, oy)
			sz := c.dp(84)
			drawLogo(dc.p, Rect{ox + cx - sz/2, oy + c.dp(46), sz, sz}, 255)
			y := text(dc, ox, oy+c.dp(136), title, tsTitle, th.TextPrimary)
			text(dc, ox, y+c.dp(4), body, tsBody, th.TextSecondary)
		}
		sc.items = append(sc.items,
			primary("onboard-next", c.t("onboard.next"), next(onboardApp)),
			secondary("onboard-lang", IconLanguage, languageName(nonEmpty(c.lang, "en")), func() { u.with(func() { u.pushLocked(routeLanguage, true) }) }))
	case onboardApp:
		// The title sits high, where the circle is narrow: the app's own name
		// is short in every language, and is what the store will show.
		titleY, title := c.dp(46), "SpellboundFit"
		titleW := m.FitRect(titleY, m.LineHeight(tsLabel), c.dp(12)).W
		titleTS := tsLabel
		for _, ts := range []TextStyle{tsLabel, tsBody, tsCaption} {
			titleTS = ts
			if m.TextWidth(ts, title) <= titleW {
				break
			}
		}
		title = m.Ellipsize(titleTS, title, titleW)
		link := strings.TrimPrefix(strings.TrimPrefix(companionAppURL, "https://"), "http://")
		if u.onboard.qrFor != companionAppURL {
			u.onboard.qr, _ = encodeQR(companionAppURL)
			u.onboard.qrFor = companionAppURL
		}
		qr := u.onboard.qr
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			dots(dc, ox, oy)
			dc.p.TextAligned(m, Rect{ox, oy + titleY, m.W, m.LineHeight(tsLabel)}, title, titleTS, th.TextPrimary, AlignCenter)
			box := c.dp(184)
			drawQR(dc.p, qr, Rect{ox + cx - box/2, oy + c.dp(86), box, box}, c.dp(14))
			lw := m.FitRect(c.dp(278), c.dp(24), c.dp(16)).W
			dc.p.TextAligned(m, Rect{ox + cx - lw/2, oy + c.dp(278), lw, m.LineHeight(tsSmall)},
				m.Ellipsize(tsSmall, link, lw), tsSmall, th.TextSecondary, AlignCenter)
		}
		sc.items = append(sc.items,
			&uiItem{id: "onboard-next", kind: kButton, primary: true, enabled: true, label: c.t("onboard.next"), small: true,
				r: fit(c.t("onboard.next"), c.dp(180), m.H-c.dp(132), c.dp(60)), tap: next(onboardPair)})
	case onboardPair:
		hub := u.rt.pairingHubOrNil()
		pair := func() {
			hub.Open(0)
			u.with(func() { u.onboard.litUntil = u.now().Add(onboardKeepLit); u.pushLocked(routePair, true) })
		}
		if phoneKnown(c.d) {
			// Already paired: say so, and go on; pairing another phone stays a tap away.
			title := m.Wrap(tsTitle, c.t("pair.done"), wide, 2)
			body := m.Wrap(tsBody, c.t("onboard.paired.sub"), wide, 3)
			sc.chrome = func(dc *drawCtx, ox, oy int) {
				dots(dc, ox, oy)
				sz := c.dp(44)
				cy := oy + c.dp(48) + sz/2
				dc.p.FillCircle(float64(ox+cx), float64(cy), float64(sz/2+c.dp(8)), th.Success, 60)
				dc.p.Icon(IconCheck, Rect{ox + cx - sz/2, cy - sz/2, sz, sz}, th.Success, 255, true)
				y := text(dc, ox, oy+c.dp(112), title, tsTitle, th.TextPrimary)
				text(dc, ox, y+c.dp(4), body, tsBody, th.TextSecondary)
			}
			sc.items = append(sc.items, primary("onboard-next", c.t("onboard.next"), next(onboardDone)))
			if hub != nil {
				sc.items = append(sc.items, secondary("onboard-pair-again", IconNone, c.t("pair.again"), pair))
			}
			break
		}
		title := m.Wrap(tsTitle, c.t("set.pair"), wide, 2)
		body := m.Wrap(tsBody, c.t("pair.intro"), wide, 4)
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			dots(dc, ox, oy)
			sz := c.dp(44)
			dc.p.Icon(IconCompanion, Rect{ox + cx - sz/2, oy + c.dp(48), sz, sz}, th.Accent, 255, false)
			y := text(dc, ox, oy+c.dp(102), title, tsTitle, th.TextPrimary)
			text(dc, ox, y+c.dp(4), body, tsBody, th.TextSecondary)
		}
		sc.items = append(sc.items,
			&uiItem{id: "onboard-pair", kind: kButton, primary: true, enabled: hub != nil, label: c.t("pair.start"), small: true,
				r: fit(c.t("pair.start"), primaryW, primaryY, primaryH), tap: pair},
			secondary("onboard-later", IconNone, c.t("onboard.later"), func() { u.finishOnboarding("later") }))
	default: // done
		title := m.Wrap(tsTitle, c.t("onboard.done"), wide, 1)
		body := m.Wrap(tsBody, c.t("onboard.done.sub"), wide, 3)
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			sz := c.dp(52)
			cy := oy + c.dp(58) + sz/2
			dc.p.FillCircle(float64(ox+cx), float64(cy), float64(sz/2+c.dp(10)), th.Success, 60)
			dc.p.Icon(IconCheck, Rect{ox + cx - sz/2, cy - sz/2, sz, sz}, th.Success, 255, true)
			y := text(dc, ox, oy+c.dp(136), title, tsTitle, th.TextPrimary)
			text(dc, ox, y+c.dp(4), body, tsBody, th.TextSecondary)
		}
		sc.items = append(sc.items, primary("onboard-start", c.t("onboard.start"), func() { u.finishOnboarding("start") }))
	}
	return sc
}

// pairingHubOrNil is the runtime's pairing hub, nil in a bare UI.
func (rt *osRuntime) pairingHubOrNil() *pairingHub {
	if rt == nil {
		return nil
	}
	return rt.pairing
}

// drawQR draws a code on a white rounded square with a quiet zone.
func drawQR(p *Painter, q *qrCode, box Rect, radius int) {
	p.FillRoundRect(box, radius, RGB{0xFF, 0xFF, 0xFF}, 255)
	if q == nil {
		return
	}
	quiet := 3
	mod := box.W / (q.size + 2*quiet)
	if mod < 1 {
		return
	}
	side := mod * q.size
	x0, y0 := box.X+(box.W-side)/2, box.Y+(box.H-side)/2
	black := RGB{0, 0, 0}
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if q.modules[y][x] {
				p.FillRect(Rect{x0 + x*mod, y0 + y*mod, mod, mod}, black)
			}
		}
	}
}

// logf writes a line to the system log, when there is one.
func (u *WatchUIShell) logf(level, format string, args ...any) {
	if u.rt != nil && u.rt.logs != nil {
		u.rt.logs.Log(level, "ui-shell", format, args...)
	}
}
