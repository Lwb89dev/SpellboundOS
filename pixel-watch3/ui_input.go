//go:build linux

package main

import (
	"fmt"
	"math"
	"time"

	"dev.spellboundfit/watch/watchapps"
)

// Input handling for the shell: pointer events go through the gesture arena,
// whose owner (scroll, slider, shade, pager, swipe-back, card dismiss) is
// chosen once per touch by uiSink.claim. Buttons and the crown are handled
// here as well. Everything below runs under u.mu; hardware work is queued and
// runs after the lock is released.

// edgeZoneDP is the band at the top and bottom of Home that starts the shade
// and the notification centre.
const edgeZoneDP = 96

type gestureState struct {
	item      *uiItem // what was under the finger at touch-down
	sc        *uiScene
	layer     string
	ox, oy    int
	scroll    *scroller
	lastX     int
	lastY     int
	startP    float64 // sheet progress when the pull began
	startOff  float64
	sheetKind string
	closing   bool    // the pull closes an open sheet
	dismissID string  // card being swiped away
	back      bool    // interactive swipe-back in progress
	guide     bool    // a sideways swipe on the first-start guide turns its pages
	pageStart float64 // pager offset at drag start
}

// specialTouch tracks a finger while an overlay, SpellboundFx or the console
// question owns the screen: only a tap matters there.
type specialTouch struct {
	active bool
	x0, y0 int
	woke   bool
	moved  bool
}

type specialMode int

const (
	specNone specialMode = iota
	specOverlay
	specSetup
)

func (u *WatchUIShell) specialModeLocked() specialMode {
	switch {
	case u.setup.stage != setupNone && u.rt != nil && u.rt.console != nil:
		return specSetup
	case u.overlay.active && u.overlay.kind != "call" || u.fxAnim != nil:
		return specOverlay
	}
	return specNone
}

// OnInput is the single entry point for hardware input.
func (u *WatchUIShell) OnInput(ev WatchInputEvent) {
	u.mu.Lock()
	switch ev.Kind {
	case InputTouchDown, InputTouchMove, InputTouchUp, InputTouchCancel:
		u.pointerLocked(ev)
	case InputTap:
		if !ev.Derived {
			u.virtualTapLocked(ev)
		}
	case InputSwipe:
		if !ev.Derived {
			u.virtualSwipeLocked(ev)
		}
	case InputButton:
		u.buttonLocked(ev)
	case InputCrown:
		u.crownLocked(ev)
	}
	u.dirty = true
	u.settleLocked() // may finish animations whose completion queues work
	u.trackRouteLocked()
	work := u.takePostLocked()
	u.mu.Unlock()
	for _, fn := range work {
		fn()
	}
	u.requestRender()
}

// ---- pointer ---------------------------------------------------------------

func (u *WatchUIShell) pointerLocked(ev WatchInputEvent) {
	t := ev.Mono
	if t == 0 {
		t = u.clk()
	}
	x, y := int(ev.X), int(ev.Y)
	switch ev.Kind {
	case InputTouchDown:
		u.feedDownLocked(x, y, t, ev.Woke)
	case InputTouchMove:
		u.feedMoveLocked(x, y, t)
	case InputTouchUp:
		u.feedUpLocked(x, y, t)
	case InputTouchCancel:
		u.feedCancelLocked()
	}
}

