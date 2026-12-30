//go:build linux

package main

import (
	"fmt"
	"strings"
	"time"
)

// Central navigation controller. All navigation state lives here and nowhere
// else: the route stack, the Quick Settings / notification sheet, the pager
// page on Home, per-route scroll positions, the modal and the transition in
// flight. Methods ending in Locked expect u.mu to be held.
//
//	Root (Home)
//	├── page 0 watch face, pages 1.. information tiles   (swipe left/right)
//	├── sheet "qs"     Quick Settings, pulled down from the top
//	├── sheet "notif"  Notification centre, pulled up from the bottom
//	└── route stack    launcher, apps, settings pages
//
// Going Home never stops a workout, a media session or a navigation route:
// those live in their own services and the UI only shows them.

const (
	routeLauncher   = "launcher"
	routeSettings   = "settings"
	routeApps       = "app/" // app/workout, app/media, app/road, app/clock, app/health, app/faces, app/flashlight
	routePower      = "power"
	routePair       = "settings/pair"
	routeLanguage   = "settings/language"
	routeNotifFmt   = "detail:%d"     // sheet-internal route for one notification
	routeReplyFmt   = "reply:%d:%d"   // quick replies to action %d of a notification
	routeDictateFmt = "dictate:%d:%d" // dictating a reply to action %d of a notification

	sheetNone  = ""
	sheetQS    = "qs"
	sheetNotif = "notif"
)

type navState struct {
	stack      []string
	page       int     // pager page on Home: 0 = face, n = n-th enabled tile
	pageOff    float64 // horizontal drag offset in px while the pager moves
	sheet      string  // which sheet is open or opening
	sheetP     float64 // visual progress 0..1 (follows the finger, then animates)
	sheetOpen  bool    // logical target: true = open once released
	sheetRoute string  // route inside the notification sheet ("" = list)
	scrolls    map[string]*scroller
	transFrom  string  // route being left during a slide, "" when idle
	transP     float64 // 0..1 slide progress
	transDir   int     // +1 push (new from the right), -1 pop
	backDrag   float64 // 0..1 progress of an interactive swipe-back
	backCommit bool    // the swipe-back was released past the threshold
	dismissID  string  // card being swiped away
	dismissDX  float64 // its horizontal offset in px
}

func (n *navState) scroller(key string) *scroller {
	if n.scrolls == nil {
		n.scrolls = map[string]*scroller{}
	}
	s, ok := n.scrolls[key]
	if !ok {
		s = &scroller{}
		n.scrolls[key] = s
	}
	return s
}

// topRouteLocked is the route on top of the stack ("" = Home).
func (u *WatchUIShell) topRouteLocked() string {
	if n := len(u.navS.stack); n > 0 {
		return u.navS.stack[n-1]
	}
	return ""
}

// stopMotionLocked ends every inertial or animated movement; used before the
// state changes in a way the movement would fight with.
func (u *WatchUIShell) stopMotionLocked() {
	for _, s := range u.navS.scrolls {
		s.vel, s.gliding = 0, false
	}
}

// pushLocked opens a route above the current one with a slide transition.
func (u *WatchUIShell) pushLocked(id string, animate bool) {
	if u.topRouteLocked() == id {
		return
	}
	from := u.topRouteLocked()
	if from == "" {
		from = "home"
	}
	u.navS.stack = append(u.navS.stack, id)
	delete(u.navS.scrolls, id) // a new visit starts at the top; going back keeps the place
	u.closeSheetLocked(false)
	u.startSlideLocked(from, +1, animate)
	u.dirty = true
}

// popLocked closes the top route; false when already at Home.
func (u *WatchUIShell) popLocked(animate bool) bool {
	n := len(u.navS.stack)
	if n == 0 {
		return false
	}
	from := u.navS.stack[n-1]
	u.navS.stack = u.navS.stack[:n-1]
	u.startSlideLocked(from, -1, animate)
	u.dirty = true
	return true
}

func (u *WatchUIShell) startSlideLocked(from string, dir int, animate bool) {
	u.anim.cancel("slide")
	u.navS.transFrom, u.navS.transDir, u.navS.transP = "", 0, 1
	if !animate || u.theme.ReducedMotion {
		return
	}
	u.navS.transFrom, u.navS.transDir, u.navS.transP = from, dir, 0
	u.anim.start("slide", u.clk(), 0, 1, durScreen, easeOutCubic, func(v float64) {
		u.navS.transP = v
	}, func() { u.navS.transFrom = "" })
}

