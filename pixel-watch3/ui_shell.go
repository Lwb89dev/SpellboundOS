//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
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
	kind      string // zap, like, comment, generic, call
	title     string
	subtitle  string
	sats      uint64
	expiresAt time.Time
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
}

// WatchUIShell drives the circular OLED compositor from EventBus inputs, Nostr alerts, and Roadstr state.
type WatchUIShell struct {
	mu             sync.Mutex
	rt             *osRuntime
	now            func() time.Time
	screen         WatchScreen
	alertScroll    int
	roadScroll     int
	workoutProfile int
	overlay        uiOverlay
	overlayTTL     time.Duration
	toastText      string
	toastUntil     time.Time
	nav            NavBanner
	roadReports    []RoadSummary
	call           CallBanner
	dirty          bool
	face           *WatchFace
	fxAnim         *FxEffect
	fxStarted      time.Time
	fxDuration     time.Duration
	fxSurface      *fxSurface
	fxWakeCh       chan struct{}
	setup          consoleSetup
}

func newWatchUIShell(rt *osRuntime) *WatchUIShell {
	return &WatchUIShell{
		rt:         rt,
		now:        time.Now,
		screen:     ScreenHome,
		overlayTTL: 5 * time.Second,
		call:       CallBanner{State: "idle"},
		dirty:      true,
		face:       loadWatchFace(rt.store),
		fxWakeCh:   make(chan struct{}, 1),
	}
}

func (u *WatchUIShell) SetScreen(screen WatchScreen) error {
	u.mu.Lock()
	u.screen = screen
	u.overlay.active = false
	u.fxAnim = nil
	u.dirty = true
	u.mu.Unlock()
	return u.Render()
}

func (u *WatchUIShell) SetNav(nav NavBanner) {
	u.mu.Lock()
	u.nav = nav
	if nav.Active {
		u.screen = ScreenRoad
	}
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
}