func (u *WatchUIShell) feedDownLocked(x, y int, t uiTime, woke bool) {
	if mode := u.specialModeLocked(); mode != specNone {
		u.special = specialTouch{active: true, x0: x, y0: y, woke: woke}
		return
	}
	if u.touchLocked {
		if !woke {
			u.toastLocked(tr(u.langLocked(), "touchlock.how"), false)
		}
		u.special = specialTouch{}
		return
	}
	u.refreshDataLocked()
	u.layoutLocked()
	w, h := u.displaySizeLocked()
	m := newMetrics(w, h, u.theme.TextScale)
	u.arena.slop = max(4, m.dp(gestureSlopDP))
	// A new finger settles any transition that was still running underneath it,
	// except a sheet or page the finger may be catching mid-motion.
	if u.anim.running("back") {
		u.finishBackLocked()
	}
	it, ly := u.hitLayers(x, y)
	u.gx = gestureState{item: it, lastX: x, lastY: y}
	target := ""
	if it != nil {
		target = it.id
	}
	if ly != nil {
		u.gx.sc, u.gx.layer, u.gx.ox, u.gx.oy = ly.sc, ly.name, ly.ox, ly.oy
		u.gx.scroll = ly.sc.sc
	}
	u.arena.down(x, y, t, woke, target)
	if g := u.arena.cur; g != nil && g.owner == ownNone {
		u.pressedID = target
	}
	u.dirty = true
}

func (u *WatchUIShell) feedMoveLocked(x, y int, t uiTime) {
	if u.special.active {
		if abs(x-u.special.x0)+abs(y-u.special.y0) > 24 {
			u.special.moved = true
		}
		// A notification pop-up follows a sideways drag.
		if u.special.moved && u.overlaySwipeableLocked() && abs(x-u.special.x0) > abs(y-u.special.y0) {
			u.overlay.dx = float64(x - u.special.x0)
		}
		return
	}
	u.arena.move(x, y, t)
}

func (u *WatchUIShell) feedUpLocked(x, y int, t uiTime) {
	if u.special.active {
		sp := u.special
		u.special = specialTouch{}
		if sp.moved && u.overlaySwipeableLocked() {
			w, _ := u.displaySizeLocked()
			dx, dy := x-sp.x0, y-sp.y0
			if abs(dx) > abs(dy) && abs(dx) > w/4 {
				u.swipeOverlayAwayLocked(dx)
			} else {
				u.overlay.dx = 0
			}
			return
		}
		if !sp.woke && !sp.moved {
			u.specialTapLocked(x, y)
		}
		return
	}
	u.arena.up(x, y, t)
	u.pressedID = ""
}

func (u *WatchUIShell) feedCancelLocked() {
	u.special = specialTouch{}
	u.arena.cancel()
	u.pressedID = ""
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// specialTapLocked handles a tap while an overlay or the console question is up.
func (u *WatchUIShell) specialTapLocked(x, y int) {
	switch u.specialModeLocked() {
	case specSetup:
		if action := u.planSetupTapLocked(x, y, u.now()); action != nil {
			u.queueLocked(action)
		}
	case specOverlay:
		ov := u.overlay
		if ov.kind == "incall" && u.fxAnim == nil {
			u.incomingCallTapLocked(x, y)
			return
		}
		if ov.kind == "oncall" {
			u.ongoingCallTapLocked(x, y)
			return
		}
		u.overlay.active = false
		u.fxAnim = nil
		// A tap opens the notification in full, with its actions.
		if !ov.alert.Timestamp.IsZero() && ov.kind != "call" && u.navS.sheet != sheetQS {
			u.openSheetLocked(sheetNotif, false)
			u.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, ov.alert.Timestamp.UnixNano())
		}
	}
	u.dirty = true
}

// overlaySwipeableLocked says whether the pop-up up now is a notification
// that a sideways swipe throws away.
func (u *WatchUIShell) overlaySwipeableLocked() bool {
	ov := u.overlay
	return ov.active && u.fxAnim == nil && !ov.alert.Timestamp.IsZero() && ov.kind != "incall" && ov.kind != "call"
}