// goHomeLocked returns to the watch face without touching any service.
func (u *WatchUIShell) goHomeLocked() {
	u.closeSheetLocked(false)
	if len(u.navS.stack) > 0 {
		u.navS.stack = nil
	}
	u.navS.page, u.navS.pageOff = 0, 0
	u.navS.transFrom = ""
	u.anim.cancel("slide")
	u.anim.cancel("page")
	u.dirty = true
}

// backLocked implements the back action: modal first, then the notification
// detail, then an open sheet, then the top route, then the pager returns to the
// face. It reports whether anything was handled.
func (u *WatchUIShell) backLocked() bool {
	switch {
	case u.introBusyLocked():
		// The start and the way into the watch eat the gesture.
	case u.modal != nil:
		u.cancelModalLocked()
	case u.onboardBackLocked():
	case u.navS.sheet == sheetNotif && u.navS.sheetRoute != "":
		// From the quick replies back to the notification, from it to the list.
		var ts int64
		var idx int
		if n, _ := fmt.Sscanf(u.navS.sheetRoute, routeDictateFmt, &ts, &idx); n == 2 {
			// Leaving a dictation drops it; back to the quick replies.
			go voice.Cancel()
			u.navS.sheetRoute = fmt.Sprintf(routeReplyFmt, ts, idx)
		} else if n, _ := fmt.Sscanf(u.navS.sheetRoute, routeReplyFmt, &ts, &idx); n == 2 {
			u.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, ts)
		} else {
			u.navS.sheetRoute = ""
		}
	case u.navS.sheet != sheetNone:
		u.closeSheetLocked(true)
	case len(u.navS.stack) > 0:
		u.popLocked(true)
	case u.navS.page > 0:
		u.setPageLocked(0, true)
	default:
		return false
	}
	u.dirty = true
	return true
}

// ---- sheets ----------------------------------------------------------------

// openSheetLocked opens a sheet; animate=false jumps to fully open.
func (u *WatchUIShell) openSheetLocked(kind string, animate bool) {
	if u.navS.sheet != kind {
		u.navS.sheetRoute = ""
		delete(u.navS.scrolls, kind)
		delete(u.navS.scrolls, "notif-detail")
	}
	u.navS.sheet, u.navS.sheetOpen = kind, true
	u.animateSheetLocked(1, animate)
	u.dirty = true
}

func (u *WatchUIShell) closeSheetLocked(animate bool) {
	if u.navS.sheet == sheetNone {
		return
	}
	u.navS.sheetOpen = false
	u.animateSheetLocked(0, animate)
	u.dirty = true
}

// animateSheetLocked moves the sheet progress to target, starting from where
// the finger left it, so an interrupted gesture continues from its visual state.
func (u *WatchUIShell) animateSheetLocked(target float64, animate bool) {
	from := u.navS.sheetP
	dur := time.Duration(float64(durShade) * absF(target-from))
	if !animate {
		dur = 0
	}
	u.anim.start("sheet", u.clk(), from, target, max(dur, 0), easeOutCubic, func(v float64) {
		u.navS.sheetP = v
	}, func() {
		if u.navS.sheetP <= 0.001 && !u.navS.sheetOpen {
			u.navS.sheet, u.navS.sheetP, u.navS.sheetRoute = sheetNone, 0, ""
		}
	})
}

func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// ---- pager -----------------------------------------------------------------

// setPageLocked moves the Home pager to page with an eased slide.
func (u *WatchUIShell) setPageLocked(page int, animate bool) {
	pages := u.pageCountLocked()
	page = clampInt(page, 0, pages-1)
	u.navS.page = page
	from := u.navS.pageOff
	u.anim.start("page", u.clk(), from, 0, durScreen, easeOutCubic, func(v float64) { u.navS.pageOff = v }, nil)
	if !animate {
		u.anim.cancel("page")
		u.navS.pageOff = 0
	}
	u.dirty = true
}

// ---- legacy screen names ---------------------------------------------------

// screenNameLocked is the name reported by `ui status` and UIShellSnapshot.
// The six historic names are kept for scripts and tests.
func (u *WatchUIShell) screenNameLocked() string {
	switch {
	case u.navS.sheet == sheetQS:
		return "quick-settings"
	case u.navS.sheet == sheetNotif:
		return "alerts"
	}
	top := u.topRouteLocked()
	switch {
	case top == "":
		if u.navS.page > 0 {
			return "tiles"
		}
		return "home"
	case top == routeSettings || strings.HasPrefix(top, routeSettings+"/"):
		return "settings"
	case top == routeApps+"workout":
		return "workout"
	case top == routeApps+"media":
		return "media"
	case top == routeApps+"road":
		return "road"
	case strings.HasPrefix(top, routeApps):
		return strings.TrimPrefix(top, routeApps)
	}
	return top
}