func (u *WatchUIShell) SetRoadReports(reports []RoadSummary) {
	u.mu.Lock()
	u.roadReports = append([]RoadSummary(nil), reports...)
	if u.roadScroll >= len(u.roadReports) && len(u.roadReports) > 0 {
		u.roadScroll = len(u.roadReports) - 1
	}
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
	cfg := defaultOSConfig()
	if u.rt != nil && u.rt.store != nil {
		cfg = u.rt.store.Config()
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
				ReducedMotion:      cfg.FxReducedMotion,
				NoFlash:            cfg.FxNoFlash,
				DisableSatsScaling: cfg.FxDisableSatsScaling,
				HideZapAmount:      cfg.FxHideZapAmount,
				LowBattery:         lowBat,
			})
			fxDur = fx.Duration()
		}
	}
	u.fxAnim = fx
	u.fxStarted = now
	u.fxDuration = fxDur
	u.overlay = uiOverlay{
		active:    true,
		kind:      alert.Category,
		title:     title,
		subtitle:  sub,
		sats:      alert.Sats,
		expiresAt: now.Add(fxDur + u.overlayTTL),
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

func (u *WatchUIShell) HandleBusEvent(ev OSEvent) {
	switch ev.Topic {
	case "input":
		u.handleInput(ev)
	case "clock":
		if ev.Type == "synced" {
			u.mu.Lock()
			u.dirty = true
			u.mu.Unlock()
			_ = u.Render()
		}
	case "media":
		if ev.Type == "state" {
			u.mu.Lock()
			u.dirty = true
			u.mu.Unlock()
		}
	case "notification":
		if ev.Type == "dismiss" {
			return
		}
		u.ShowNotificationOverlay(alertFromNotificationEvent(ev))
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

func (u *WatchUIShell) handleInput(ev OSEvent) {
	u.mu.Lock()
	// Dismiss any non-call overlay or active SpellboundFx animation on tap or side button first.
	if (u.overlay.active && u.overlay.kind != "call" || u.fxAnim != nil) &&
		(ev.Type == string(InputTap) || ev.Type == string(InputButton)) {
		u.overlay.active = false
		u.fxAnim = nil
		u.dirty = true
		u.mu.Unlock()
		_ = u.Render()
		return
	}

	// While the first-boot question is up it owns the touch screen; nothing else
	// (swipes, the side button) may navigate away from it by accident.
	if u.setup.stage != setupNone && u.rt != nil && u.rt.console != nil {
		var setupAction func()
		switch ev.Type {
		case string(InputTap):
			x := int(int32FromAny(ev.Payload["x"]))
			y := int(int32FromAny(ev.Payload["y"]))
			setupAction = u.planSetupTapLocked(x, y, u.now())
			u.dirty = true
		case string(InputButton):
			// A hardware button is the way out of the question for now; it is asked
			// again at the next boot. A passphrase on screen is not discarded by it
			// (the side button also wakes the screen).
			if u.setup.stage == setupOffer {
				u.setup = consoleSetup{}
				u.dirty = true
			}
		}
		u.mu.Unlock()
		if setupAction != nil {
			setupAction()
		}
		_ = u.Render()
		return
	}

	var adjustBright int
	var tapAction func()
	// Crown rotation is ignored here: it is far too sensitive to navigate
	// with (half a turn took 70% off the brightness). Swipes do it instead.
	switch ev.Type {
	case string(InputTap):
		x := int(int32FromAny(ev.Payload["x"]))
		y := int(int32FromAny(ev.Payload["y"]))
		tapAction = u.planTapActionLocked(x, y)
		u.dirty = true
	case string(InputSwipe):
		dir, _ := ev.Payload["direction"].(string)
		switch dir {
		case "left":
			u.screen = (u.screen + 1) % screenCount
		case "right":
			u.screen = (u.screen + screenCount - 1) % screenCount
		case "up":
			if u.screen == ScreenSettings {
				adjustBright = brightnessSwipeStep
			}
			u.scrollLocked(1)
		case "down":
			if u.screen == ScreenSettings {
				adjustBright = -brightnessSwipeStep
			}
			u.scrollLocked(-1)
		}
		u.dirty = true
	case string(InputButton):
		btn, _ := ev.Payload["button"].(string)
		switch btn {
		case "side", "crown":
			u.screen = ScreenHome
			u.dirty = true
		}
	}
	u.mu.Unlock()

	if tapAction != nil {
		tapAction()
	}
	if adjustBright != 0 && u.rt != nil && u.rt.power != nil {
		cur := u.rt.power.Snapshot().ActiveBrightPct
		next := clampInt(cur+adjustBright, 5, 100)
		_ = u.rt.power.SetActiveBrightness(next)
		if u.rt.store != nil {
			_, _ = u.rt.store.UpdateConfig(func(c *OSConfig) error {
				c.ActiveBrightness = next
				return nil
			})
		}
	}
	_ = u.Render()
}

// brightnessSwipeStep is how much one swipe up or down on the settings
// screen changes the brightness, in percent.
const brightnessSwipeStep = 10

func (u *WatchUIShell) scrollLocked(delta int) {
	switch u.screen {
	case ScreenAlerts:
		maxIdx := 0
		if u.rt != nil && u.rt.store != nil {
			if n := len(u.rt.store.Alerts()); n > 0 {
				maxIdx = n - 1
			}
		}
		u.alertScroll = clampInt(u.alertScroll+delta, 0, maxIdx)
	case ScreenRoad:
		maxIdx := 0
		if len(u.roadReports) > 0 {
			maxIdx = len(u.roadReports) - 1
		}
		u.roadScroll = clampInt(u.roadScroll+delta, 0, maxIdx)
	case ScreenWorkout:
		u.workoutProfile = clampInt(u.workoutProfile+delta, 0, len(watchWorkoutProfiles)-1)
	}
}

func (u *WatchUIShell) Snapshot() UIShellSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	scroll := 0
	if u.screen == ScreenAlerts {
		scroll = u.alertScroll
	} else if u.screen == ScreenRoad {
		scroll = u.roadScroll
	} else if u.screen == ScreenWorkout {
		scroll = u.workoutProfile
	}
	toast := ""
	if u.toastText != "" && u.now().Before(u.toastUntil) {
		toast = u.toastText
	}
	fxKind := ""
	if u.fxAnim != nil {
		fxKind = string(u.fxAnim.opts.Kind)
	}
	return UIShellSnapshot{
		Screen:        u.screen.String(),
		ScrollIndex:   scroll,
		OverlayActive: u.overlay.active,
		OverlayKind:   u.overlay.kind,
		FxActive:      u.fxAnim != nil,
		FxKind:        fxKind,
		Toast:         toast,
		NavActive:     u.nav.Active,
		RoadCount:     len(u.roadReports),
		CallState:     u.call.State,
		ConsoleSetup:  u.setup.stage != setupNone,
	}
}

func (u *WatchUIShell) setToast(text string) {
	u.mu.Lock()
	u.toastText = text
	u.toastUntil = u.now().Add(3 * time.Second)
	u.dirty = true
	u.mu.Unlock()
}

func (u *WatchUIShell) planTapActionLocked(x, y int) func() {
	if u.rt == nil {
		return nil
	}
	w, h := defaultWatchSize, defaultWatchSize
	if u.rt.display != nil {
		info := u.rt.display.Info()
		if info.Width > 0 && info.Height > 0 {
			w, h = info.Width, info.Height
		}
	}
	switch u.screen {
	case ScreenWorkout:
		return u.planWorkoutTap(x-w/2, y-h/2, watchWorkoutProfiles[u.workoutProfile])
	case ScreenMedia:
		return u.planMediaTap(x-w/2, y-h/2)
	case ScreenAlerts:
		scroll := u.alertScroll
		return func() {
			if u.rt.store == nil || u.rt.outbox == nil {
				return
			}
			alerts := u.rt.store.Alerts()
			if len(alerts) == 0 {
				return
			}
			idx := len(alerts) - 1 - clampInt(scroll, 0, len(alerts)-1)
			item := alerts[idx]
			if item.EventID == "" || item.AuthorHex == "" {
				u.setToast("NO TARGET ID")
				return
			}
			if _, err := u.rt.outbox.Enqueue(PendingAction{
				Kind:            "reaction",
				TargetEventID:   item.EventID,
				TargetAuthorHex: item.AuthorHex,
				Content:         "+",
			}); err != nil {
				if u.rt.logs != nil {
					u.rt.logs.Log("warn", "ui-shell", "queue reaction failed: %v", err)
				}
				u.setToast("QUEUE FAILED")
				return
			}
			if u.rt.haptics != nil {
				_ = u.rt.haptics.Play(HapticTick, 0)
			}
			u.setToast("LIKED / QUEUED")
		}
	case ScreenRoad:
		if u.nav.Active || len(u.roadReports) == 0 {
			return nil
		}
		rep := u.roadReports[clampInt(u.roadScroll, 0, len(u.roadReports)-1)]
		stillThere := x < w/2
		return func() {
			if u.rt.outbox == nil || rep.ReportID == "" {
				u.setToast("NO REPORT ID")
				return
			}
			if _, err := u.rt.outbox.Enqueue(PendingAction{
				Kind:          "road_vote",
				TargetEventID: rep.ReportID,
				StillThere:    stillThere,
			}); err != nil {
				u.setToast("VOTE FAILED")
				return
			}
			if u.rt.haptics != nil {
				_ = u.rt.haptics.Play(HapticTick, 0)
			}
			if stillThere {
				u.setToast("VOTED STILL")
			} else {
				u.setToast("VOTED GONE")
			}
		}
	case ScreenSettings:
		if u.face != nil && y >= h/2+74 && y <= h/2+108 && x >= w/2-85 && x <= w/2+85 {
			return func() {
				if u.resetWatchFace() == nil {
					u.setToast("FACE RESET")
				}
			}
		}
		toggleHaptics := y < h/2
		return func() {
			if u.rt.store == nil {
				return
			}
			if toggleHaptics {
				cfg, err := u.rt.store.UpdateConfig(func(c *OSConfig) error {
					c.HapticsMuted = !c.HapticsMuted
					return nil
				})
				if err == nil {
					if u.rt.haptics != nil {
						u.rt.haptics.SetEnabled(!cfg.HapticsMuted)
					}
					if cfg.HapticsMuted {
						u.setToast("HAPTICS MUTED")
					} else {
						u.setToast("HAPTICS ON")
					}
				}
				return
			}
			cfg, err := u.rt.store.UpdateConfig(func(c *OSConfig) error {
				c.AutoSuspend = !c.AutoSuspend
				return nil
			})
			if err == nil {
				if u.rt.power != nil {
					u.rt.power.ApplyConfig(cfg.toPowerConfig())
				}
				if cfg.AutoSuspend {
					u.setToast("AUTO SLEEP ON")
				} else {
					u.setToast("AUTO SLEEP OFF")
				}
			}
		}
	default:
		return nil
	}
}

func (u *WatchUIShell) Run(ctx context.Context) error {
	if u.rt != nil && u.rt.logs != nil {
		u.rt.logs.Log("info", "ui-shell", "circular OLED watch shell ready")
	}
	u.initConsoleSetup()
	_ = u.Render()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	lastClockKey := ""
	lastFitness := ""
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-u.fxWakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(16 * time.Millisecond)
		case <-timer.C:
			screenOff := false
			if u.rt != nil && u.rt.power != nil {
				st := u.rt.power.Snapshot().State
				screenOff = (st == PowerOff || st == PowerSuspended)
			}
			if screenOff {
				timer.Reset(time.Second)
				continue
			}
			now := u.now()
			localNow := u.localNow()
			clockKey := localNow.Format("2006-01-02 15:04")
			fitness := ""
			if u.rt != nil && u.rt.sensors != nil {
				fitness = watchFitnessLabel(u.rt.sensors.Snapshot())
			}
			u.mu.Lock()
			keepLit := u.setupTickLocked(now)
			expired := u.overlay.active && !u.overlay.expiresAt.IsZero() && !now.Before(u.overlay.expiresAt)
			if expired {
				u.overlay.active = false
				u.fxAnim = nil
				u.dirty = true
			}
			fxPlaying := u.fxAnim != nil
			if fxPlaying && now.Sub(u.fxStarted) >= u.fxDuration {
				u.fxAnim = nil
				fxPlaying = false
				u.dirty = true
			}
			clockChanged := clockKey != lastClockKey
			fitnessChanged := u.screen == ScreenHome && fitness != lastFitness
			needRender := u.dirty || clockChanged || fxPlaying || fitnessChanged || u.screen == ScreenWorkout
			u.mu.Unlock()
			if keepLit && u.rt != nil && u.rt.power != nil {
				// A passphrase has to stay readable while it is copied down.
				u.rt.power.NotifyActivity("setup")
			}
			if needRender {
				lastClockKey = clockKey
				lastFitness = fitness
				_ = u.Render()
			}
			if fxPlaying {
				timer.Reset(16 * time.Millisecond) // ~60 FPS while SpellboundFx is active
			} else {
				timer.Reset(time.Second)
			}
		}
	}
}