// swipeOverlayAwayLocked slides the pop-up out the side it was pushed to and
// deletes the notification, as a swipe does on a card of the list.
func (u *WatchUIShell) swipeOverlayAwayLocked(dx int) {
	w, _ := u.displaySizeLocked()
	ts := u.overlay.alert.Timestamp
	dir := 1.0
	if dx < 0 {
		dir = -1
	}
	u.anim.start("overlay-away", u.clk(), u.overlay.dx, dir*float64(w), durScreen, easeOutCubic,
		func(v float64) { u.overlay.dx = v },
		func() {
			u.overlay.active, u.overlay.dx = false, 0
			u.queueLocked(func() { u.dismissAlert(ts) })
		})
	u.dirty = true
}

// incomingCallTapLocked answers or declines a ringing call through the
// phone notification's own actions.
func (u *WatchUIShell) incomingCallTapLocked(x, y int) {
	w, h := u.displaySizeLocked()
	m := newMetrics(w, h, u.theme.TextScale)
	a := u.overlay.alert
	answer, decline, viaHFP := incomingCallChoices(a)
	dr, ar := incomingCallButtons(m)
	index := -1
	switch {
	case answer >= 0 && ar.Inset(-m.dp(8)).Contains(x, y):
		index = answer
	case decline >= 0 && dr.Inset(-m.dp(8)).Contains(x, y):
		index = decline
	default:
		return
	}
	u.overlay.active = false
	lang := u.langLocked()
	rt := u.rt
	answered := index == answer
	u.queueLocked(func() {
		msg, bad := "call.answered", false
		if !answered {
			msg = "call.declined"
		}
		switch {
		case viaHFP && answered:
			// Answered through Bluetooth: the voice comes to the watch.
			if !phoneCalls.Answer() {
				msg, bad = "notif.phone.away", true
			}
			msg = map[bool]string{true: msg, false: "calls.answered.watch"}[bad]
		case viaHFP:
			if !phoneCalls.Hangup() {
				msg, bad = "notif.phone.away", true
			}
		default:
			if err := phoneAction(rt, a.PhoneID, index); err != nil {
				msg, bad = "notif.phone.away", true
			}
		}
		u.with(func() { u.toastLocked(tr(lang, msg), bad) })
	})
	u.dirty = true
}

// ---- virtual input (CLI, tests, scripts) -----------------------------------

// virtualTapLocked turns an injected tap into a touch lifecycle.
func (u *WatchUIShell) virtualTapLocked(ev WatchInputEvent) {
	t := ev.Mono
	if t == 0 {
		t = u.clk()
	}
	x, y := int(ev.X), int(ev.Y)
	u.feedDownLocked(x, y, t, ev.Woke)
	u.feedUpLocked(x, y, t+40*time.Millisecond)
}

// virtualSwipeLocked turns an injected swipe into a drag across the screen.
// Vertical swipes on Home start at the edge, where the shade and the
// notification centre live; elsewhere they start in the middle.
func (u *WatchUIShell) virtualSwipeLocked(ev WatchInputEvent) {
	t := ev.Mono
	if t == 0 {
		t = u.clk()
	}
	w, h := u.displaySizeLocked()
	m := newMetrics(w, h, u.theme.TextScale)
	x0, y0 := w/2, h/2
	dx, dy := 0, 0
	span := w * 55 / 100
	home := u.topRouteLocked() == "" && u.navS.sheet == sheetNone && u.modal == nil
	// An open sheet closes by a pull that starts outside its list: from the
	// bottom bar for Quick Settings, from the title for notifications.
	pushShade := u.navS.sheet == sheetQS && ev.Direction == "up"
	pushNotif := u.navS.sheet == sheetNotif && ev.Direction == "down"
	switch ev.Direction {
	case "left":
		dx = -span
	case "right":
		dx = span
	case "up":
		dy = -span
		if home {
			y0 = h - m.dp(edgeZoneDP)/2
		}
	case "down":
		dy = span
		if home {
			y0 = m.dp(edgeZoneDP) / 2
		}
	default:
		return
	}
	switch {
	case pushShade:
		y0 = h - m.dp(34)
	case pushNotif:
		y0 = m.dp(40)
	}
	u.feedDownLocked(x0, y0, t, ev.Woke)
	const steps = 6
	for i := 1; i <= steps; i++ {
		u.feedMoveLocked(x0+dx*i/steps, y0+dy*i/steps, t+time.Duration(i)*16*time.Millisecond)
	}
	u.feedUpLocked(x0+dx, y0+dy, t+time.Duration(steps)*16*time.Millisecond+8*time.Millisecond)
}

