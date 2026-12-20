//go:build linux

package main

import (
	"errors"
	"fmt"
	"time"
)

// Quick Settings. Every tile is bound to a real service through the registry
// below; a tile exists only when its backend does (no decorative controls).
//
// A toggle's displayed state is always read back from the service, never from
// the tap: a request goes PENDING, the backend runs off the UI lock, and the
// tile then shows whatever the service reports. A failed request leaves the old
// state in place, flags the tile and raises a toast; an unanswered one times out
// the same way.

const (
	qsPendingTimeout = 4 * time.Second
	qsErrorShown     = 2500 * time.Millisecond
	qsBrightMin      = 5
	qsBrightMax      = 100
	qsBrightEvery    = 40 * time.Millisecond // coalesced hardware updates while dragging
)

type qsDef struct {
	id       string
	labelKey string
	icon     IconID
	action   bool

	// visible says whether the backend exists on this unit.
	visible func(c *sceneCtx) bool
	// on is the state reported by the service.
	on func(c *sceneCtx) bool
	// apply asks the service for the wanted state; it runs outside the UI lock.
	apply func(u *WatchUIShell, want bool) error
	// confirm may return a dialog to show before applying want.
	confirm func(c *sceneCtx, want bool) *modalSpec
	// run is the tap of an action tile (outside the UI lock).
	run func(u *WatchUIShell)
	// long is the long-press target (outside the UI lock); nil = none.
	long func(u *WatchUIShell)
}

type qsPending struct {
	want  bool
	until uiTime
}

type qsState struct {
	pending    map[string]qsPending
	errUntil   map[string]uiTime
	brightDrag bool
	brightVal  int    // value shown while the finger is on the slider
	brightLast uiTime // last hardware update during the drag
}

func (q *qsState) init() {
	if q.pending == nil {
		q.pending = map[string]qsPending{}
		q.errUntil = map[string]uiTime{}
	}
}

func sensorOn(d *frameData, feature byte) bool  { return d.sensors.EnabledMask&feature != 0 }
func sensorHas(d *frameData, feature byte) bool { return d.sensors.SupportedMask&feature != 0 }

func (u *WatchUIShell) updateConfig(fn func(c *OSConfig)) (OSConfig, error) {
	if u.rt == nil || u.rt.store == nil {
		return OSConfig{}, errors.New("no state store")
	}
	return u.rt.store.UpdateConfig(func(c *OSConfig) error { fn(c); return nil })
}

// applyPowerConfig pushes a stored configuration into the power manager and
// the backlight (the saver and the brightness slider both need it at once).
func (u *WatchUIShell) applyPowerConfig(cfg OSConfig) {
	if u.rt == nil || u.rt.power == nil {
		return
	}
	pc := cfg.toPowerConfig()
	u.rt.power.ApplyConfig(pc)
	_ = u.rt.power.SetActiveBrightness(pc.ActiveBrightness)
}

// qsRegistry is filled in init: the tap handlers refer back to the shell, and a
// package-level initialiser would make that an initialisation cycle.
var qsRegistry []qsDef

func init() { qsRegistry = qsDefs() }