func (u *WatchUIShell) Render() error {
	if u.rt == nil || u.rt.display == nil {
		return nil
	}
	var powerSnap PowerSnapshot
	if u.rt.power != nil {
		powerSnap = u.rt.power.Snapshot()
	}
	var alerts []CachedAlert
	if u.rt.store != nil {
		alerts = u.rt.store.Alerts()
	}
	var sensors SensorSnapshot
	if u.rt.sensors != nil {
		sensors = u.rt.sensors.Snapshot()
	}

	u.mu.Lock()
	now := u.now()
	displayNow := u.localNow()
	screen := u.screen
	face := u.face
	overlay := u.overlay
	fxAnim := u.fxAnim
	fxElapsed := now.Sub(u.fxStarted).Seconds()
	if fxAnim != nil && now.Sub(u.fxStarted) >= u.fxDuration {
		u.fxAnim = nil
		fxAnim = nil
	}
	toast := ""
	if u.toastText != "" && now.Before(u.toastUntil) {
		toast = u.toastText
	}
	nav := u.nav
	road := append([]RoadSummary(nil), u.roadReports...)
	alertScroll := u.alertScroll
	roadScroll := u.roadScroll
	profile := watchWorkoutProfiles[u.workoutProfile]
	setup := u.setup
	u.dirty = false
	u.mu.Unlock()

	queuedCount := 0
	if u.rt.outbox != nil {
		queuedCount = len(u.rt.outbox.List())
	}

	dm := u.rt.display
	dm.mu.Lock()
	defer dm.mu.Unlock()
	c := dm.canvas
	c.Clear(colorBlack)
	cx, cy := c.Width/2, c.Height/2
	outerR := min(cx, cy) - 6

	battery := -1
	if powerSnap.Battery.Present {
		battery = powerSnap.Battery.Capacity
	}
	if renderActiveFieldTest(c, battery) {
		return dm.backend.Flush(c)
	}
	if fxAnim != nil {
		u.fxSurface = fxAnim.RenderAt(c, u.fxSurface, fxElapsed)
		return dm.backend.Flush(c)
	}
	if overlay.active {
		renderOverlay(c, cx, cy, outerR, overlay)
		return dm.backend.Flush(c)
	}
	if setup.stage != setupNone {
		renderConsoleSetup(c, cx, cy, setup, now)
		if toast != "" {
			c.FillRect(cx-90, c.Height-70, 180, 24, colorSurface)
			c.DrawTextCentered(c.Height-64, truncateASCII(toast, 16), 2, colorOrange)
		}
		return dm.backend.Flush(c)
	}

	switch screen {
	case ScreenHome:
		aod := powerSnap.State == PowerDim
		if face == nil {
			if aod {
				renderHomeScreenAOD(c, cx, cy, displayNow, powerSnap)
			} else {
				renderHomeScreen(c, cx, cy, outerR, displayNow, powerSnap, sensors, alerts, nav, queuedCount)
			}
		} else {
			data := faceData{now: displayNow, battery: -1, steps: -1, heart: -1, alerts: len(alerts)}
			if powerSnap.Battery.Present {
				data.battery = powerSnap.Battery.Capacity
			}
			if sensors.HasSteps {
				data.steps = int(sensors.Steps)
			}
			if sensors.HasHeartRate {
				data.heart = int(sensors.HeartRateBPM)
			}
			if err := renderWatchFaceSafe(c, face, data, aod); err != nil {
				if u.rt.logs != nil {
					u.rt.logs.Log("error", "ui-shell", "watch face failed (%v); rolling back to safe fallback", err)
				}
				go func() { _ = u.rollbackWatchFace() }()
				renderHomeScreen(c, cx, cy, outerR, displayNow, powerSnap, sensors, alerts, nav, queuedCount)
			}
		}
	case ScreenAlerts:
		renderAlertsScreen(c, cx, cy, outerR, alerts, alertScroll)
	case ScreenWorkout:
		renderWorkoutScreen(c, cx, cy, outerR, profile, u.rt.workouts.activeSummary(), sensors)
	case ScreenMedia:
		var status MediaStatus
		if u.rt.media != nil {
			status = u.rt.media.Status()
		}
		renderMediaScreen(c, cx, cy, outerR, status)
	case ScreenRoad:
		renderRoadScreen(c, cx, cy, outerR, nav, road, roadScroll)
	case ScreenSettings:
		cfg := defaultOSConfig()
		if u.rt.store != nil {
			cfg = u.rt.store.Config()
		}
		renderSettingsScreen(c, cx, cy, outerR, powerSnap, cfg)
		if face != nil {
			c.DrawTextCentered(cy+87, "TAP HERE: RESET FACE", 1, colorOrange)
		}
	}
	if toast != "" {
		c.FillRect(cx-90, c.Height-70, 180, 24, colorSurface)
		c.DrawTextCentered(c.Height-64, truncateASCII(toast, 16), 2, colorOrange)
	}
	if (screen != ScreenHome || face == nil) && powerSnap.State != PowerDim {
		drawPageDots(c, cx, c.Height-28, int(screen), int(screenCount))
	}
	return dm.backend.Flush(c)
}

