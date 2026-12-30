//go:build linux

package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Settings. Every row changes something real: a stored preference the shell,
// the power manager or a sensor acts on. Nothing here is a placeholder; where a
// backend is missing on this unit the row is not shown (or is shown disabled
// with a reason). Preferences persist through StateStore.UpdateConfig and the
// theme follows them live.

// setConfig applies a configuration change and refreshes the UI. It runs in
// tap handlers (outside the UI lock). An error becomes a toast; the old value
// stays on screen because the next frame reads the stored configuration.
func (u *WatchUIShell) setConfig(fn func(c *OSConfig), after func(cfg OSConfig)) {
	cfg, err := u.updateConfig(fn)
	if err != nil {
		u.with(func() { u.toastLocked(tr(u.langLocked(), "settings.savefail"), true) })
		return
	}
	if after != nil {
		after(cfg)
	}
	u.with(func() {})
}

type settingsPage struct {
	route string
	title string // i18n key
	icon  IconID
	build func(c *sceneCtx, b *listBuilder)
	show  func(c *sceneCtx) bool
}

var settingsPages []settingsPage

func init() {
	settingsPages = []settingsPage{
		// First: the phone is what the watch is for, and pairing used to be the
		// twelfth of thirteen icons.
		{"settings/pair", "set.pair", IconCompanion, nil, nil},
		{"settings/display", "set.display", IconBrightness, (*sceneCtx).pageDisplay, nil},
		{"settings/appearance", "set.appearance", IconPalette, (*sceneCtx).pageAppearance, nil},
		{"settings/sound", "set.sound", IconVibration, (*sceneCtx).pageSound, nil},
		{"settings/notifications", "set.notifications", IconNotifications, (*sceneCtx).pageNotifications, nil},
		{"settings/battery", "set.battery", IconBattery, (*sceneCtx).pageBattery, nil},
		{"settings/input", "set.input", IconTouchLock, (*sceneCtx).pageInput, nil},
		{"settings/tiles", "set.tiles", IconWatchFaces, (*sceneCtx).pageTiles, nil},
		{"settings/apps", "set.apps", IconApps, (*sceneCtx).pageApps, func(c *sceneCtx) bool { return len(c.installedApps()) > 0 }},
		{"settings/location", "set.location", IconGPS, (*sceneCtx).pageSensors, func(c *sceneCtx) bool { return c.d.sensors.SupportedMask != 0 }},
		{"settings/nfc", "set.nfc", IconNFC, (*sceneCtx).pageNFC, nil},
		{"settings/storage", "set.storage", IconStorage, (*sceneCtx).pageStorage, nil},
		{"settings/privacy", "set.privacy", IconPrivacy, (*sceneCtx).pagePrivacy, nil},
		{"settings/about", "set.about", IconDeviceInfo, (*sceneCtx).pageAbout, nil},
	}
}

func (c *sceneCtx) settingsScene(route string) *uiScene {
	if route == routeSettings {
		var cells []gridCell
		for _, pg := range settingsPages {
			if pg.show != nil && !pg.show(c) {
				continue
			}
			name := c.t(pg.title + ".short") // under an icon there is room for a word
			if name == pg.title+".short" {
				name = c.t(pg.title)
			}
			cells = append(cells, gridCell{id: "nav-" + pg.route, icon: pg.icon, label: name,
				tap: func() { c.u.with(func() { c.u.pushLocked(pg.route, true) }) }})
		}
		return c.gridScene(route, c.t("app.settings"), true, cells)
	}
	if route == "settings/accent" {
		return c.accentScene()
	}
	if route == routeLanguage {
		return c.languageScene()
	}
	if strings.HasPrefix(route, routeAppInfo) && c.u.rt != nil {
		return c.appInfoScene(route)
	}
	if route == routePair {
		return c.pairScene()
	}
	for _, pg := range settingsPages {
		if pg.route == route {
			pg := pg
			return c.listScene(route, c.t(pg.title), true, func(b *listBuilder) { pg.build(c, b) })
		}
	}
	return c.listScene(route, c.t("common.unavailable"), true, func(b *listBuilder) {})
}

