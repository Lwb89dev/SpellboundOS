//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// WatchScreen identifies the active circular watch UI view.
type WatchScreen int

const (
	ScreenHome WatchScreen = iota
	ScreenAlerts
	ScreenWorkout
	ScreenMedia
	ScreenRoad
	ScreenSettings
	screenCount
)

func (s WatchScreen) String() string {
	switch s {
	case ScreenHome:
		return "home"
	case ScreenAlerts:
		return "alerts"
	case ScreenWorkout:
		return "workout"
	case ScreenMedia:
		return "media"
	case ScreenRoad:
		return "road"
	case ScreenSettings:
		return "settings"
	default:
		return "home"
	}
}

func parseWatchScreen(name string) (WatchScreen, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "home", "watchface":
		return ScreenHome, nil
	case "alerts", "notifications", "nostr":
		return ScreenAlerts, nil
	case "workout":
		return ScreenWorkout, nil
	case "media":
		return ScreenMedia, nil
	case "road", "roadstr", "nav":
		return ScreenRoad, nil
	case "settings", "sys":
		return ScreenSettings, nil
	default:
		return ScreenHome, fmt.Errorf("unknown screen %q (use home|alerts|workout|media|road|settings)", name)
	}
}

// NavBanner holds active turn-by-turn navigation pushed by the paired phone.
type NavBanner struct {
	Active         bool   `json:"active"`
	Maneuver       string `json:"maneuver,omitempty"`
	RoundaboutExit uint8  `json:"roundabout_exit,omitempty"`
	DistanceM      uint32 `json:"distance_m,omitempty"`
	ETAMin         uint16 `json:"eta_min,omitempty"`
	Street         string `json:"street,omitempty"`
	NextStreet     string `json:"next_street,omitempty"`
}