func renderOverlay(c *Canvas, cx, cy, outerR int, ov uiOverlay) {
	accent := colorOrange
	switch ov.kind {
	case "like":
		accent = colorRose
	case "comment":
		accent = colorWhite
	case "call":
		accent = colorGreen
	}
	c.DrawArc(cx, cy, outerR, 14, 1.0, accent)
	c.DrawArc(cx, cy, outerR-20, 4, 1.0, colorSurface)
	c.DrawTextCentered(cy-88, strings.ToUpper(ov.kind), 2, accent)
	c.DrawTextCentered(cy-26, truncateASCII(ov.title, 14), 3, colorWhite)
	if ov.subtitle != "" {
		c.DrawTextCentered(cy+34, truncateASCII(ov.subtitle, 18), 2, colorMuted)
	}
	c.DrawTextCentered(cy+92, "TAP TO DISMISS", 1, colorMuted)
}

func renderHomeScreen(c *Canvas, cx, cy, outerR int, now time.Time, power PowerSnapshot, sensors SensorSnapshot, alerts []CachedAlert, nav NavBanner, queued int) {
	c.DrawArc(cx, cy, outerR, 10, 1.0, colorSurface)
	batFrac := 1.0
	batCol := colorOrange
	batText := "BAT --"
	if power.Battery.Present && power.Battery.Capacity >= 0 {
		batFrac = float64(power.Battery.Capacity) / 100.0
		batText = fmt.Sprintf("BAT %d%%", power.Battery.Capacity)
		if power.Battery.Charging {
			batCol = colorGreen
		} else if power.Battery.Critical() {
			batCol = colorRed
		}
	}
	c.DrawArc(cx, cy, outerR, 10, batFrac, batCol)

	c.DrawTextCentered(cy-116, "SPELLBOUND OS", 2, colorOrange)
	c.DrawTextCentered(cy-82, strings.ToUpper(now.Format("MON 02 JAN")), 2, colorMuted)
	c.DrawTextCentered(cy-40, now.Format("15:04"), 6, colorWhite)
	c.DrawTextCentered(cy+30, batText, 2, colorMuted)

	if nav.Active {
		c.DrawTextCentered(cy+66, fmt.Sprintf("NAV %s %dM", strings.ToUpper(nav.Maneuver), nav.DistanceM), 2, colorGreen)
	} else if queued > 0 {
		c.DrawTextCentered(cy+66, fmt.Sprintf("%d OUTBOX QUEUED", queued), 2, colorOrange)
	} else if len(alerts) > 0 {
		latest := alerts[len(alerts)-1]
		c.DrawTextCentered(cy+66, fmt.Sprintf("%d ALERTS: %s", len(alerts), truncateASCII(latest.BadgeText(), 12)), 2, colorRose)
	} else {
		c.DrawTextCentered(cy+66, "NOSTR READY", 2, colorMuted)
	}
	c.DrawTextCentered(cy+100, watchFitnessLabel(sensors), 2, colorWhite)
}