func qsDefs() []qsDef {
	return []qsDef{
		{
			id: "haptics", labelKey: "qs.haptics", icon: IconVibration,
			visible: func(c *sceneCtx) bool { return c.u.rt != nil && c.u.rt.haptics != nil },
			on:      func(c *sceneCtx) bool { return !c.d.cfg.HapticsMuted },
			apply: func(u *WatchUIShell, want bool) error {
				cfg, err := u.updateConfig(func(c *OSConfig) { c.HapticsMuted = !want })
				if err == nil && u.rt.haptics != nil {
					u.rt.haptics.SetEnabled(!cfg.HapticsMuted)
				}
				return err
			},
			long: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked("settings/sound", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "dnd", labelKey: "qs.dnd", icon: IconDND,
			visible: func(c *sceneCtx) bool { return c.u.rt != nil && c.u.rt.store != nil },
			on:      func(c *sceneCtx) bool { return c.d.cfg.DoNotDisturb },
			apply: func(u *WatchUIShell, want bool) error {
				_, err := u.updateConfig(func(c *OSConfig) { c.DoNotDisturb = want })
				return err
			},
			long: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked("settings/notifications", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "autobright", labelKey: "qs.autobright", icon: IconAutoBrightness,
			visible: func(c *sceneCtx) bool { return sensorHas(c.d, sensorFeatureAutoBright) },
			on:      func(c *sceneCtx) bool { return sensorOn(c.d, sensorFeatureAutoBright) },
			apply: func(u *WatchUIShell, want bool) error {
				if u.rt == nil || u.rt.sensors == nil {
					return errors.New("no sensor service")
				}
				return u.rt.sensors.SetFeature(sensorFeatureAutoBright, want)
			},
			long: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked("settings/display", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "saver", labelKey: "qs.saver", icon: IconBatterySaver,
			visible: func(c *sceneCtx) bool { return c.u.rt != nil && c.u.rt.store != nil && c.u.rt.power != nil },
			on:      func(c *sceneCtx) bool { return c.d.cfg.BatterySaver },
			apply: func(u *WatchUIShell, want bool) error {
				cfg, err := u.updateConfig(func(c *OSConfig) { c.BatterySaver = want })
				if err == nil {
					u.applyPowerConfig(cfg)
				}
				return err
			},
			long: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked("settings/battery", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "autosleep", labelKey: "qs.autosleep", icon: IconSleep,
			visible: func(c *sceneCtx) bool { return c.u.rt != nil && c.u.rt.store != nil && c.u.rt.power != nil },
			on:      func(c *sceneCtx) bool { return c.d.cfg.AutoSuspend },
			confirm: autoSleepOffDialog,
			apply: func(u *WatchUIShell, want bool) error {
				cfg, err := u.updateConfig(func(c *OSConfig) { c.AutoSuspend = want })
				if err == nil {
					u.rt.power.ApplyConfig(cfg.toPowerConfig())
				}
				return err
			},
			long: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked("settings/display", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "gps", labelKey: "qs.gps", icon: IconGPS,
			visible: func(c *sceneCtx) bool { return sensorHas(c.d, sensorFeatureGNSS) },
			on:      func(c *sceneCtx) bool { return sensorOn(c.d, sensorFeatureGNSS) },
			apply: func(u *WatchUIShell, want bool) error {
				if u.rt == nil || u.rt.sensors == nil {
					return errors.New("no sensor service")
				}
				return u.rt.sensors.SetFeature(sensorFeatureGNSS, want)
			},
			confirm: func(c *sceneCtx, want bool) *modalSpec {
				if want || c.d.workout == nil {
					return nil
				}
				return &modalSpec{title: c.t("qs.gps.off.title"), body: c.t("qs.gps.off.body"), confirm: c.t("qs.gps.off.confirm"), cancel: c.t("common.cancel"), danger: true}
			},
			long: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked("settings/location", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "touchlock", labelKey: "qs.touchlock", icon: IconTouchLock, action: true,
			visible: func(c *sceneCtx) bool { return true },
			run: func(u *WatchUIShell) {
				u.with(func() {
					u.closeSheetLocked(false)
					u.touchLocked = true
					u.arena.cancel()
					u.toastLocked(tr(u.langLocked(), "touchlock.on"), false)
				})
			},
			long: func(u *WatchUIShell) { u.with(func() { u.toastLocked(tr(u.langLocked(), "touchlock.how"), false) }) },
		},
		{
			id: "flashlight", labelKey: "qs.flashlight", icon: IconFlashlight, action: true,
			visible: func(c *sceneCtx) bool { return c.u.rt != nil && c.u.rt.power != nil },
			run: func(u *WatchUIShell) {
				u.with(func() { u.pushLocked(routeApps+"flashlight", true); u.closeSheetLocked(false) })
			},
		},
		{
			id: "power", labelKey: "qs.power", icon: IconPower, action: true,
			visible: func(c *sceneCtx) bool { return true },
			run:     func(u *WatchUIShell) { u.with(func() { u.pushLocked(routePower, true); u.closeSheetLocked(false) }) },
		},
	}
}

// qsTileState maps the service state and any request in flight to the look of a tile.
func (c *sceneCtx) qsTileState(def *qsDef) (st tileState, on bool) {
	q := &c.u.qs
	q.init()
	on = def.on != nil && def.on(c)
	if p, ok := q.pending[def.id]; ok {
		if c.now < p.until {
			return tilePending, on
		}
		// The backend never answered: give up, show the confirmed state, flag it.
		delete(q.pending, def.id)
		q.errUntil[def.id] = c.now + qsErrorShown
	}
	if until, ok := q.errUntil[def.id]; ok {
		if c.now < until {
			return tileError, on
		}
		delete(q.errUntil, def.id)
	}
	if on {
		return tileOn, on
	}
	return tileOff, on
}

// qsTap returns the tap handler of a tile.
func (c *sceneCtx) qsTap(def *qsDef) func() {
	u := c.u
	if def.action {
		return func() { def.run(u) }
	}
	return func() {
		u.mu.Lock()
		u.qs.init()
		if _, busy := u.qs.pending[def.id]; busy {
			u.mu.Unlock() // a request is already in flight: ignore repeats
			return
		}
		sc := u.newCtxLocked()
		want := !(def.on != nil && def.on(sc))
		if def.confirm != nil {
			if m := def.confirm(sc, want); m != nil {
				m.onConfirm = func() { u.runToggle(def, want) }
				u.showModalLocked(m)
				u.mu.Unlock()
				return
			}
		}
		u.mu.Unlock()
		u.runToggle(def, want)
	}
}

// runToggle marks the tile pending, runs the backend off the lock (in the
// background on the watch, inline in tests) and records the outcome.
func (u *WatchUIShell) runToggle(def *qsDef, want bool) {
	u.mu.Lock()
	u.qs.init()
	if _, busy := u.qs.pending[def.id]; busy {
		u.mu.Unlock()
		return
	}
	u.qs.pending[def.id] = qsPending{want: want, until: u.clk() + qsPendingTimeout}
	u.dirty = true
	u.mu.Unlock()
	run := func() {
		err := def.apply(u, want)
		u.mu.Lock()
		delete(u.qs.pending, def.id)
		if err != nil {
			u.qs.errUntil[def.id] = u.clk() + qsErrorShown
			u.toastLocked(fmt.Sprintf("%s: %s", tr(u.langLocked(), def.labelKey), tr(u.langLocked(), "qs.failed")), true)
		}
		u.dirty = true
		u.mu.Unlock()
		u.requestRender()
	}
	if u.async.Load() {
		go run()
	} else {
		run()
	}
}

// ---- brightness ------------------------------------------------------------

func brightnessCap(cfg OSConfig) int {
	if cfg.BatterySaver {
		return batterySaverMaxActive
	}
	return qsBrightMax
}

// brightnessShown is the value on the slider: the finger's while dragging,
// otherwise what the configuration holds (capped by the saver).
func (c *sceneCtx) brightnessShown() int {
	if c.u.qs.brightDrag {
		return c.u.qs.brightVal
	}
	v := c.d.cfg.ActiveBrightness
	return clampInt(v, qsBrightMin, brightnessCap(c.d.cfg))
}

// brightnessItem is the slider row. Dragging coalesces hardware updates and
// writes the configuration once, when the finger lifts.
func (c *sceneCtx) brightnessItem(r Rect) *uiItem {
	u := c.u
	cfg := c.d.cfg
	hi := brightnessCap(cfg)
	v := c.brightnessShown()
	valueW := c.m.TextWidth(tsLabelNum, "100%")
	l, rr := sliderGeometry(c.m, r, true, valueW)
	it := &uiItem{
		id: "brightness", kind: kSlider, r: r, enabled: true, slide: true, icon: IconBrightness,
		frac: fracOf(v, qsBrightMin, qsBrightMax), value: fmt.Sprintf("%d%%", v), trackL: l, trackR: rr,
		auto: sensorOn(c.d, sensorFeatureAutoBright) && sensorHas(c.d, sensorFeatureAutoBright) && !u.qs.brightDrag,
	}
	it.change = func(f float64, final bool) {
		val := clampInt(qsBrightMin+int(f*float64(qsBrightMax-qsBrightMin)+0.5), qsBrightMin, hi)
		u.qs.brightDrag = !final
		u.qs.brightVal = val
		now := u.clk()
		if final || now-u.qs.brightLast >= qsBrightEvery {
			u.qs.brightLast = now
			u.queueLocked(func() {
				if u.rt != nil && u.rt.power != nil {
					_ = u.rt.power.SetActiveBrightness(val)
				}
			})
		}
		if final {
			u.queueLocked(func() { u.finishBrightness(val) })
		}
		u.dirty = true
	}
	return it
}

// finishBrightness persists the chosen value, switches adaptive brightness off
// (a manual choice overrides it) and restores the real hardware value if the
// write failed.
func (u *WatchUIShell) finishBrightness(val int) {
	var failed bool
	if u.rt != nil && u.rt.store != nil {
		cfg, err := u.updateConfig(func(c *OSConfig) { c.ActiveBrightness = val })
		if err != nil {
			failed = true
		} else {
			u.applyPowerConfig(cfg)
		}
	}
	if u.rt != nil && u.rt.sensors != nil && u.rt.sensors.IsFeatureEnabled(sensorFeatureAutoBright) {
		if snap := u.rt.sensors.Snapshot(); snap.SupportedMask&sensorFeatureAutoBright != 0 {
			_ = u.rt.sensors.SetFeature(sensorFeatureAutoBright, false)
		}
	}
	u.mu.Lock()
	u.qs.brightDrag = false
	if failed {
		u.toastLocked(tr(u.langLocked(), "qs.brightfail"), true)
	}
	u.dirty = true
	u.mu.Unlock()
}

// ---- the sheet -------------------------------------------------------------

func (c *sceneCtx) quickSettingsScene() *uiScene {
	u, m, d := c.u, c.m, c.d
	sc := &uiScene{id: "qs", opaque: true, indicator: true}
	headerH := c.dp(128)
	sc.vp = Rect{0, headerH, m.W, m.H - headerH - c.dp(66)}
	sc.sc = u.navS.scroller("qs")

	// ---- fixed header: time, battery, phone, settings gear ----
	timeText := formatClock(d.now, d.cfg.Clock12h)
	if d.cfg.Clock12h {
		timeText += " " + ampm(d.now)
	}
	row := Rect{0, c.dp(76), m.W, c.dp(46)}
	span := m.FitRect(row.Y, row.H, c.dp(14))
	gear := c.dp(46)
	linkText := c.t("qs.nophone")
	linkOn := false
	if d.linked {
		linkText, linkOn = c.t("qs.phone"), true
	}
	chipH := c.dp(38)
	batW := c.dp(30) + m.TextWidth(tsSmall, batteryText(d.power)) + c.dp(26)
	linkW := c.dp(30) + m.TextWidth(tsSmall, linkText) + c.dp(26)
	total := batW + c.dp(8) + linkW + c.dp(8) + gear
	x := span.CX() - total/2
	chipY := row.CY() - chipH/2
	sc.items = append(sc.items,
		&uiItem{id: "qs-bat", kind: kChip, fixed: true, r: Rect{x, chipY, batW, chipH}, icon: batteryIcon(d.power), label: batteryText(d.power), on: d.power.Battery.Charging, danger: d.power.Battery.Present && d.power.Battery.Critical()},
		// Without a phone the chip is the way to pair one.
		&uiItem{id: "qs-link", kind: kChip, fixed: true, enabled: !linkOn, r: Rect{x + batW + c.dp(8), chipY, linkW, chipH}, icon: IconCompanion, label: linkText, on: linkOn,
			tap: func() {
				if linkOn {
					return
				}
				u.with(func() { u.pushLocked(routeSettings, false); u.pushLocked(routePair, true); u.closeSheetLocked(false) })
			}},
		&uiItem{id: "qs-settings", kind: kIconBtn, fixed: true, enabled: true, primary: true, icon: IconSettings, r: Rect{x + batW + linkW + c.dp(16), row.CY() - gear/2, gear, gear},
			tap: func() { u.with(func() { u.pushLocked(routeSettings, true); u.closeSheetLocked(false) }) }},
		&uiItem{id: "qs-close", kind: kIconBtn, fixed: true, enabled: true, icon: IconChevronUp, r: Rect{m.W/2 - c.dp(26), m.H - c.dp(62), c.dp(52), c.dp(48)}, tap: func() { u.with(func() { u.closeSheetLocked(true) }) }},
	)
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.p.TextAligned(dc.m, Rect{ox, oy + c.dp(24), m.W, c.dp(46)}, timeText, tsTitle, dc.th.TextPrimary, AlignCenter)
	}

	// ---- scrolling content: brightness, then the tiles ----
	var tiles []*qsDef
	for i := range qsRegistry {
		def := &qsRegistry[i]
		if def.visible == nil || def.visible(c) {
			tiles = append(tiles, def)
		}
	}
	for pass := 0; pass < 2; pass++ {
		b := newListBuilder(m, c.th, sc.vp, sc.sc.off)
		b.row(c.dp(72), func(r Rect) *uiItem { return c.brightnessItem(r) })
		b.gap(8)
		tileH := c.dp(78)
		for i := 0; i < len(tiles); i += 2 {
			a := tiles[i]
			var bdef *qsDef
			if i+1 < len(tiles) {
				bdef = tiles[i+1]
			}
			mk := func(def *qsDef) func(Rect) *uiItem {
				if def == nil {
					return nil
				}
				return func(r Rect) *uiItem { return c.tileItem(def, r) }
			}
			if bdef == nil { // a lone tile takes the whole row
				b.row(tileH, func(r Rect) *uiItem { return c.tileItem(a, r) })
			} else {
				b.pair(tileH, 8, mk(a), mk(bdef))
			}
			b.gap(8)
		}
		before := sc.sc.off
		sc.contentH = b.contentHeight()
		sc.sc.setMax(float64(sc.contentH - sc.vp.H))
		if sc.sc.off != before {
			continue
		}
		sc.items = append(sc.items, b.items...)
		break
	}
	return sc
}

func (c *sceneCtx) tileItem(def *qsDef, r Rect) *uiItem {
	st, on := c.qsTileState(def)
	target := 0.0
	if on {
		target = 1
	}
	it := &uiItem{
		id: "qs-" + def.id, kind: kTile, r: r, label: c.t(def.labelKey), icon: def.icon, action: def.action,
		enabled: st != tileUnavailable, state: st, on: on, mix: c.u.mixFor("qs-"+def.id, target),
	}
	it.tap = c.qsTap(def)
	if def.long != nil {
		it.long = func() { def.long(c.u) }
	}
	return it
}

// autoSleepOffDialog asks before auto sleep is turned off: it is what lets the
// watch last a day, and a stray tap in the shade must not cost the battery.
// Turning it on needs no question. The same dialog guards the Settings row.
func autoSleepOffDialog(c *sceneCtx, want bool) *modalSpec {
	if want {
		return nil
	}
	return &modalSpec{
		title:   c.t("qs.autosleep.off.title"),
		body:    c.t("qs.autosleep.off.body"),
		confirm: c.t("qs.autosleep.off.confirm"),
		cancel:  c.t("common.cancel"),
		danger:  true,
	}
}