// openNamedLocked opens a screen by its legacy name or route id; used by the
// CLI, the launcher and tests. It reports whether the name was understood.
func (u *WatchUIShell) openNamedLocked(name string, animate bool) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "home", "watchface", "":
		u.goHomeLocked()
	case "alerts", "notifications", "nostr", "notif":
		u.goHomeLocked()
		u.openSheetLocked(sheetNotif, animate)
	case "quick", "qs", "shade", "quick-settings":
		u.goHomeLocked()
		u.openSheetLocked(sheetQS, animate)
	case "workout", "media", "road", "roadstr", "nav", "clock", "health", "faces", "flashlight", "pay", "alarms", "timer", "stopwatch", "podcasts", "audiobooks":
		if name == "roadstr" || name == "nav" {
			name = "road"
		}
		u.goHomeLocked()
		u.pushLocked(routeApps+name, animate)
	case "launcher", "apps":
		u.goHomeLocked()
		u.pushLocked(routeLauncher, animate)
	case "settings", "sys":
		u.goHomeLocked()
		u.pushLocked(routeSettings, animate)
	case "power":
		u.goHomeLocked()
		u.pushLocked(routePower, animate)
	default:
		if strings.HasPrefix(name, "settings/") || strings.HasPrefix(name, routeApps) {
			u.goHomeLocked()
			u.pushLocked(name, animate)
			return true
		}
		if strings.HasPrefix(name, "tile") { // tile, tile1, tile2 ...
			u.goHomeLocked()
			n := 1
			if len(name) > 4 {
				fmt.Sscanf(name[4:], "%d", &n)
			}
			u.setPageLocked(n, false)
			return true
		}
		return false
	}
	return true
}

// ---- modal -----------------------------------------------------------------

// modalSpec is a confirmation dialog. The cancel side is always the default:
// tapping outside the dialog or pressing a hardware button cancels.
type modalSpec struct {
	title     string
	body      string
	confirm   string
	cancel    string
	danger    bool
	onConfirm func()
	onCancel  func() // also when the dialog goes away without a choice
	keepAwake bool   // the screen stays on while it is up (a pairing number)
}

// cancelModalLocked closes the dialog as declined.
func (u *WatchUIShell) cancelModalLocked() {
	if m := u.modal; m != nil && m.onCancel != nil {
		u.queueLocked(m.onCancel)
	}
	u.modal = nil
	u.dirty = true
}

func (u *WatchUIShell) showModalLocked(m *modalSpec) {
	u.modal = m
	u.dirty = true
}

// ---- Home pages ------------------------------------------------------------

// tileKinds is the order of the information tiles on Home.
var tileKinds = []string{"activity", "heart", "media", "workout", "navigation", "battery", "alarm"}

func tileEnabled(cfg OSConfig, kind string) bool {
	for _, off := range cfg.TilesOff {
		if off == kind {
			return false
		}
	}
	return true
}

// enabledTiles lists the tiles shown, in order.
func enabledTiles(cfg OSConfig) []string {
	var out []string
	for _, k := range tileKinds {
		if tileEnabled(cfg, k) {
			out = append(out, k)
		}
	}
	return out
}

// pageCountLocked is 1 (the face) plus the enabled tiles.
func (u *WatchUIShell) pageCountLocked() int { return 1 + len(enabledTiles(u.data.cfg)) }

// flashlightMaxOn bounds how long the torch screen may stay lit.
const flashlightMaxOn = 5 * time.Minute

// trackRouteLocked reacts to the flashlight screen appearing or going away:
// full brightness while it shows, the configured brightness afterwards. The
// stored configuration is never touched.
func (u *WatchUIShell) trackRouteLocked() {
	if u.rt != nil && u.rt.apps != nil {
		u.syncAppLocked()
	}
	u.syncNavMapLocked()
	u.syncWorkoutLinkLocked()
	u.syncPayLocked()
	on := u.topRouteLocked() == routeApps+"flashlight"
	if on == u.flashOn {
		return
	}
	u.flashOn = on
	if on {
		u.flashSince = u.clk()
		u.queueLocked(func() {
			if u.rt != nil && u.rt.power != nil {
				_ = u.rt.power.SetActiveBrightness(100)
			}
		})
		return
	}
	u.queueLocked(func() {
		if u.rt != nil && u.rt.store != nil {
			u.applyPowerConfig(u.rt.store.Config())
		}
	})
}