// ---- row helpers -----------------------------------------------------------

func (c *sceneCtx) navItem(route string, icon IconID, label, sub string, r Rect) *uiItem {
	u := c.u
	return &uiItem{id: "nav-" + route, kind: kRow, r: r, enabled: true, icon: icon, label: label, sub: sub, trail: trChevron,
		tap: func() { u.with(func() { u.pushLocked(route, true) }) }}
}

// switchRow is a labelled switch bound to a configuration flag.
func (c *sceneCtx) switchRow(b *listBuilder, id string, icon IconID, label, sub string, on bool, set func(cfg *OSConfig, on bool), after func(OSConfig)) {
	u := c.u
	b.row(c.dp(76), func(r Rect) *uiItem {
		return &uiItem{id: id, kind: kRow, r: r, enabled: true, icon: icon, label: label, sub: sub, trail: trSwitch, on: on,
			mix: u.mixFor(id, boolF(on)), tap: func() { u.setConfig(func(cf *OSConfig) { set(cf, !on) }, after) }}
	})
	b.gap(8)
}

// valueRow shows the current value of a setting; a tap steps to the next one.
func (c *sceneCtx) valueRow(b *listBuilder, id string, icon IconID, label, value string, next func()) {
	b.row(c.dp(76), func(r Rect) *uiItem {
		it := &uiItem{id: id, kind: kRow, r: r, enabled: next != nil, icon: icon, label: label, value: value}
		if next != nil {
			it.tap = next
			it.trail = trValue
		}
		return it
	})
	b.gap(8)
}

func (c *sceneCtx) infoRow(b *listBuilder, label, value string) {
	b.row(c.dp(68), func(r Rect) *uiItem { return &uiItem{kind: kRow, r: r, label: label, value: value} })
	b.gap(6)
}

func (c *sceneCtx) note(b *listBuilder, text string) {
	lines := c.m.Wrap(tsCaption, text, c.m.FitRect(c.dp(150), c.dp(30), c.dp(40)).W, 6)
	b.row(len(lines)*c.m.LineHeight(tsCaption)+c.dp(10), func(r Rect) *uiItem {
		return &uiItem{kind: kText, r: r, lines: lines, small: true}
	})
}

// ---- Display ---------------------------------------------------------------

type timeoutPreset struct {
	dim, off, suspend int
	key               string
}

var timeoutPresets = []timeoutPreset{
	{3, 5, 8, "timeout.short"},
	{8, 15, 18, "timeout.normal"},
	{15, 30, 33, "timeout.long"},
	{30, 60, 63, "timeout.verylong"},
}