// ---- buttons ---------------------------------------------------------------

// Hardware buttons:
//
//	side / power  back one level; held: go Home
//	crown         Home (from anywhere else) or the app launcher (from the face);
//	              held: the exercise menu
//
// While the touch lock is on, only a held button unlocks. A press that merely
// woke the screen does nothing else. The side/power/volume recovery combos of
// the bootloader are not involved.
func (u *WatchUIShell) buttonLocked(ev WatchInputEvent) {
	if ev.Woke {
		return
	}
	if u.touchLocked {
		if ev.LongPress {
			u.touchLocked = false
			u.toastLocked(tr(u.langLocked(), "touchlock.off"), false)
		}
		return
	}
	if mode := u.specialModeLocked(); mode != specNone {
		switch mode {
		case specOverlay:
			// On a ringing call the button only silences the watch; the
			// phone keeps ringing.
			u.overlay.active = false
			u.fxAnim = nil
		case specSetup:
			// A hardware button is the way out of the question for now; it is asked
			// again at the next boot. A passphrase on screen is not discarded by it.
			if u.setup.stage == setupOffer {
				u.setup = consoleSetup{}
			}
		}
		return
	}
	u.arena.cancel()
	switch ev.Button {
	case "crown":
		switch {
		case u.modal != nil:
			u.cancelModalLocked()
		case ev.LongPress:
			u.goHomeLocked()
			u.pushLocked(routeApps+"workout", true) // held: the exercise menu
		case u.topRouteLocked() != "" || u.navS.sheet != sheetNone || u.navS.page != 0:
			u.goHomeLocked()
		default:
			u.pushLocked(routeLauncher, true) // pressed on the face: all the apps (owner, 2026-12-12)
		}
	case "side", "power":
		if ev.LongPress {
			u.cancelModalLocked()
			u.goHomeLocked()
			return
		}
		u.backLocked()
	}
}

// ---- crown -----------------------------------------------------------------

// Crown rotation only scrolls the list under it, and only when the owner
// switched the crown on in Settings (default: off; it proved far too sensitive
// on the first units). It never changes brightness, never switches screens and
// never wakes more than the power manager already does.
func (u *WatchUIShell) crownLocked(ev WatchInputEvent) {
	u.refreshDataLocked()
	mode := u.data.cfg.CrownMode
	if mode == "" || mode == crownOff || u.touchLocked || u.modal != nil || u.arena.active() {
		return
	}
	px := u.crown.feed(ev, u.clk(), mode)
	if px == 0 {
		return
	}
	u.refreshDataLocked()
	u.layoutLocked()
	for i := len(u.layers) - 1; i >= 0; i-- {
		l := u.layers[i]
		if l.sc.sc != nil && l.sc.sc.max > 0 && l.ox == 0 && l.oy == 0 {
			l.sc.sc.glideBy(px)
			u.scrollSeen = u.clk()
			return
		}
		if l.sc.app && l.ox == 0 && l.oy == 0 {
			u.sendAppLocked(watchapps.EvCrown, u.appUnits(px), 0)
			return
		}
		if l.sc.opaque {
			return
		}
	}
}

// ---- gesture sink ----------------------------------------------------------

type uiSink struct{ u *WatchUIShell }

func (s *uiSink) hasLongPress(g *gesture) bool {
	if s.u.gx.item == nil {
		return s.u.gx.sc != nil && s.u.gx.sc.app
	}
	return s.u.gx.item.long != nil && s.u.gx.item.enabled
}