// RoadSummary is a compact verified Roadstr report item for the watch screen.
type RoadSummary struct {
	ReportID  string `json:"report_id,omitempty"`
	Category  string `json:"category"`
	Geohash   string `json:"geohash,omitempty"`
	Score     int    `json:"score"`
	Remaining string `json:"remaining,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// CallBanner holds active phone call state forwarded over the companion link.
type CallBanner struct {
	State  string `json:"state"` // idle, ringing, active
	Caller string `json:"caller,omitempty"`
	Number string `json:"number,omitempty"`
}

type uiOverlay struct {
	active    bool
	kind      string // zap, like, comment, generic, call (CallBanner), incall (a ringing phone call)
	title     string
	subtitle  string
	sats      uint64
	expiresAt time.Time
	// alert is the notification shown (its app, sender and whole body); a
	// zero timestamp means a call banner, which is no notification.
	alert CachedAlert
	// dx is how far the finger has dragged the pop-up sideways.
	dx float64
}

// overlayTTLFor keeps a pop-up long enough to read: the base time plus about
// a second for every 25 characters, up to 15 s.
func overlayTTLFor(base time.Duration, a CachedAlert) time.Duration {
	extra := time.Duration(len([]rune(a.Summary))/25) * time.Second
	return min(base+extra, 15*time.Second)
}

// incomingCallTTL is how long a ringing call stays up when the phone never
// says it stopped.
const incomingCallTTL = 60 * time.Second

// AlertChanged is called when the phone grew (more) or removed a notification:
// a pop-up showing it follows.
func (u *WatchUIShell) AlertChanged(phoneID uint32, removed bool) {
	u.mu.Lock()
	ov := &u.overlay
	if ov.active && ov.alert.PhoneID == phoneID && phoneID != 0 {
		if removed {
			ov.active = false
		} else if u.rt != nil && u.rt.store != nil {
			if a, ok := u.rt.store.AlertByPhoneID(phoneID); ok {
				ov.alert = a
				if ov.kind != "incall" {
					ov.expiresAt = u.now().Add(overlayTTLFor(u.overlayTTL, a))
				}
			}
		}
	}
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
}

// refreshAlert puts the new content of a notification in its pop-up, if that is
// what the screen shows, without keeping it there any longer.
func (u *WatchUIShell) refreshAlert(a CachedAlert) {
	if a.Category == "call" {
		phoneCalls.noteCaller(a.Author) // the name came after the number
	}
	u.mu.Lock()
	if ov := &u.overlay; ov.active && a.PhoneID != 0 && ov.alert.PhoneID == a.PhoneID {
		ov.alert = a
	}
	u.dirty = true
	u.mu.Unlock()
	u.requestRender()
}

// IncomingCallRinging says whether a phone call is ringing on the screen (the
// haptics repeat the call pattern meanwhile).
func (u *WatchUIShell) IncomingCallRinging() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.overlay.active && u.overlay.kind == "incall" && u.now().Before(u.overlay.expiresAt)
}

// UIShellSnapshot summarizes the compositor state for CLI/IPC telemetry.
type UIShellSnapshot struct {
	Screen        string `json:"screen"`
	ScrollIndex   int    `json:"scroll_index"`
	OverlayActive bool   `json:"overlay_active"`
	OverlayKind   string `json:"overlay_kind,omitempty"`
	FxActive      bool   `json:"fx_active,omitempty"`
	FxKind        string `json:"fx_kind,omitempty"`
	Toast         string `json:"toast,omitempty"`
	NavActive     bool   `json:"nav_active"`
	RoadCount     int    `json:"road_count"`
	CallState     string `json:"call_state,omitempty"`
	ConsoleSetup  bool   `json:"console_setup,omitempty"`

	Route        string `json:"route,omitempty"` // top of the route stack ("" = Home)
	Sheet        string `json:"sheet,omitempty"` // qs | notif | ""
	Page         int    `json:"page"`            // Home pager page (0 = watch face)
	Pages        int    `json:"pages"`
	ScrollOffset int    `json:"scroll_offset"` // px, of the foremost scrollable screen
	Modal        bool   `json:"modal,omitempty"`
	TouchLocked  bool   `json:"touch_locked,omitempty"`
	Accent       string `json:"accent,omitempty"`
	Animating    bool   `json:"animating,omitempty"`
}

// WatchUIShell is the watch's user interface: it owns navigation, gestures,
// Quick Settings, the notification centre and the screens, and paints them on
// the circular display. Hardware input arrives through OnInput; everything else
// the shell shows is read from the services each frame.
//
// Locking: mu guards all UI state. Layout runs under mu and only reads memory.
// Painting runs outside mu (under the display lock) on immutable data. Code
// that talks to hardware or storage (tap handlers, toggles) runs after mu is
// released.
type WatchUIShell struct {
	mu     sync.Mutex
	rt     *osRuntime
	now    func() time.Time // wall clock (time-zone adjusted by localNow)
	clock  func() uiTime    // monotonic UI clock; tests replace it
	async  atomic.Bool      // Run is active: frames are coalesced and animated by it (read outside mu by collect)
	manual bool             // tests: animations only move on stepFrame

	// Legacy-compatible state.
	overlay      uiOverlay
	overlayTTL   time.Duration
	toastText    string
	toastUntil   time.Time
	toastDanger  bool
	nav          NavBanner
	navMap       navMapState
	phoneWorkout phoneWorkoutState
	roadReports  []RoadSummary
	call         CallBanner
	dirty        bool
	face         *WatchFace
	fxAnim       *FxEffect
	fxStarted    time.Time
	fxDuration   time.Duration
	fxSurface    *fxSurface
	fxWakeCh     chan struct{}
	setup        consoleSetup

	// Design system and navigation.
	theme         Theme
	themeSig      themeSig
	gridWarm      atomic.Uint32 // counts the themes whose icons were prepared
	themeOK       bool
	data          *frameData
	layers        []uiLayer
	navS          navState
	anim          animator
	arena         *gestureArena
	modal         *modalSpec
	app           *runningApp // the installed app on screen, or the last one
	appDark       bool        // the display is off
	qs            qsState
	mixes         map[string]*mixState
	touchLocked   bool
	onboard       onboardState
	intro         introState // the start, the way into the watch, page turns (ui_intro.go)
	realDisp      bool       // frames reach a panel; set by the frame loop
	pressedID     string
	post          []func() // work to run after mu is released
	gx            gestureState
	crown         crownNorm
	flashOn       bool // the flashlight screen is showing: keep the display lit
	payOn         bool // the Pay screen is up (ui_pay.go)
	flashSince    uiTime
	hapticDrag    int    // vibration strength under the finger, 0 when not dragging
	previewAccent string // accent shown while the hue slider is dragged
	previewUntil  uiTime
	special       specialTouch
	lastStep      uiTime
	scrollSeen    uiTime // last time a list moved (scroll indicator fade)
	pageHint      uiTime // page dots stay visible until then
	hrNowSeq      uint64 // last "measure now" result the screen has reacted to
	lastScreen    PowerState

	// Rendering.
	renderMu   sync.Mutex
	perf       uiPerf
	boost      *cpuBooster
	renderCh   chan struct{}
	scratch    *Canvas
	powerMu    sync.Mutex // guards the three fields below; collect runs outside mu
	powerCache PowerSnapshot
	powerAt    uiTime
	powerOK    bool
	lastMinute string
}

func newWatchUIShell(rt *osRuntime) *WatchUIShell {
	u := &WatchUIShell{
		rt:         rt,
		now:        time.Now,
		clock:      monoNow,
		overlayTTL: 5 * time.Second,
		call:       CallBanner{State: "idle"},
		dirty:      true,
		face:       loadWatchFace(rt.store),
		fxWakeCh:   make(chan struct{}, 1),
		renderCh:   make(chan struct{}, 1),
		mixes:      map[string]*mixState{},
		boost:      newCPUBooster(""), // the OS wires the real cpufreq directory in
	}
	u.arena = newGestureArena(&uiSink{u}, 10)
	u.data = u.collect(nil, true)
	u.theme = u.themeFor(u.data.cfg)
	u.anim.reduced = u.theme.ReducedMotion
	return u
}

func (u *WatchUIShell) clk() uiTime { return u.clock() }

// with runs fn under the lock and schedules a repaint. Tap handlers use it to
// change UI state after they did their hardware work.
func (u *WatchUIShell) with(fn func()) {
	u.mu.Lock()
	fn()
	u.dirty = true
	u.settleLocked()
	u.trackRouteLocked()
	work := u.takePostLocked()
	u.mu.Unlock()
	for _, fn := range work {
		fn()
	}
	u.requestRender()
}

// queueLocked defers fn until the lock is released (hardware work found while
// the lock is held, e.g. in a drag callback).
func (u *WatchUIShell) queueLocked(fn func()) { u.post = append(u.post, fn) }

func (u *WatchUIShell) takePostLocked() []func() {
	p := u.post
	u.post = nil
	return p
}

// requestRender asks for a frame: coalesced onto the frame loop when it is
// running, rendered at once otherwise (CLI, tests).
func (u *WatchUIShell) requestRender() {
	u.mu.Lock()
	async := u.async.Load()
	u.mu.Unlock()
	if !async {
		_ = u.Render()
		return
	}
	select {
	case u.renderCh <- struct{}{}:
	default:
	}
}

func (u *WatchUIShell) SetScreen(screen WatchScreen) error {
	u.mu.Lock()
	u.overlay.active = false
	u.fxAnim = nil
	u.openNamedLocked(screen.String(), false)
	u.settleLocked()
	u.trackRouteLocked()
	work := u.takePostLocked()
	u.mu.Unlock()
	for _, fn := range work {
		fn()
	}
	return u.Render()
}

// SetNavigation opens a screen by any name `ui screen` accepts.
func (u *WatchUIShell) SetNavigation(name string) error {
	u.mu.Lock()
	ok := u.openNamedLocked(name, false)
	u.settleLocked()
	u.trackRouteLocked()
	work := u.takePostLocked()
	u.mu.Unlock()
	for _, fn := range work {
		fn()
	}
	if !ok {
		return fmt.Errorf("unknown screen %q", name)
	}
	return u.Render()
}

func (u *WatchUIShell) SetNav(nav NavBanner) {
	u.mu.Lock()
	was := u.nav.Active
	u.nav = nav
	if nav.Active && !was && u.topRouteLocked() != routeApps+"road" {
		u.openNamedLocked("road", false)
		u.settleLocked()
	}
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
}

func (u *WatchUIShell) SetRoadReports(reports []RoadSummary) {
	u.mu.Lock()
	u.roadReports = append([]RoadSummary(nil), reports...)
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
}

func (u *WatchUIShell) SetCall(call CallBanner) {
	u.mu.Lock()
	u.call = call
	if call.State == "ringing" || call.State == "active" {
		u.fxAnim = nil
		u.overlay = uiOverlay{
			active:    true,
			kind:      "call",
			title:     strings.ToUpper(call.State),
			subtitle:  nonEmpty(call.Caller, call.Number, "CALLER"),
			expiresAt: u.now().Add(30 * time.Second),
		}
	} else if u.overlay.active && u.overlay.kind == "call" {
		u.overlay.active = false
	}
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
}

func (u *WatchUIShell) ShowNotificationOverlay(alert CachedAlert) {
	if alert.Category == "call" {
		phoneCalls.noteCaller(alert.Author) // Bluetooth alone mostly gives the number
	}
	cfg := defaultOSConfig()
	if u.rt != nil && u.rt.store != nil {
		cfg = u.rt.store.Config()
	}
	if cfg.DoNotDisturb && alert.Category != "health" {
		return // stored by the router, shown in the notification centre, never popped up
	}
	lowBat := false
	if u.rt != nil && u.rt.power != nil {
		lowBat = u.rt.power.Snapshot().Battery.Low()
	}
	w, h := defaultWatchSize, defaultWatchSize
	if u.rt != nil && u.rt.display != nil {
		info := u.rt.display.Info()
		if info.Width > 0 && info.Height > 0 {
			w, h = info.Width, info.Height
		}
	}

	u.mu.Lock()
	now := u.now()
	title := alert.BadgeText()
	if alert.Category == "zap" && cfg.FxHideZapAmount {
		title = "ZAP"
	}
	sub := nonEmpty(alert.Author, alert.Summary, alert.Source)
	var fx *FxEffect
	var fxDur time.Duration
	if !cfg.FxDisabled {
		switch alert.Category {
		case "zap", "like", "comment", "mention":
			client := nonEmpty(alert.SourceClient, alert.Source, "Nostr")
			fx = NewFxEffect(FxOptions{
				Kind:               FxKind(alert.Category),
				Client:             client,
				Author:             alert.Author,
				Summary:            alert.Summary,
				AmountSats:         alert.Sats,
				VerificationStatus: alert.VerificationStatus,
				Width:              w,
				Height:             h,
				ReducedMotion:      cfg.FxReducedMotion || cfg.UIReducedMotion,
				NoFlash:            cfg.FxNoFlash,
				DisableSatsScaling: cfg.FxDisableSatsScaling,
				HideZapAmount:      cfg.FxHideZapAmount,
				LowBattery:         lowBat || cfg.BatterySaver,
			})
			fxDur = fx.Duration()
		}
	}
	u.fxAnim = fx
	u.fxStarted = now
	u.fxDuration = fxDur
	kind, ttl := alert.Category, overlayTTLFor(u.overlayTTL, alert)
	if kind == "call" {
		kind, ttl = "incall", incomingCallTTL
	}
	u.overlay = uiOverlay{
		active:    true,
		kind:      kind,
		title:     title,
		subtitle:  sub,
		sats:      alert.Sats,
		expiresAt: now.Add(fxDur + ttl),
		alert:     alert,
	}
	u.dirty = true
	wakeCh := u.fxWakeCh
	u.mu.Unlock()
	if fx != nil && wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	_ = u.Render()
}

func (u *WatchUIShell) localNow() time.Time {
	now := u.now()
	if u.rt != nil && u.rt.clock != nil {
		return u.rt.clock.LocalTime(now)
	}
	return now
}

// HandleBusEvent reacts to OS events. Input does not come through here any
// more: OnInput is subscribed to the input manager directly.
func (u *WatchUIShell) HandleBusEvent(ev OSEvent) {
	switch ev.Topic {
	case "input":
		return
	case "clock":
		if ev.Type == "synced" {
			u.requestDirty()
		}
	case "media":
		if ev.Type == "state" {
			u.requestDirty()
		}
	case "notification":
		if ev.Type == "dismiss" {
			return
		}
		if quietUpdate(ev) {
			u.refreshAlert(alertFromNotificationEvent(ev))
			return
		}
		u.ShowNotificationOverlay(alertFromNotificationEvent(ev))
		u.requestDirty()
	case "nav":
		if ev.Type == "clear" {
			u.SetNav(NavBanner{Active: false})
			return
		}
		nav := NavBanner{Active: true}
		if v, ok := ev.Payload["maneuver"].(string); ok {
			nav.Maneuver = v
		}
		if v, ok := ev.Payload["street"].(string); ok {
			nav.Street = v
		}
		if v, ok := ev.Payload["next_street"].(string); ok {
			nav.NextStreet = v
		}
		nav.DistanceM = uint32FromAny(ev.Payload["distance_m"])
		nav.ETAMin = uint16(uint32FromAny(ev.Payload["eta_min"]))
		nav.RoundaboutExit, _ = ev.Payload["roundabout_exit"].(uint8)
		u.SetNav(nav)
	case "call":
		cb := CallBanner{State: ev.Type}
		if v, ok := ev.Payload["caller"].(string); ok {
			cb.Caller = v
		}
		if v, ok := ev.Payload["number"].(string); ok {
			cb.Number = v
		}
		u.SetCall(cb)
	}
}

func (u *WatchUIShell) requestDirty() {
	u.mu.Lock()
	u.dirty = true
	u.mu.Unlock()
	u.requestRender()
}

func (u *WatchUIShell) Snapshot() UIShellSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	toast := ""
	if u.toastText != "" && u.now().Before(u.toastUntil) {
		toast = u.toastText
	}
	fxKind := ""
	if u.fxAnim != nil {
		fxKind = string(u.fxAnim.opts.Kind)
	}
	scrollOff := 0
	for _, l := range u.layers {
		if l.sc != nil && l.sc.sc != nil {
			scrollOff = int(l.sc.sc.off)
		}
	}
	pages := 1
	if u.data != nil {
		pages = u.pageCountLocked()
	}
	return UIShellSnapshot{
		Screen:        u.screenNameLocked(),
		ScrollIndex:   scrollOff,
		OverlayActive: u.overlay.active,
		OverlayKind:   u.overlay.kind,
		FxActive:      u.fxAnim != nil,
		FxKind:        fxKind,
		Toast:         toast,
		NavActive:     u.nav.Active,
		RoadCount:     len(u.roadReports),
		CallState:     u.call.State,
		ConsoleSetup:  u.setup.stage != setupNone,
		Route:         u.topRouteLocked(),
		Sheet:         u.navS.sheet,
		Page:          u.navS.page,
		Pages:         pages,
		ScrollOffset:  scrollOff,
		Modal:         u.modal != nil,
		TouchLocked:   u.touchLocked,
		Accent:        u.theme.AccentHex,
		Animating:     u.anim.active(),
	}
}

func (u *WatchUIShell) setToast(text string) {
	u.mu.Lock()
	u.toastLocked(text, false)
	u.mu.Unlock()
}

// ---- data ------------------------------------------------------------------

const powerCacheTTL = time.Second

// collect gathers everything a frame reads. With full set it also reads the
// battery from sysfs (cached for a second while frames run back to back); the
// cheap form reuses the last power reading, so it is safe under the UI lock.
func (u *WatchUIShell) collect(prev *frameData, full bool) *frameData {
	fd := &frameData{}
	if prev != nil {
		*fd = *prev
	}
	fd.cfg = defaultOSConfig()
	fd.now = u.localNow()
	rt := u.rt
	if rt == nil {
		return fd
	}
	if rt.store != nil {
		fd.cfg = rt.store.Config()
		fd.alerts = rt.store.Alerts()
	}
	if rt.sensors != nil {
		fd.sensors = rt.sensors.Snapshot()
	}
	if rt.media != nil {
		fd.media = rt.media.Status()
	}
	fd.workout = nil
	if rt.workouts != nil {
		fd.workout = rt.workouts.activeSummary()
	}
	if rt.outbox != nil {
		fd.queued = len(rt.outbox.List())
	}
	fd.linked = rt.companionLinked(2 * time.Minute)
	if rt.power != nil {
		now := u.clk()
		u.powerMu.Lock()
		if full && (!u.powerOK || now-u.powerAt >= powerCacheTTL || !u.async.Load()) {
			u.powerCache, u.powerAt, u.powerOK = rt.power.Snapshot(), now, true
		}
		fd.power = u.powerCache
		u.powerMu.Unlock()
		fd.power.State = rt.power.State()
		fd.aod = fd.power.State == PowerDim
	}
	return fd
}

// refreshDataLocked renews the in-memory parts of the frame data.
func (u *WatchUIShell) refreshDataLocked() {
	u.data = u.collect(u.data, false)
	u.data.nav, u.data.navMap = u.nav, u.navMapLocked()
	u.data.roads = u.roadReports
	u.data.hasFace = u.face != nil
	u.data.cfg.Language = effectiveLanguage(u.data.cfg.Language)
	setTextLanguage(u.data.cfg.Language)
}

func effectiveLanguage(l string) string {
	if validLanguage(l) {
		return l
	}
	return defaultLanguage
}

// ---- frame loop -------------------------------------------------------------

// stepFrame advances animations, scrolling and the long-press timer to now and
// reports whether anything is still moving. Run calls it every frame; tests
// drive it by hand.
func (u *WatchUIShell) stepFrameLocked(now uiTime) (moving bool) {
	dt := 0.0
	if u.lastStep != 0 && now > u.lastStep {
		dt = (now - u.lastStep).Seconds()
	}
	dt = min(dt, 0.05)
	u.lastStep = now
	if u.anim.step(now) {
		moving = true
	}
	for _, s := range u.navS.scrolls {
		s.calm = u.theme.ReducedMotion
		if s.step(dt) || s.moving() {
			moving = true
			u.scrollSeen = now
		}
	}
	if u.arena != nil {
		u.arena.tick(now)
		if u.arena.active() {
			moving = true
		}
	}
	if u.fxAnim != nil {
		moving = true
	}
	if u.stepIntroLocked(now, u.realDisp) {
		moving = true
	}
	return moving
}

// settleLocked jumps every movement to its end: used outside the frame loop so
// that a navigation call leaves the UI in its final state.
func (u *WatchUIShell) settleLocked() {
	if u.async.Load() || u.manual {
		return
	}
	u.anim.finishAll()
	for _, s := range u.navS.scrolls {
		if s.dragging {
			continue
		}
		switch {
		case s.gliding:
			s.off = s.target
		case math.Abs(s.vel) > scrollStopSpeed:
			s.off += s.vel / scrollFriction // where the fling would have come to rest
		}
		s.vel, s.gliding, s.spring = 0, false, 0
		s.off = clampF(s.off, 0, s.max)
	}
	u.navS.transFrom = ""
	u.navS.pageOff = 0
	if u.navS.sheet != sheetNone && !u.navS.sheetOpen {
		u.navS.sheet, u.navS.sheetP, u.navS.sheetRoute = sheetNone, 0, ""
	} else if u.navS.sheet != sheetNone {
		u.navS.sheetP = 1
	}
}

// screenIsOff says whether the panel is dark (nothing should be drawn).
func (u *WatchUIShell) screenIsOff() bool {
	if u.rt == nil || u.rt.power == nil {
		return false
	}
	st := u.rt.power.State()
	return st == PowerOff || st == PowerSuspended
}

// screenWentOffLocked reconciles transient UI state when the display goes
// dark: a finger in flight is cancelled, animations end where they were going,
// a confirmation or the touch lock does not outlive the screen.
func (u *WatchUIShell) screenWentOffLocked() {
	if u.arena != nil {
		u.arena.cancel()
	}
	u.gx = gestureState{}
	u.special = specialTouch{}
	u.anim.finishAll()
	for _, s := range u.navS.scrolls {
		s.dragging, s.gliding, s.vel = false, false, 0
		s.off = clampF(s.off, 0, s.max)
	}
	u.navS.pageOff = 0
	u.navS.transFrom = ""
	u.cancelModalLocked()
	u.touchLocked = false
	u.appDark = true
	u.qs.brightDrag = false
	for r := u.topRouteLocked(); r == routeApps+"flashlight" || r == routeApps+"pay"; r = u.topRouteLocked() {
		u.popLocked(false)
	}
	u.trackRouteLocked()
	if u.navS.sheet != sheetNone {
		u.navS.sheet, u.navS.sheetP, u.navS.sheetOpen, u.navS.sheetRoute = sheetNone, 0, false, ""
	}
	u.dirty = true
}

// uiFramePeriod is one frame of a 60 Hz panel.
const uiFramePeriod = 16667 * time.Microsecond

func (u *WatchUIShell) Run(ctx context.Context) error {
	if u.rt != nil && u.rt.logs != nil {
		u.rt.logs.Log("info", "ui-shell", "circular OLED watch shell ready")
	}
	guide := false
	if u.rt != nil && u.rt.store != nil && userdataMounted {
		// Without userdata the configuration is the default one: it would
		// say "pending" on every start, so the guide waits for real storage.
		guide = onboardingPending(u.rt.store.Config())
	}
	if !guide {
		u.initConsoleSetup() // on a new watch the console question follows the guide
	}
	splash := u.rt == nil || u.rt.power == nil || u.rt.power.State() == PowerActive
	u.mu.Lock()
	u.startStartupLocked(guide, splash)
	u.mu.Unlock()
	if splash && u.rt != nil && u.rt.power != nil && u.rt.bootWaits {
		// The screen stays on while the logo breathes: the bring-up takes
		// longer than the screen timeout, and the display driver arrives late.
		go func() {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				u.mu.Lock()
				busy := u.introBusyLocked()
				u.mu.Unlock()
				if !busy {
					return
				}
				u.rt.power.NotifyActivity("boot")
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	u.async.Store(true)
	defer u.async.Store(false)
	if u.rt != nil && u.rt.apps != nil {
		go func() { _, _ = u.rt.apps.registry() }() // so the launcher knows them when it opens
	}
	_ = u.Render()
	u.mu.Lock()
	u.warmGridLocked(u.theme)
	u.mu.Unlock()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	lastFitness := ""
	var lastLive hrLiveView
	wasOff := false
	reset := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-u.fxWakeCh:
			reset(16 * time.Millisecond)
		case <-u.renderCh:
			reset(0)
		case <-timer.C:
			frameStart := time.Now()
			if u.screenIsOff() {
				// Dark panel: no rendering, no animation timers, one cheap poll per second.
				u.boost.release()
				if !wasOff {
					wasOff = true
					u.mu.Lock()
					u.screenWentOffLocked()
					u.mu.Unlock()
				}
				timer.Reset(time.Second)
				continue
			}
			if wasOff {
				wasOff = false
				u.mu.Lock()
				u.dirty = true
				u.appDark = false
				u.lastStep = 0
				u.mu.Unlock()
			}
			wall := u.now()
			localNow := u.localNow()
			minuteKey := localNow.Format("2006-01-02 15:04")
			fitness := ""
			if u.rt != nil && u.rt.sensors != nil {
				fitness = watchFitnessLabel(u.rt.sensors.Snapshot())
			}
			hv := hrNowSnapshot(bootTime())
			hrBusy := hv.Phase == hrNowWaiting || hv.Phase == hrNowSearching || hv.Phase == hrNowMeasuring
			realDisp := u.realDisplay()
			u.mu.Lock()
			u.realDisp = realDisp
			if hv.Seq != u.hrNowSeq {
				u.hrNowSeq = hv.Seq
				u.dirty = true
				// Only a result that has just come in is announced: one that
				// finished while the screen was dark is old news by now.
				if hv.Phase == hrNowDone && bootTime().Sub(hv.DoneAt) < 15*time.Second {
					u.toastLocked(hrNowText(u.langLocked(), hv), hv.Outcome != hrNowOK)
				}
			}
			keepLit := u.setupTickLocked(wall) || u.onboardKeepLitLocked(wall)
			if u.overlay.active && !u.overlay.expiresAt.IsZero() && !wall.Before(u.overlay.expiresAt) {
				u.overlay.active = false
				u.fxAnim = nil
				u.dirty = true
			}
			if u.fxAnim != nil && wall.Sub(u.fxStarted) >= u.fxDuration {
				u.fxAnim = nil
				u.dirty = true
			}
			u.trackRouteLocked()
			if u.flashOn && u.clk()-u.flashSince > flashlightMaxOn {
				u.popLocked(false) // never leave the screen at full brightness for good
				u.toastLocked(tr(u.langLocked(), "flashlight.timeout"), false)
				u.trackRouteLocked()
			}
			flash := u.flashOn
			appLit := u.appLitLocked()
			mapLit := u.navMapLitLocked()
			paying := u.payLitLocked()
			moving := u.stepFrameLocked(u.clk())
			onFace := u.topRouteLocked() == "" && u.navS.sheet == sheetNone
			clockChanged := minuteKey != u.lastMinute
			// The always-on face shows no complications: a heart-rate tick must not wake the GPU.
			fitnessChanged := onFace && !u.data.aod && fitness != lastFitness
			workoutLive := u.topRouteLocked() == routeApps+"workout"
			hinted := u.pageHint > u.clk()
			// A heart on screen beats with a running measurement.
			live := hrLiveSnapshot()
			liveChanged := live.Active != lastLive.Active || live.Found != lastLive.Found
			lastLive = live
			beating := heartIsBeating(time.Now()) && (live.Active || hrBusy) && !u.screenIsOff()
			// A dictation shows the voice level and the words as they come;
			// a call in progress counts its seconds.
			dictating := voice.Busy()
			onCall := u.overlay.active && u.overlay.kind == "oncall"
			awakeModal := u.modal != nil && u.modal.keepAwake
			// A ringing call keeps the screen lit and the watch awake until it is
			// answered, declined or gives up (incomingCallTTL): asleep, it would
			// neither buzz again nor show its two buttons.
			ringing := u.overlay.active && u.overlay.kind == "incall" && wall.Before(u.overlay.expiresAt)
			render := u.dirty || moving || clockChanged || fitnessChanged || workoutLive || hinted || hrBusy || beating || liveChanged || dictating || onCall || paying
			work := u.takePostLocked() // long presses and finished animations queue hardware work
			u.mu.Unlock()
			for _, fn := range work {
				fn()
			}
			if keepLit && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("setup") // a passphrase must stay readable while it is copied down
			}
			if flash && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("flashlight") // the torch screen is the point: it must not dim
			}
			if appLit && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("app")
			}
			if paying && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("pay") // the card must answer until the window closes
			}
			if mapLit && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("nav-map") // long enough for the phone's map to arrive and be read
			}
			// Also for the automatic window, as long as its heart is being looked at.
			if (hrBusy || beating) && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("hr-measure") // the wearer watches and keeps still
			}
			if (dictating || callOnWatch() || awakeModal) && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("voice") // speaking to the watch: the screen stays on
			}
			if ringing && u.rt != nil && u.rt.power != nil {
				u.rt.power.NotifyActivity("call")
			}
			if render {
				u.lastMinute = minuteKey
				lastFitness = fitness
				_ = u.Render()
			}
			u.mu.Lock()
			saver := u.data.cfg.BatterySaver
			u.mu.Unlock()
			u.boost.poke(time.Now(), (moving || hinted) && !saver)
			switch {
			case beating && !moving && !hinted:
				wait := time.Second/heartBeatFPS - time.Since(frameStart)
				timer.Reset(max(wait, 0))
			case dictating && !moving && !hinted:
				timer.Reset(max(time.Second/15-time.Since(frameStart), 0))
			case moving || hinted:
				// 60 FPS only while something moves. The next frame starts one
				// period after this one started, not after it ended: a frame that
				// took 12 ms waits 4 ms, and one that took 17 ms does not wait.
				wait := uiFramePeriod - time.Since(frameStart)
				timer.Reset(max(wait, 0))
			default:
				timer.Reset(time.Second)
			}
		}
	}
}

// ---- rendering --------------------------------------------------------------

func (u *WatchUIShell) Render() error {
	if u.rt == nil || u.rt.display == nil {
		return nil
	}
	u.renderMu.Lock()
	defer u.renderMu.Unlock()

	t0 := time.Now()
	fresh := u.collect(nil, true) // sysfs and services, outside the UI lock
	t1 := time.Now()
	u.mu.Lock()
	u.data = fresh
	u.data.nav, u.data.navMap = u.nav, u.navMapLocked()
	u.data.roads = u.roadReports
	u.data.hasFace = u.face != nil
	u.data.cfg.Language = effectiveLanguage(u.data.cfg.Language)
	setTextLanguage(u.data.cfg.Language)
	now := u.now()
	if !u.manual && !u.async.Load() {
		u.settleLocked()
	}
	overlay := u.overlay
	fxAnim := u.fxAnim
	fxElapsed := now.Sub(u.fxStarted).Seconds()
	if fxAnim != nil && now.Sub(u.fxStarted) >= u.fxDuration {
		u.fxAnim = nil
		fxAnim = nil
	}
	setup := u.setup
	toast, toastDanger, toastAlpha := "", false, uint8(0)
	if u.toastText != "" && now.Before(u.toastUntil) {
		toast, toastDanger = u.toastText, u.toastDanger
		toastAlpha = 255
		if left := u.toastUntil.Sub(now); left < 200*time.Millisecond {
			toastAlpha = uint8(255 * left / (200 * time.Millisecond))
		}
	}
	lang := u.data.cfg.Language
	if setup.stage == setupNone && !overlay.active && fxAnim == nil {
		u.layoutLocked()
	}
	rs := &renderState{
		layers: u.layers, th: &u.theme, lang: lang, pressed: u.pressedID, now: u.clk(),
		toast: toast, toastDang: toastDanger, toastA: toastAlpha,
		pages: u.pageCountLocked(), page: u.navS.page,
	}
	w, h := u.displaySizeLocked()
	rs.m = newMetrics(w, h, u.theme.TextScale)
	rs.showPages = u.topRouteLocked() == "" && u.navS.sheet == sheetNone && !u.data.aod &&
		(u.navS.pageOff != 0 || u.pageHint > u.clk())
	if t := u.scrollSeen; t != 0 && u.clk()-t < 900*time.Millisecond {
		rs.indicator = 190
		if left := 900*time.Millisecond - (u.clk() - t); left < 300*time.Millisecond {
			rs.indicator = uint8(190 * left / (300 * time.Millisecond))
		}
	}
	for _, s := range u.navS.scrolls {
		if s.dragging || s.moving() {
			rs.indicator = 190
		}
	}
	data := u.data
	th := u.theme
	u.dirty = false
	u.mu.Unlock()

	queued := data.queued
	_ = queued
	dm := u.rt.display
	dm.mu.Lock()
	defer dm.mu.Unlock()
	t2 := time.Now()
	c := dm.canvas
	c.Clear(colorBlack)
	battery := -1
	if data.power.Battery.Present {
		battery = data.power.Battery.Capacity
	}
	if renderActiveFieldTest(c, battery) {
		return dm.backend.Flush(c)
	}
	if fxAnim != nil {
		u.fxSurface = fxAnim.RenderAt(c, u.fxSurface, fxElapsed)
		return dm.backend.Flush(c)
	}
	if overlay.active {
		m := rs.m
		dc := &drawCtx{p: newPainter(c), m: m, th: &th, lang: lang}
		drawOverlay(dc, overlay)
		return dm.backend.Flush(c)
	}
	if setup.stage != setupNone {
		renderConsoleSetup(c, c.Width/2, c.Height/2, setup, now)
		if toast != "" {
			c.FillRect(c.Width/2-90, c.Height-70, 180, 24, colorSurface)
			c.DrawTextCentered(c.Height-64, truncateASCII(toast, 16), 2, colorOrange)
		}
		return dm.backend.Flush(c)
	}
	paintLayers(c, &u.scratch, rs)
	t3 := time.Now()
	err := dm.backend.Flush(c)
	t4 := time.Now()
	f := perfFrame{at: t4, data: t1.Sub(t0), layout: t2.Sub(t1), paint: t3.Sub(t2), convert: t4.Sub(t3)}
	if ft, ok := dm.backend.(interface {
		lastFlush() (convert, copied, flip time.Duration)
	}); ok {
		f.convert, f.copy, f.flip = ft.lastFlush()
	}
	u.perf.add(f)
	return err
}

// drawOverlay is the pop-up for an incoming alert or call (when SpellboundFx
// is off or has finished). A notification uses the whole disc: the app on
// top, then the sender, then as much of the text as fits. A tap opens it, a
// sideways swipe throws it away.
func drawOverlay(dc *drawCtx, ov uiOverlay) {
	m, th, p := dc.m, dc.th, dc.p
	accent := th.Accent
	icon := IconNotifications
	switch ov.kind {
	case "zap":
		icon = IconZap
	case "like":
		accent, icon = colorRose, IconHeart
	case "comment", "mention":
		accent, icon = th.TextPrimary, IconComment
	case "call", "incall":
		accent, icon = th.Success, IconCall
	case "health":
		accent, icon = th.Danger, IconHeartRate
	}
	if ov.kind == "incall" {
		drawIncomingCall(dc, ov)
		return
	}
	if ov.kind == "oncall" {
		drawOngoingCall(dc)
		return
	}
	dx := int(ov.dx)
	fade := uint8(255)
	if w := float64(m.W); w > 0 {
		fade = uint8(255 * max(0.25, 1-absF(ov.dx)/w))
	}
	if !ov.alert.Timestamp.IsZero() && ov.kind != "call" {
		_, _, accent = alertBadge(th, dc.lang, ov.alert)
	}
	p.StrokeRing(m.CX+float64(dx), m.CY, m.R-float64(m.dp(4)), float64(m.dp(8)), 0, 1, accent, fade, false)
	if ov.alert.Timestamp.IsZero() || ov.kind == "call" {
		// A call banner: icon, state and caller.
		isz := m.dp(60)
		p.Icon(icon, Rect{m.W/2 - isz/2 + dx, m.dp(92), isz, isz}, accent, fade, false)
		r := m.FitRect(m.dp(168), m.dp(46), m.dp(34)).Offset(dx, 0)
		p.TextAligned(m, r, m.Ellipsize(tsTitle, ov.title, r.W), tsTitle, th.TextPrimary, AlignCenter)
		if ov.subtitle != "" {
			r = m.FitRect(m.dp(220), m.dp(32), m.dp(34)).Offset(dx, 0)
			p.TextAligned(m, r, m.Ellipsize(tsBody, ov.subtitle, r.W), tsBody, th.TextSecondary, AlignCenter)
		}
		return
	}
	a := ov.alert
	n := noteText{meta: overlayAppName(dc.lang, a)}
	n.icon, n.letter, n.col = alertBadge(th, dc.lang, a)
	n.head, n.body = overlayHeadline(dc.lang, a)
	items, _ := noteBlock(m, n, m.dp(28), m.H-m.dp(30))
	for _, it := range items {
		it.r = it.r.Offset(dx, 0)
		it.dim = 255 - fade
		drawItem(dc, it)
	}
}

// overlayAppName is the app a phone notification came from, as the phone
// names it; Nostr alerts name their client.
func overlayAppName(lang string, a CachedAlert) string {
	return strings.TrimSpace(nonEmpty(a.SourceClient, strings.TrimPrefix(a.Source, "companion:")))
}

// overlayHeadline splits an alert into the line in bold (the sender, or the
// kind of a Nostr alert) and the text under it.
func overlayHeadline(lang string, a CachedAlert) (head, body string) {
	switch a.Category {
	case "zap":
		head = tr(lang, "notif.zap")
		if a.Sats > 0 {
			head = fmt.Sprintf("%s sats", thousands(a.Sats))
		}
	case "like":
		head = tr(lang, "notif.like")
	case "comment":
		head = tr(lang, "notif.comment")
	case "mention":
		head = tr(lang, "notif.mention")
	}
	if a.Author != "" {
		if head != "" {
			head += " · " + a.Author
		} else {
			head = a.Author
		}
	}
	if head == "" {
		head = tr(lang, "notif.generic")
	}
	return head, a.Summary
}

// circleLine is one line of text placed inside the round screen.
type circleLine struct {
	r    Rect
	text string
}

// wrapInCircle lays text out line by line from y0 down to yMax, each line as
// wide as the disc is at its height (narrow at the top and the bottom, wide in
// the middle). Text that does not fit ends with an ellipsis on the last line.
func wrapInCircle(m Metrics, ts TextStyle, text string, y0, yMax, inset int) []circleLine {
	lh := m.LineHeight(ts)
	var out []circleLine
	words := []lineWord{}
	for i, para := range strings.Split(strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n"), "\n") {
		if i > 0 {
			words = append(words, lineWord{text: "\n"})
		}
		words = append(words, lineWords(para)...)
	}
	y := y0
	for len(words) > 0 && y+lh <= yMax {
		r := m.FitRect(y, lh, inset)
		if r.W <= 0 {
			y += lh
			continue
		}
		cur := ""
		for len(words) > 0 {
			w := words[0]
			if w.text == "\n" {
				words = words[1:]
				if cur != "" {
					break
				}
				continue
			}
			try := w.text
			if cur != "" {
				try = cur + w.gap() + w.text
			}
			if m.TextWidth(ts, try) <= r.W {
				cur, words = try, words[1:]
				continue
			}
			if cur == "" { // a word wider than the line: split it
				head, rest := m.splitToFit(ts, w.text, r.W)
				if head == "" {
					head, rest = w.text, ""
				}
				cur = head
				if rest != "" {
					words[0] = lineWord{text: rest}
				} else {
					words = words[1:]
				}
			}
			break
		}
		if len(words) > 0 && y+2*lh > yMax {
			cur = m.Ellipsize(ts, cur+joinWords(words), r.W)
			words = nil
		}
		out = append(out, circleLine{r: r, text: cur})
		y += lh
	}
	return out
}

// incomingCallButtons are the Decline and Answer discs of a ringing call.
func incomingCallButtons(m Metrics) (decline, answer Rect) {
	d := m.dp(92)
	y := m.H - m.dp(70) - d
	return Rect{m.W/2 - m.dp(18) - d, y, d, d}, Rect{m.W/2 + m.dp(18), y, d, d}
}

// drawIncomingCall is the screen of a ringing phone call: who calls, through
// which app, and the two answers. The audio stays on the phone.
func drawIncomingCall(dc *drawCtx, ov uiOverlay) {
	m, th, p := dc.m, dc.th, dc.p
	a := ov.alert
	p.StrokeRing(m.CX, m.CY, m.R-float64(m.dp(4)), float64(m.dp(8)), 0, 1, th.Success, 255, false)
	r := m.FitRect(m.dp(62), m.LineHeight(tsSmall), m.dp(30))
	p.TextAligned(m, r, m.Ellipsize(tsSmall, joinNonEmpty(" · ", tr(dc.lang, "call.incoming"), overlayAppName(dc.lang, a)), r.W), tsSmall, th.Success, AlignCenter)
	who := nonEmpty(a.Author, a.Summary, tr(dc.lang, "call.unknown"))
	y := m.dp(100)
	for _, ln := range wrapInCircle(m, tsTitle, who, y, y+2*m.LineHeight(tsTitle), m.dp(24)) {
		p.TextAligned(m, ln.r, ln.text, tsTitle, th.TextPrimary, AlignCenter)
		y = ln.r.Y + ln.r.H
	}
	if a.Author != "" && a.Summary != "" {
		r = m.FitRect(y+m.dp(4), m.LineHeight(tsBody), m.dp(30))
		p.TextAligned(m, r, m.Ellipsize(tsBody, a.Summary, r.W), tsBody, th.TextSecondary, AlignCenter)
	}
	answer, decline, _ := incomingCallChoices(a)
	dr, ar := incomingCallButtons(m)
	if decline >= 0 {
		p.FillCircle(float64(dr.CX()), float64(dr.CY()), float64(dr.W)/2, th.Danger, 255)
		p.Icon(IconClose, dr.Inset(m.dp(26)), RGB{255, 255, 255}, 255, false)
	}
	if answer >= 0 {
		p.FillCircle(float64(ar.CX()), float64(ar.CY()), float64(ar.W)/2, th.Success, 255)
		p.Icon(IconCall, ar.Inset(m.dp(26)), RGB{255, 255, 255}, 255, false)
	}
	if answer < 0 && decline < 0 {
		r = m.FitRect(dr.Y+m.dp(30), m.LineHeight(tsSmall), m.dp(30))
		p.TextAligned(m, r, tr(dc.lang, "call.on.phone"), tsSmall, th.TextDisabled, AlignCenter)
	}
}

func truncateASCII(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}

func nonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func uint32FromAny(v any) uint32 {
	switch n := v.(type) {
	case uint32:
		return n
	case uint16:
		return uint32(n)
	case int:
		if n > 0 {
			return uint32(n)
		}
	case int32:
		if n > 0 {
			return uint32(n)
		}
	case float64:
		if n > 0 {
			return uint32(n)
		}
	}
	return 0
}

func int32FromAny(v any) int32 {
	switch n := v.(type) {
	case int32:
		return n
	case int:
		return int32(n)
	case float64:
		return int32(n)
	}
	return 0
}

func runUICommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.ui == nil {
		return errors.New("watch UI shell unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		snap := rt.ui.Snapshot()
		fmt.Fprintf(out, "UI: screen=%s route=%q sheet=%q page=%d/%d scroll=%d overlay=%v(%s) modal=%v lock=%v accent=%s nav=%v road=%d call=%s\n",
			snap.Screen, snap.Route, snap.Sheet, snap.Page, snap.Pages, snap.ScrollOffset, snap.OverlayActive, snap.OverlayKind, snap.Modal, snap.TouchLocked, snap.Accent, snap.NavActive, snap.RoadCount, snap.CallState)
		return nil
	}
	switch args[0] {
	case "screen":
		if len(args) != 2 {
			return errors.New("usage: ui screen <home|alerts|quick|launcher|settings[/page]|workout|media|road|clock|health|faces|power|tileN>")
		}
		if err := rt.ui.SetNavigation(args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "UI screen=%s\n", rt.ui.Snapshot().Screen)
		return nil
	case "perf":
		if len(args) == 2 && args[1] == "reset" {
			rt.ui.perf.reset()
			fmt.Fprintln(out, "ui perf: reset")
			return nil
		}
		if len(args) != 1 {
			return errors.New("usage: ui perf [reset]")
		}
		_, err := io.WriteString(out, rt.ui.perf.report())
		return err
	case "onboarding":
		if len(args) != 1 {
			return errors.New("usage: ui onboarding")
		}
		rt.ui.StartOnboarding()
		fmt.Fprintln(out, "first-start guide opened")
		return nil
	case "render":
		if len(args) != 2 {
			return errors.New("usage: ui render <output.ppm>")
		}
		if err := rt.ui.Render(); err != nil {
			return err
		}
		if err := os.WriteFile(args[1], rt.display.SnapshotPPM(), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "Rendered UI (%s) to %s\n", rt.ui.Snapshot().Screen, args[1])
		return nil
	default:
		return errors.New("usage: ui status | ui screen <name> | ui onboarding | ui perf [reset] | ui render <output.ppm>")
	}
}