func timeoutIndex(cfg OSConfig) int {
	best, bestD := 0, math.MaxInt
	for i, p := range timeoutPresets {
		if d := abs(p.off - cfg.ScreenOffTimeoutSec); d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

func (c *sceneCtx) pageDisplay(b *listBuilder) {
	u, d := c.u, c.d
	b.row(c.dp(76), func(r Rect) *uiItem { return c.brightnessItem(r) })
	b.gap(8)
	if sensorHas(d, sensorFeatureAutoBright) {
		c.toggleSensorRow(b, "set-autobright", IconAutoBrightness, c.t("qs.autobright"), sensorFeatureAutoBright)
	}
	c.valueRow(b, "set-timeout", IconSleep, c.t("set.timeout"), c.t(timeoutPresets[timeoutIndex(d.cfg)].key), func() {
		p := timeoutPresets[(timeoutIndex(d.cfg)+1)%len(timeoutPresets)]
		u.setConfig(func(cf *OSConfig) {
			cf.DimTimeoutSec, cf.ScreenOffTimeoutSec, cf.SuspendTimeoutSec = p.dim, p.off, p.suspend
		},
			func(cfg OSConfig) {
				if u.rt != nil && u.rt.power != nil {
					u.rt.power.ApplyConfig(cfg.toPowerConfig())
				}
			})
	})
	applyAutoSleep := func(cfg OSConfig) {
		if u.rt != nil && u.rt.power != nil {
			u.rt.power.ApplyConfig(cfg.toPowerConfig())
		}
	}
	b.row(c.dp(76), func(r Rect) *uiItem {
		on := d.cfg.AutoSuspend
		return &uiItem{id: "set-autosleep", kind: kRow, r: r, enabled: true, icon: IconSleep, label: c.t("qs.autosleep"),
			sub: c.t("set.autosleep.sub"), trail: trSwitch, on: on, mix: u.mixFor("set-autosleep", boolF(on)),
			tap: func() {
				if m := autoSleepOffDialog(c, !on); m != nil {
					// Turning it off is asked first (and only lasts an hour).
					m.onConfirm = func() {
						u.setConfig(func(cf *OSConfig) { cf.AutoSuspend = false }, applyAutoSleep)
					}
					u.mu.Lock()
					u.showModalLocked(m)
					u.mu.Unlock()
					return
				}
				u.setConfig(func(cf *OSConfig) { cf.AutoSuspend = true }, applyAutoSleep)
			}}
	})
	b.gap(8)
	c.note(b, c.t("set.display.note"))
}

// toggleSensorRow switches a sensor feature through its service.
func (c *sceneCtx) toggleSensorRow(b *listBuilder, id string, icon IconID, label string, feature byte) {
	u, d := c.u, c.d
	on := sensorOn(d, feature)
	b.row(c.dp(76), func(r Rect) *uiItem {
		return &uiItem{id: id, kind: kRow, r: r, enabled: true, icon: icon, label: label, trail: trSwitch, on: on, mix: u.mixFor(id, boolF(on)),
			tap: func() {
				if u.rt == nil || u.rt.sensors == nil {
					return
				}
				if err := u.rt.sensors.SetFeature(feature, !on); err != nil {
					u.with(func() { u.toastLocked(label+": "+tr(u.langLocked(), "qs.failed"), true) })
					return
				}
				u.with(func() {})
			}}
	})
	b.gap(8)
}

// ---- Appearance ------------------------------------------------------------

var textScaleSteps = []float64{0.85, 1.0, 1.15, 1.3, 1.5}

func nearestScale(v float64) int {
	best, bestD := 1, math.MaxFloat64
	for i, s := range textScaleSteps {
		if d := math.Abs(s - v); d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

func (c *sceneCtx) pageAppearance(b *listBuilder) {
	u, d := c.u, c.d
	th := c.th
	b.row(c.dp(80), func(r Rect) *uiItem {
		it := c.navItem("settings/accent", IconPalette, c.t("set.accent"), accentText(c.lang, th.AccentHex), r)
		it.col = th.Accent
		return it
	})
	b.gap(8)
	idx := nearestScale(th.TextScale)
	c.valueRow(b, "set-textsize", IconTextSize, c.t("set.textsize"), fmt.Sprintf("%d%%", int(math.Round(textScaleSteps[idx]*100))), func() {
		next := textScaleSteps[(idx+1)%len(textScaleSteps)]
		u.setConfig(func(cf *OSConfig) { cf.TextScale = next }, nil)
	})
	c.switchRow(b, "set-contrast", IconAccessibility, c.t("set.contrast"), c.t("set.contrast.sub"), d.cfg.HighContrast,
		func(cf *OSConfig, on bool) { cf.HighContrast = on }, nil)
	c.switchRow(b, "set-motion", IconWatchFaces, c.t("set.reducedmotion"), c.t("set.reducedmotion.sub"), d.cfg.UIReducedMotion,
		func(cf *OSConfig, on bool) { cf.UIReducedMotion = on }, nil)
	c.switchRow(b, "set-12h", IconClock, c.t("set.clock12h"), "", d.cfg.Clock12h,
		func(cf *OSConfig, on bool) { cf.Clock12h = on }, nil)
	b.row(c.dp(76), func(r Rect) *uiItem {
		it := c.navItem(routeLanguage, IconLanguage, c.t("set.language"), languageName(c.lang), r)
		it.id = "set-language"
		return it
	})
	b.gap(8)
	b.row(c.dp(76), func(r Rect) *uiItem {
		return &uiItem{id: "set-resetlook", kind: kButton, r: r, enabled: true, small: true, icon: IconRestart, label: c.t("set.resetlook"),
			tap: func() {
				u.with(func() {
					u.showModalLocked(&modalSpec{title: c.t("set.resetlook.title"), body: c.t("set.resetlook.body"), confirm: c.t("set.resetlook"), cancel: c.t("common.cancel"),
						onConfirm: func() {
							u.setConfig(func(cf *OSConfig) {
								cf.AccentColor, cf.TextScale = defaultAccentHex, 1
								cf.HighContrast, cf.UIReducedMotion = false, false
							}, nil)
						}})
				})
			}}
	})
}

func languageName(code string) string {
	for _, l := range uiLanguages {
		if l.Code == code {
			return l.Name
		}
	}
	return code
}

// languageScene lists the languages, each in its own words: somebody who cannot
// read the one in use still finds theirs.
func (c *sceneCtx) languageScene() *uiScene {
	u := c.u
	return c.listScene(routeLanguage, c.t("set.language"), true, func(b *listBuilder) {
		for _, l := range uiLanguages {
			l := l
			b.row(c.dp(64), func(r Rect) *uiItem {
				on := l.Code == c.lang
				icon := IconNone
				if on {
					icon = IconCheck
				}
				return &uiItem{id: "lang-" + l.Code, kind: kButton, r: r, enabled: true, primary: on, icon: icon, label: l.Name,
					tap: func() { u.setConfig(func(cf *OSConfig) { cf.Language = l.Code }, nil) }}
			})
			b.gap(8)
		}
	})
}

// accentScene is the accent picker: sixteen presets, a hue slider for a custom
// colour, a live preview and a reset. Applying is immediate and persistent, so
// the whole screen is the preview.
func (c *sceneCtx) accentScene() *uiScene {
	u, d, th, m := c.u, c.d, c.th, c.m
	return c.listScene("settings/accent", c.t("set.accent"), true, func(b *listBuilder) {
		b.row(c.dp(150), func(r Rect) *uiItem {
			return &uiItem{kind: kPreview, r: r, label: c.t("set.preview")}
		})
		b.gap(10)
		per := 4
		for i := 0; i < len(accentPresets); i += per {
			end := min(i+per, len(accentPresets))
			row := accentPresets[i:end]
			rect, ok := b.place(c.dp(64))
			if !ok {
				continue
			}
			gap := c.dp(8)
			sw := (rect.W - gap*(per-1)) / per
			for j, p := range row {
				p := p
				x := rect.X + j*(sw+gap)
				b.add(&uiItem{id: "swatch-" + p.Hex, kind: kSwatch, r: Rect{x, rect.Y, sw, rect.H}, enabled: true, col: p.RGB(), label: accentText(c.lang, p.Hex),
					selected: strings.EqualFold(th.AccentHex, p.Hex),
					tap: func() {
						u.setConfig(func(cf *OSConfig) { cf.AccentColor = p.Hex }, nil)
					}})
			}
			b.gap(8)
		}
		hue := hueOf(th.Accent)
		b.row(c.dp(76), func(r Rect) *uiItem {
			l, rr := sliderGeometry(m, r, true, m.TextWidth(tsLabelNum, "360"))
			it := &uiItem{id: "accent-hue", kind: kSlider, r: r, enabled: true, slide: true, icon: IconPalette, frac: hue / 360, value: fmt.Sprintf("%d", int(hue)), trackL: l, trackR: rr}
			it.change = func(f float64, final bool) {
				col := hsvToRGB(f*360, 0.85, 1)
				hex := fmt.Sprintf("#%02X%02X%02X", col.R, col.G, col.B)
				u.queueLocked(func() {
					if final {
						u.setConfig(func(cf *OSConfig) { cf.AccentColor = hex }, nil)
					}
				})
				u.previewAccent = hex // follows the finger without touching storage
				u.previewUntil = u.clk() + time.Minute
				if final {
					u.previewUntil = u.clk() + 800*time.Millisecond
				}
				u.dirty = true
			}
			return it
		})
		b.gap(8)
		b.row(c.dp(70), func(r Rect) *uiItem {
			return &uiItem{id: "accent-reset", kind: kButton, r: r, enabled: !strings.EqualFold(d.cfg.AccentColor, defaultAccentHex) && d.cfg.AccentColor != "",
				small: true, icon: IconRestart, label: c.t("set.accent.reset"),
				tap: func() { u.setConfig(func(cf *OSConfig) { cf.AccentColor = defaultAccentHex }, nil) }}
		})
	})
}

// hueOf returns the HSV hue (0..360) of a colour.
func hueOf(c RGB) float64 {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	if mx == mn {
		return 0
	}
	d := mx - mn
	var h float64
	switch mx {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h
}

func hsvToRGB(h, s, v float64) RGB {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	c := v * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	mm := v - c
	var r, g, b float64
	switch int(h / 60) {
	case 0:
		r, g, b = c, x, 0
	case 1:
		r, g, b = x, c, 0
	case 2:
		r, g, b = 0, c, x
	case 3:
		r, g, b = 0, x, c
	case 4:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return RGB{uint8(math.Round((r + mm) * 255)), uint8(math.Round((g + mm) * 255)), uint8(math.Round((b + mm) * 255))}
}

// ---- Sound & haptics -------------------------------------------------------

func (c *sceneCtx) pageSound(b *listBuilder) {
	u, d := c.u, c.d
	c.switchRow(b, "set-haptics", IconVibration, c.t("qs.haptics"), c.t("set.haptics.sub"), !d.cfg.HapticsMuted,
		func(cf *OSConfig, on bool) { cf.HapticsMuted = !on },
		func(cfg OSConfig) {
			if u.rt != nil && u.rt.haptics != nil {
				u.rt.haptics.SetEnabled(!cfg.HapticsMuted)
			}
		})
	if u.rt != nil && u.rt.haptics != nil && !d.cfg.HapticsMuted {
		c.note(b, c.t("set.haptics.level"))
		b.row(c.dp(76), c.hapticStrengthItem)
		b.gap(8)
		b.row(c.dp(70), func(r Rect) *uiItem {
			return &uiItem{id: "set-haptictest", kind: kButton, r: r, enabled: true, small: true, icon: IconVibration, label: c.t("set.haptics.test"),
				tap: func() { go func() { _ = u.rt.haptics.Play(HapticComment, 0) }() }}
		})
		b.gap(8)
	}
	c.note(b, c.t("set.sound.note"))
}

// hapticStrengthItem is the vibration strength slider, in steps of 5%. Lifting
// the finger saves the value and plays a notification at that strength.
func (c *sceneCtx) hapticStrengthItem(r Rect) *uiItem {
	u := c.u
	v := u.hapticDrag
	if v == 0 {
		v = c.d.cfg.hapticsStrength()
	}
	l, rr := sliderGeometry(c.m, r, true, c.m.TextWidth(tsLabelNum, "100%"))
	it := &uiItem{id: "set-hapticlevel", kind: kSlider, r: r, enabled: true, slide: true, icon: IconVibration,
		frac: fracOf(v, minHapticsStrength, 100), value: fmt.Sprintf("%d%%", v), trackL: l, trackR: rr}
	it.change = func(f float64, final bool) {
		val := clampInt(int(math.Round((minHapticsStrength+f*(100-minHapticsStrength))/5))*5, minHapticsStrength, 100)
		u.hapticDrag = val
		u.dirty = true
		if !final {
			return
		}
		u.queueLocked(func() {
			u.setConfig(func(cf *OSConfig) { cf.HapticsStrength = val }, func(cfg OSConfig) {
				u.rt.haptics.SetStrength(cfg.hapticsStrength())
				go func() { _ = u.rt.haptics.Play(HapticComment, 0) }()
			})
			u.with(func() { u.hapticDrag = 0 })
		})
	}
	return it
}

// ---- Notifications ---------------------------------------------------------

func (c *sceneCtx) pageNotifications(b *listBuilder) {
	d := c.d
	c.switchRow(b, "set-dnd", IconDND, c.t("qs.dnd"), c.t("set.dnd.sub"), d.cfg.DoNotDisturb,
		func(cf *OSConfig, on bool) { cf.DoNotDisturb = on }, nil)
	c.callsRows(b)
	b.header(c.t("set.fx"))
	c.switchRow(b, "set-fx", IconZap, c.t("set.fx.on"), c.t("set.fx.sub"), !d.cfg.FxDisabled,
		func(cf *OSConfig, on bool) { cf.FxDisabled = !on }, nil)
	c.switchRow(b, "set-fx-motion", IconWatchFaces, c.t("set.fx.reduced"), "", d.cfg.FxReducedMotion,
		func(cf *OSConfig, on bool) { cf.FxReducedMotion = on }, nil)
	c.switchRow(b, "set-fx-flash", IconBrightness, c.t("set.fx.noflash"), "", d.cfg.FxNoFlash,
		func(cf *OSConfig, on bool) { cf.FxNoFlash = on }, nil)
	c.switchRow(b, "set-fx-scale", IconZap, c.t("set.fx.noscale"), c.t("set.fx.noscale.sub"), d.cfg.FxDisableSatsScaling,
		func(cf *OSConfig, on bool) { cf.FxDisableSatsScaling = on }, nil)
	c.switchRow(b, "set-fx-hide", IconPrivacy, c.t("set.fx.hideamount"), c.t("set.fx.hideamount.sub"), d.cfg.FxHideZapAmount,
		func(cf *OSConfig, on bool) { cf.FxHideZapAmount = on }, nil)
}

// ---- Battery ---------------------------------------------------------------

func (c *sceneCtx) pageBattery(b *listBuilder) {
	u, d := c.u, c.d
	c.infoRow(b, c.t("set.battery.level"), batteryText(d.power))
	state := c.t("tile.battery.discharging")
	if d.power.Battery.Charging {
		state = c.t("tile.battery.charging")
	}
	c.infoRow(b, c.t("set.battery.state"), state)
	c.switchRow(b, "set-saver", IconBatterySaver, c.t("qs.saver"), c.t("set.saver.sub"), d.cfg.BatterySaver,
		func(cf *OSConfig, on bool) { cf.BatterySaver = on },
		func(cfg OSConfig) { u.applyPowerConfig(cfg) })
	c.switchRow(b, "set-suspendcharge", IconCharging, c.t("set.suspendcharge"), c.t("set.suspendcharge.sub"), d.cfg.SuspendWhileCharging,
		func(cf *OSConfig, on bool) { cf.SuspendWhileCharging = on },
		func(cfg OSConfig) {
			if u.rt != nil && u.rt.power != nil {
				u.rt.power.ApplyConfig(cfg.toPowerConfig())
			}
		})
}

// ---- Input -----------------------------------------------------------------

var crownModes = []string{crownOff, crownLow, crownNormal, crownHigh}

func (c *sceneCtx) pageInput(b *listBuilder) {
	u, d := c.u, c.d
	mode := d.cfg.CrownMode
	if mode == "" {
		mode = crownOff
	}
	c.valueRow(b, "set-crown", IconTouchLock, c.t("set.crown"), c.t("crown."+mode), func() {
		next := crownModes[0]
		for i, m := range crownModes {
			if m == mode {
				next = crownModes[(i+1)%len(crownModes)]
			}
		}
		u.setConfig(func(cf *OSConfig) { cf.CrownMode = next }, nil)
	})
	c.note(b, c.t("set.crown.note"))
	c.note(b, c.t("set.buttons.note"))
}

// ---- Tiles -----------------------------------------------------------------

func (c *sceneCtx) pageTiles(b *listBuilder) {
	d := c.d
	for _, k := range tileKinds {
		k := k
		on := tileEnabled(d.cfg, k)
		c.switchRow(b, "set-tile-"+k, tileIcon(k), c.t("tile."+k), "", on, func(cf *OSConfig, want bool) {
			var out []string
			for _, off := range cf.TilesOff {
				if off != k {
					out = append(out, off)
				}
			}
			if !want {
				out = append(out, k)
			}
			cf.TilesOff = out
		}, nil)
	}
	c.note(b, c.t("set.tiles.note"))
}

func tileIcon(k string) IconID {
	switch k {
	case "activity":
		return IconSteps
	case "heart":
		return IconHeartRate
	case "media":
		return IconMusic
	case "workout":
		return IconWorkout
	case "navigation":
		return IconNavigation
	case "battery":
		return IconBattery
	case "alarm":
		return IconAlarms
	}
	return IconWatchFaces
}

// ---- Sensors & location ----------------------------------------------------

func (c *sceneCtx) pageSensors(b *listBuilder) {
	d := c.d
	if sensorHas(d, sensorFeatureHR) {
		c.toggleSensorRow(b, "set-hr", IconHeartRate, c.t("set.hr"), sensorFeatureHR)
		c.heartAlertRows(b)
	}
	if sensorHas(d, sensorFeatureSteps) {
		c.toggleSensorRow(b, "set-steps", IconSteps, c.t("set.steps"), sensorFeatureSteps)
	}
	if sensorHas(d, sensorFeatureGNSS) {
		c.toggleSensorRow(b, "set-gps", IconGPS, c.t("qs.gps"), sensorFeatureGNSS)
		fix := c.t("workout.gps.none")
		if d.sensors.HasGNSSFix {
			fix = fmt.Sprintf(c.t("workout.gps.fix"), d.sensors.GNSSSatellites)
		}
		c.infoRow(b, c.t("set.gps.state"), fix)
	}
	c.note(b, c.t("set.sensors.note"))
}

// heartHighSteps and heartLowSteps are the choices of the heart-rate alert
// limits; -1 is off.
var (
	heartHighSteps = []int{100, 110, 120, 130, 140, 150, -1}
	heartLowSteps  = []int{30, 35, 40, 45, 50, -1}
)

func nextHeartStep(steps []int, cur int) int {
	for i, v := range steps {
		if v == cur {
			return steps[(i+1)%len(steps)]
		}
	}
	return steps[0]
}

// callsRows: calls on the watch (Bluetooth hands-free), the phone they come
// from, and pairing it.
func (c *sceneCtx) callsRows(b *listBuilder) {
	u, d := c.u, c.d
	b.header(c.t("set.calls"))
	c.switchRow(b, "set-calls", IconCall, c.t("set.calls.on"), c.t("set.calls.sub"), d.cfg.PhoneCalls,
		func(cf *OSConfig, on bool) { cf.PhoneCalls = on }, func(OSConfig) {
			if u.rt != nil {
				go u.rt.applyPhoneCalls()
			}
		})
	if !d.cfg.PhoneCalls {
		return
	}
	cl := currentClassic()
	st := btStatus{}
	if cl != nil {
		st = cl.Status()
	}
	value := c.t("calls.status.none")
	switch {
	case st.Pairing:
		value = c.t("calls.status.pairing")
	case st.HFP:
		value = c.t("calls.status.ready")
	case st.Connected:
		value = c.t("calls.status.linking")
	case st.Paired != "":
		value = c.t("calls.status.away")
	}
	c.valueRow(b, "set-calls-phone", IconCompanion, c.t("calls.phone"), value, func() {
		if cl == nil {
			return
		}
		cl.StartPairing()
		lang := c.lang
		u.with(func() { u.toastLocked(tr(lang, "calls.pair.hint"), false) })
	})
	if st.Paired != "" {
		b.row(c.dp(66), func(r Rect) *uiItem {
			return &uiItem{id: "set-calls-forget", kind: kButton, enabled: cl != nil, danger: true, small: true, icon: IconTrash,
				label: c.t("calls.forget"), r: r, tap: func() {
					if cl != nil {
						cl.Forget()
					}
				}}
		})
		b.gap(8)
	}
	c.note(b, c.t("calls.note"))
}

// heartAlertRows are the switches of the heart alerts: irregular rhythm, and
// a heart rate staying above or below a limit while the wearer is still.
func (c *sceneCtx) heartAlertRows(b *listBuilder) {
	u, d := c.u, c.d
	c.switchRow(b, "set-rhythm", IconHeart, c.t("set.rhythm"), c.t("set.rhythm.sub"), !d.cfg.HeartRhythmOff,
		func(cf *OSConfig, on bool) { cf.HeartRhythmOff = !on }, nil)
	limit := func(v int) string {
		if v <= 0 {
			return c.t("common.off")
		}
		return fmt.Sprintf("%d %s", v, c.t("tile.bpm"))
	}
	high, low := d.cfg.heartHighLimit(), d.cfg.heartLowLimit()
	c.valueRow(b, "set-hr-high", IconHeartRate, c.t("set.hr.high"), limit(high), func() {
		cur := high
		if cur == 0 {
			cur = -1
		}
		next := nextHeartStep(heartHighSteps, cur)
		u.setConfig(func(cf *OSConfig) { cf.HeartHighBPM = next }, nil)
	})
	c.valueRow(b, "set-hr-low", IconHeartRate, c.t("set.hr.low"), limit(low), func() {
		cur := low
		if cur == 0 {
			cur = -1
		}
		next := nextHeartStep(heartLowSteps, cur)
		u.setConfig(func(cf *OSConfig) { cf.HeartLowBPM = next }, nil)
	})
	c.note(b, c.t("set.heart.note"))
}

// ---- Storage, Privacy, About ----------------------------------------------

func (c *sceneCtx) pageStorage(b *listBuilder) {
	u := c.u
	rep := c.d.storage
	if rep == nil && u.rt != nil && u.rt.quota != nil {
		r := u.rt.quota.Report()
		rep = &r
	}
	if rep == nil {
		b.row(c.dp(160), func(r Rect) *uiItem {
			return &uiItem{kind: kEmpty, r: r, icon: IconStorage, label: c.t("common.unavailable")}
		})
		return
	}
	c.infoRow(b, c.t("set.storage.used"), formatBytes(rep.TotalUsedBytes))
	c.infoRow(b, c.t("set.storage.budget"), formatBytes(rep.TotalBudgetBytes))
	for _, cat := range rep.Categories {
		c.infoRow(b, strings.Title(cat.Category), formatBytes(cat.UsedBytes))
	}
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

func (c *sceneCtx) pagePrivacy(b *listBuilder) {
	u := c.u
	net := c.t("set.privacy.off")
	if u.rt != nil && u.rt.privacy != nil && u.rt.privacy.DirectNetworkAllowed() {
		net = c.t("set.privacy.on")
	}
	c.infoRow(b, c.t("set.privacy.network"), net)
	console := c.t("set.privacy.console.open")
	if u.rt != nil && u.rt.console != nil && u.rt.console.configured() {
		console = c.t("set.privacy.console.locked")
	}
	c.infoRow(b, c.t("set.privacy.console"), console)
	c.note(b, c.t("set.privacy.note"))
}

// pageNFC allows paying with the payment card (nfc_pay.go) and shows which
// card it is.
func (c *sceneCtx) pageNFC(b *listBuilder) {
	c.switchRow(b, "set-nfc", IconNFC, c.t("set.nfc"), "", c.d.cfg.NFC,
		func(cf *OSConfig, on bool) { cf.NFC = on }, nil)
	name := c.t("set.nfc.none")
	if c.u.rt != nil && c.u.rt.pay != nil {
		if card, ok := c.u.rt.pay.Card(); ok {
			if name = card.Name; name == "" {
				name = card.Host()
			}
		}
	}
	c.infoRow(b, c.t("set.nfc.card"), name)
	c.note(b, c.t("set.nfc.note"))
}

func (c *sceneCtx) pageAbout(b *listBuilder) {
	d := c.d
	c.infoRow(b, c.t("set.about.os"), "SpellboundOS")
	c.infoRow(b, c.t("set.about.display"), fmt.Sprintf("%d × %d", c.m.W, c.m.H))
	if d.power.BacklightAvail {
		c.infoRow(b, c.t("set.about.backlight"), d.power.BacklightName)
	}
	c.infoRow(b, c.t("set.about.theme"), fmt.Sprintf("v%d · %s", themeVersion, accentText(c.lang, c.th.AccentHex)))
	c.infoRow(b, c.t("set.about.font"), "Inter 4.0 (OFL)")
	c.note(b, c.t("set.about.note"))
}