func (s *uiSink) pressed(g *gesture, down bool) {
	if down {
		s.u.pressedID = g.target
	} else {
		s.u.pressedID = ""
	}
	s.u.dirty = true
}

func (s *uiSink) tap(g *gesture) {
	u := s.u
	it := u.gx.item
	switch {
	case it != nil && it.slide && it.change != nil:
		u.sliderSetLocked(it, g.x, true)
	case it != nil && it.tap != nil:
		u.queueLocked(it.tap)
	case it == nil && u.gx.sc != nil && u.gx.sc.app:
		u.sendAppLocked(watchapps.EvTap, u.appUnits(float64(g.x)), u.appUnits(float64(g.y)))
	case it == nil && u.modal != nil && u.gx.layer == "modal":
		u.cancelModalLocked() // a tap outside the dialog cancels it
	}
	u.dirty = true
}

func (s *uiSink) longPress(g *gesture) {
	if u := s.u; u.gx.item == nil && u.gx.sc != nil && u.gx.sc.app {
		u.sendAppLocked(watchapps.EvLongPress, u.appUnits(float64(g.x)), u.appUnits(float64(g.y)))
		return
	}
	if it := s.u.gx.item; it != nil && it.long != nil {
		s.u.queueLocked(it.long)
		if s.u.rt != nil && s.u.rt.haptics != nil {
			s.u.queueLocked(func() { _ = s.u.rt.haptics.Play(HapticTick, 0) })
		}
	}
}

// claim chooses the owner of a touch once it has moved beyond the slop.
func (s *uiSink) claim(g *gesture) gOwner {
	u := s.u
	if u.modal != nil || u.touchLocked {
		return ownIgnore
	}
	w, h := u.displaySizeLocked()
	m := newMetrics(w, h, u.theme.TextScale)
	dx, dy := g.dx(), g.dy()
	horizontal := abs(dx) > abs(dy)
	it := u.gx.item
	top := m.dp(edgeZoneDP)
	switch {
	case it != nil && it.slide && horizontal:
		return ownSlider
	case it != nil && it.dismiss != nil && horizontal:
		return ownDismiss
	case u.gx.sc != nil && u.gx.sc.swipeAway != nil && horizontal:
		// The whole scene is the card: it slides away under the finger.
		u.gx.item = &uiItem{id: swipeAwayID(u.gx.sc.id), dismiss: u.gx.sc.swipeAway}
		return ownDismiss
	}
	scr := u.gx.scroll
	scrollable := scr != nil && scr.max > 0
	switch u.gx.layer {
	case "qs":
		if horizontal {
			return ownNone
		}
		inList := u.gx.sc != nil && !u.gx.sc.vp.Empty() && u.gx.sc.vp.Contains(g.x0, g.y0-u.gx.oy)
		if dy < 0 && (!scrollable || !inList || scr.off >= scr.max-1) {
			return ownShade // push the shade back up
		}
		if scr != nil {
			return ownScroll
		}
		return ownNone
	case "notif":
		if horizontal {
			if dx > 0 && u.navS.sheetRoute != "" {
				return ownPage // back from the detail to the list
			}
			return ownNone
		}
		inList := u.gx.sc != nil && !u.gx.sc.vp.Empty() && u.gx.sc.vp.Contains(g.x0, g.y0-u.gx.oy)
		if dy > 0 && (!scrollable || !inList || scr.off <= 1) {
			return ownNotif // pull the centre back down
		}
		if scr != nil {
			return ownScroll
		}
		return ownNone
	case "route":
		if horizontal {
			if dx > 0 || u.topRouteLocked() == routeOnboard {
				return ownPage // swipe back; on the guide, either way turns a page
			}
			if u.gx.sc != nil && u.gx.sc.app {
				return ownApp
			}
			return ownNone
		}
		if dy > 0 && g.y0 < m.dp(56) {
			return ownShade
		}
		if u.gx.sc != nil && u.gx.sc.app {
			return ownApp
		}
		if scr != nil {
			return ownScroll
		}
		return ownNone
	case "page", "page-prev", "page-next":
		if horizontal {
			return ownPage
		}
		switch {
		case dy > 0 && g.y0 < top:
			return ownShade
		case dy < 0 && g.y0 > h-top:
			return ownNotif
		}
		return ownNone
	}
	return ownNone
}