func renderAlertsScreen(c *Canvas, cx, cy, outerR int, alerts []CachedAlert, scroll int) {
	c.DrawArc(cx, cy, outerR, 6, 1.0, colorRose)
	c.DrawTextCentered(cy-120, "NOSTR ALERTS", 2, colorRose)
	if len(alerts) == 0 {
		c.DrawTextCentered(cy-12, "NO VERIFIED ALERTS", 2, colorMuted)
		return
	}
	// Newest first
	idx := len(alerts) - 1 - clampInt(scroll, 0, len(alerts)-1)
	item := alerts[idx]
	accent := colorWhite
	switch item.Category {
	case "zap":
		accent = colorOrange
	case "like":
		accent = colorRose
	}
	c.DrawTextCentered(cy-68, fmt.Sprintf("%d / %d", scroll+1, len(alerts)), 2, colorMuted)
	c.DrawTextCentered(cy-26, truncateASCII(item.BadgeText(), 15), 3, accent)
	c.DrawTextCentered(cy+28, truncateASCII(nonEmpty(item.Author, item.Source), 18), 2, colorWhite)
	if item.Summary != "" {
		c.DrawTextCentered(cy+64, truncateASCII(item.Summary, 20), 2, colorMuted)
	}
}

func renderRoadScreen(c *Canvas, cx, cy, outerR int, nav NavBanner, reports []RoadSummary, scroll int) {
	c.DrawArc(cx, cy, outerR, 6, 1.0, colorGreen)
	c.DrawTextCentered(cy-120, "ROADSTR", 2, colorGreen)
	if nav.Active {
		c.DrawTextCentered(cy-68, strings.ToUpper(nonEmpty(nav.Maneuver, "STRAIGHT")), 3, colorWhite)
		c.DrawTextCentered(cy-18, fmt.Sprintf("%dM  ETA %dM", nav.DistanceM, nav.ETAMin), 2, colorOrange)
		if nav.Street != "" {
			c.DrawTextCentered(cy+24, truncateASCII(nav.Street, 18), 2, colorWhite)
		}
		if nav.NextStreet != "" {
			c.DrawTextCentered(cy+58, "NEXT "+truncateASCII(nav.NextStreet, 14), 2, colorMuted)
		}
		return
	}
	if len(reports) == 0 {
		c.DrawTextCentered(cy-12, "NO ROAD REPORTS", 2, colorMuted)
		return
	}
	idx := clampInt(scroll, 0, len(reports)-1)
	r := reports[idx]
	c.DrawTextCentered(cy-64, fmt.Sprintf("%d / %d  %s", idx+1, len(reports), strings.ToUpper(r.Geohash)), 2, colorMuted)
	c.DrawTextCentered(cy-20, truncateASCII(strings.ToUpper(r.Category), 15), 3, colorOrange)
	c.DrawTextCentered(cy+28, fmt.Sprintf("SCORE %+d  %s", r.Score, strings.ToUpper(r.Remaining)), 2, colorWhite)
	if r.Detail != "" {
		c.DrawTextCentered(cy+64, truncateASCII(r.Detail, 20), 2, colorMuted)
	}
}