func (s *uiSink) dragStart(g *gesture) {
	u := s.u
	u.pressedID = ""
	u.gx.lastX, u.gx.lastY = g.x0, g.y0
	switch g.owner {
	case ownScroll:
		if u.gx.scroll != nil {
			u.gx.scroll.beginDrag()
		}
	case ownShade:
		u.startSheetDragLocked(sheetQS)
	case ownNotif:
		u.startSheetDragLocked(sheetNotif)
	case ownPage:
		if u.gx.layer == "route" && u.topRouteLocked() == routeOnboard {
			u.gx.guide = true // its pages turn; swiping back must not drop the guide
		} else if u.gx.layer == "route" {
			u.gx.back = true
			u.anim.cancel("back")
			u.navS.backDrag = 0
		} else if u.gx.layer == "notif" {
			// detail -> list is handled on release
		} else {
			u.anim.cancel("page")
			u.gx.pageStart = u.navS.pageOff
		}
	case ownDismiss:
		if u.gx.item != nil {
			u.gx.dismissID = u.gx.item.id
			u.navS.dismissID, u.navS.dismissDX = u.gx.item.id, 0
		}
	}
}

// startSheetDragLocked begins pulling a sheet open (or closed, when it is
// already showing), continuing from wherever it visually is.
func (u *WatchUIShell) startSheetDragLocked(kind string) {
	u.anim.cancel("sheet")
	if u.navS.sheet != kind {
		u.navS.sheet, u.navS.sheetP, u.navS.sheetRoute = kind, 0, ""
		delete(u.navS.scrolls, kind)
		delete(u.navS.scrolls, "notif-detail")
	}
	u.gx.sheetKind = kind
	u.gx.startP = u.navS.sheetP
	u.gx.closing = u.navS.sheetOpen && u.navS.sheetP > 0.5
	u.dirty = true
}

func (s *uiSink) dragMove(g *gesture) {
	u := s.u
	w, h := u.displaySizeLocked()
	switch g.owner {
	case ownScroll:
		if sc := u.gx.scroll; sc != nil {
			sc.dragBy(float64(g.y - u.gx.lastY))
			u.scrollSeen = u.clk()
		}
	case ownApp:
		// Differences of rounded positions: the steps add up to the whole way.
		at := func(px int) float64 { return math.Round(u.appUnits(float64(px))) }
		u.sendAppLocked(watchapps.EvDrag, at(g.x)-at(u.gx.lastX), at(g.y)-at(u.gx.lastY))
	case ownSlider:
		if it := u.gx.item; it != nil {
			u.sliderSetLocked(it, g.x, false)
		}
	case ownShade:
		u.navS.sheetP = clampF(u.gx.startP+float64(g.dy())/(0.8*float64(h)), 0, 1)
	case ownNotif:
		u.navS.sheetP = clampF(u.gx.startP-float64(g.dy())/(0.8*float64(h)), 0, 1)
	case ownPage:
		switch {
		case u.gx.back:
			u.navS.backDrag = clampF(float64(g.dx())/float64(w), 0, 1)
		case u.gx.layer == "notif":
		default:
			// The pages form a ring: past the last one comes the first, so the
			// finger is never held back. Only a lone page has nothing to go to.
			off := u.gx.pageStart + float64(g.dx())
			if u.pageCountLocked() < 2 {
				off *= 0.3
			}
			u.navS.pageOff = clampF(off, -float64(w), float64(w))
		}
	case ownDismiss:
		u.navS.dismissDX = float64(g.dx())
	}
	u.gx.lastX, u.gx.lastY = g.x, g.y
	u.dirty = true
}

func (s *uiSink) dragEnd(g *gesture) {
	u := s.u
	w, h := u.displaySizeLocked()
	switch g.owner {
	case ownScroll:
		if sc := u.gx.scroll; sc != nil {
			sc.endDrag(g.vy)
			u.scrollSeen = u.clk()
		}
	case ownApp:
		u.sendAppLocked(watchapps.EvDragEnd, u.appUnits(g.vx), u.appUnits(g.vy))
	case ownSlider:
		if it := u.gx.item; it != nil {
			u.sliderSetLocked(it, g.x, true)
		}
	case ownShade, ownNotif:
		p := u.navS.sheetP
		vy := g.vy // px/s, positive = finger moving down
		if g.owner == ownNotif {
			vy = -vy
		}
		open := p > 0.45
		switch {
		case vy > 650:
			open = true
		case vy < -650:
			open = false
		}
		if open {
			u.openSheetLocked(u.gx.sheetKind, true)
		} else {
			u.closeSheetLocked(true)
		}
		_ = h
	case ownPage:
		switch {
		case u.gx.guide:
			u.gx.guide = false
			u.onboardSwipeLocked(g.dx(), g.vx, w)
		case u.gx.back:
			if u.navS.backDrag > 0.33 || g.vx > 700 {
				u.commitBackLocked()
			} else {
				u.cancelBackLocked()
			}
		case u.gx.layer == "notif":
			if g.dx() > m4(w) || g.vx > 700 {
				u.navS.sheetRoute = ""
			}
		default:
			u.finishPageLocked(g, w)
		}
	case ownDismiss:
		u.finishDismissLocked(g, w)
	}
	u.gx = gestureState{}
	u.dirty = true
}

func m4(w int) int { return w / 4 }

func (s *uiSink) cancelled(g *gesture) {
	u := s.u
	switch g.owner {
	case ownApp:
		u.sendAppLocked(watchapps.EvDragEnd, 0, 0)
	case ownScroll:
		if u.gx.scroll != nil {
			u.gx.scroll.endDrag(0)
		}
	case ownShade, ownNotif:
		if u.navS.sheetOpen {
			u.openSheetLocked(u.gx.sheetKind, true)
		} else {
			u.closeSheetLocked(true)
		}
	case ownPage:
		if u.gx.back {
			u.cancelBackLocked()
		} else {
			u.setPageLocked(u.navS.page, true)
		}
	case ownDismiss:
		u.cancelDismissLocked()
	case ownSlider:
		if it := u.gx.item; it != nil && it.change != nil {
			it.change(it.frac, true)
		}
	}
	u.gx = gestureState{}
	u.dirty = true
}

// sliderSetLocked maps a finger x to the slider value.
func (u *WatchUIShell) sliderSetLocked(it *uiItem, x int, final bool) {
	if it.change == nil || it.trackR <= it.trackL {
		return
	}
	f := clampF(float64(x-u.gx.ox-it.trackL)/float64(it.trackR-it.trackL), 0, 1)
	it.change(f, final)
}

// finishPageLocked settles the pager after a horizontal drag. The pages form a
// ring, so a swipe forward from the last page lands on the first and a swipe
// back from the first lands on the last.
func (u *WatchUIShell) finishPageLocked(g *gesture, w int) {
	off := u.navS.pageOff
	dir := 0
	switch {
	case off < -float64(w)/4 || g.vx < -650:
		dir = 1
	case off > float64(w)/4 || g.vx > 650:
		dir = -1
	}
	u.pageHint = u.clk() + 1500*time.Millisecond
	u.movePageLocked(dir, true)
}