func renderSettingsScreen(c *Canvas, cx, cy, outerR int, power PowerSnapshot, cfg OSConfig) {
	c.DrawArc(cx, cy, outerR, 6, float64(power.ActiveBrightPct)/100.0, colorOrange)
	c.DrawTextCentered(cy-132, "SETTINGS", 2, colorOrange)
	c.DrawTextCentered(cy-106, fmt.Sprintf("SWIPE: BRIGHTNESS %d%%", power.ActiveBrightPct), 2, colorWhite)
	drawWatchButton(c, cx, cy-56, 240, "HAPTICS "+watchToggleLabel(!cfg.HapticsMuted), true)
	drawWatchButton(c, cx, cy+45, 240, "AUTO SLEEP "+watchToggleLabel(cfg.AutoSuspend), true)
}

func drawPageDots(c *Canvas, cx, y, active, total int) {
	if total <= 1 {
		return
	}
	spacing := 16
	startX := cx - (total-1)*spacing/2
	for i := 0; i < total; i++ {
		col := colorSurface
		r := 3
		if i == active {
			col = colorOrange
			r = 4
		}
		c.FillCircle(startX+i*spacing, y, r, col)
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
		fmt.Fprintf(out, "UI: screen=%s scroll=%d overlay=%v(%s) nav=%v road=%d call=%s\n",
			snap.Screen, snap.ScrollIndex, snap.OverlayActive, snap.OverlayKind, snap.NavActive, snap.RoadCount, snap.CallState)
		return nil
	}
	switch args[0] {
	case "screen":
		if len(args) != 2 {
			return errors.New("usage: ui screen <home|alerts|workout|media|road|settings>")
		}
		scr, err := parseWatchScreen(args[1])
		if err != nil {
			return err
		}
		if err := rt.ui.SetScreen(scr); err != nil {
			return err
		}
		fmt.Fprintf(out, "UI screen=%s\n", scr)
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
		return errors.New("usage: ui status | ui screen <home|alerts|workout|media|road|settings> | ui render <output.ppm>")
	}
}