// ringPage is the page dir steps from page on the ring of n pages (a single
// page stays where it is).
func ringPage(page, dir, n int) int {
	if n < 2 {
		return 0
	}
	return ((page+dir)%n + n) % n
}

// movePageLocked steps the pager by dir (+1 forward, -1 back, 0 stays) keeping
// what is on screen where it is, then glides the remaining offset to zero:
// the page that was showing keeps its place, the next one slides in behind it.
func (u *WatchUIShell) movePageLocked(dir int, animate bool) {
	w, _ := u.displaySizeLocked()
	n := u.pageCountLocked()
	if n < 2 {
		dir = 0
	}
	u.navS.page = ringPage(u.navS.page, dir, n)
	u.navS.pageOff += float64(dir) * float64(w)
	if !animate {
		u.navS.pageOff = 0
		u.anim.cancel("page")
		return
	}
	u.anim.start("page", u.clk(), u.navS.pageOff, 0, durScreen, easeOutCubic, func(v float64) { u.navS.pageOff = v }, nil)
}

// ---- interactive back ------------------------------------------------------

func (u *WatchUIShell) commitBackLocked() {
	u.navS.backCommit = true
	u.anim.start("back", u.clk(), u.navS.backDrag, 1, durScreen, easeOutCubic,
		func(v float64) { u.navS.backDrag = v }, func() { u.finishBackLocked() })
}

// finishBackLocked completes a committed back swipe.
func (u *WatchUIShell) finishBackLocked() {
	u.anim.cancel("back")
	if u.navS.backCommit {
		if n := len(u.navS.stack); n > 0 {
			u.navS.stack = u.navS.stack[:n-1]
		}
	}
	u.navS.backCommit, u.navS.backDrag = false, 0
	u.dirty = true
}

func (u *WatchUIShell) cancelBackLocked() {
	u.navS.backCommit = false
	u.anim.start("back", u.clk(), u.navS.backDrag, 0, durScreen, easeOutCubic,
		func(v float64) { u.navS.backDrag = v }, func() { u.navS.backDrag = 0 })
}

// ---- card dismiss ----------------------------------------------------------

// swipeAwayID names the pseudo card of a scene thrown away as a whole.
func swipeAwayID(sceneID string) string { return "swipe:" + sceneID }

func (u *WatchUIShell) finishDismissLocked(g *gesture, w int) {
	id := u.gx.dismissID
	it := u.gx.item
	away := math.Abs(u.navS.dismissDX) > float64(w)/3 || math.Abs(g.vx) > 800
	if !away || it == nil || it.dismiss == nil {
		u.cancelDismissLocked()
		return
	}
	dir := 1.0
	if u.navS.dismissDX < 0 {
		dir = -1
	}
	fn := it.dismiss
	u.anim.start("dismiss", u.clk(), u.navS.dismissDX, dir*float64(w), durScreen, easeOutCubic,
		func(v float64) { u.navS.dismissDX = v },
		func() {
			u.navS.dismissID, u.navS.dismissDX = "", 0
			u.queueLocked(fn)
		})
	_ = id
}

func (u *WatchUIShell) cancelDismissLocked() {
	u.anim.start("dismiss", u.clk(), u.navS.dismissDX, 0, durScreen, easeOutCubic,
		func(v float64) { u.navS.dismissDX = v }, func() { u.navS.dismissID = "" })
}

// ---- actions used by screens ----------------------------------------------

// backAction is the handler of every on-screen back control.
func (u *WatchUIShell) backAction() {
	u.with(func() { u.backLocked() })
}

// doPower restarts or powers the watch off, after the owner confirmed it.
func (u *WatchUIShell) doPower(off bool) {
	if u.rt == nil || u.rt.powerCtl == nil {
		u.with(func() { u.toastLocked(tr(u.langLocked(), "power.unavailable"), true) })
		return
	}
	go func() { _ = u.rt.powerCtl(off) }()
}
