//go:build linux

package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Screens: the watch face, information tiles, launcher, notification centre,
// native apps, power menu and flashlight. Each builder returns a laid-out scene;
// nothing here touches hardware except inside tap handlers.

// ---- Home ------------------------------------------------------------------

// faceScene is page 0: the watch face. A custom .spellface renders itself
// through the legacy canvas path (its own palette is never recoloured); the
// default face is drawn with the design system and follows the accent.
func (c *sceneCtx) faceScene(aod bool) *uiScene {
	u, m, d := c.u, c.m, c.d
	sc := &uiScene{id: "home"}
	sc.items = append(sc.items, &uiItem{
		id: "face", kind: kText, enabled: true, r: Rect{int(m.CX - m.R), int(m.CY - m.R), int(2 * m.R), int(2 * m.R)},
		long: func() { u.with(func() { u.pushLocked(routeApps+"faces", true) }) },
	})
	face := u.face
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		cv := dc.p.Canvas()
		cv.Clear(dc.th.Background)
		if face != nil {
			data := faceData{now: d.now, battery: -1, steps: -1, heart: -1, alerts: len(d.alerts)}
			if d.power.Battery.Present {
				data.battery = d.power.Battery.Capacity
			}
			if d.sensors.HasSteps {
				data.steps = int(d.sensors.Steps)
			}
			if d.sensors.HasHeartRate {
				data.heart = int(d.sensors.HeartRateBPM)
			}
			if err := renderWatchFaceSafe(cv, face, data, aod); err != nil {
				if u.rt != nil && u.rt.logs != nil {
					u.rt.logs.Log("error", "ui-shell", "watch face failed (%v); rolling back to safe fallback", err)
				}
				go func() { _ = u.rollbackWatchFace() }()
				c.defaultFace(dc, aod)
			}
			return
		}
		c.defaultFace(dc, aod)
	}
	return sc
}

// defaultFace is the built-in face: date, large tabular time, three
// complications and a notification count. No rings, no decoration.
func (c *sceneCtx) defaultFace(dc *drawCtx, aod bool) {
	m, th, d := c.m, c.th, c.d
	p := dc.p
	cx, cy := int(m.CX), int(m.CY)
	ink, dim := th.TextPrimary, th.TextSecondary
	ox, oy := 0, 0
	if aod { // dim, no accent, shifted a few pixels so no pixel stays lit for hours
		dx, dy := aodBurnInShift(d.now)
		ox, oy = dx, dy
		// Same policy as every other always-on face: at most 35 % luminance.
		ink, dim = dimColorForAOD(th.TextPrimary), dimColorForAOD(th.TextSecondary)
	}
	timeText := formatClock(d.now, d.cfg.Clock12h)
	tw := m.TextWidth(tsClock, timeText)
	capH := m.CapHeight(tsClock)
	base := cy + capH/2 - c.dp(6) + oy
	p.Text(m, cx-tw/2+ox, base, timeText, tsClock, ink)
	if d.cfg.Clock12h {
		p.Text(m, cx+tw/2+ox+c.dp(6)-m.TextWidth(tsCaption, ampm(d.now))-c.dp(2), base+c.dp(26), ampm(d.now), tsCaption, dim)
	}
	date := formatDate(c.lang, d.now)
	p.TextAligned(m, Rect{ox, base - capH - c.dp(52) + oy, m.W, c.dp(34)}, date, tsLabel, dim, AlignCenter)
	if aod {
		return
	}
	// Complications: battery, steps, heart rate.
	y := base + c.dp(34)
	type comp struct {
		icon IconID
		text string
		col  RGB
	}
	hr, steps := "--", "--"
	if d.sensors.HasHeartRate {
		hr = fmt.Sprintf("%d", d.sensors.HeartRateBPM)
	}
	if d.sensors.HasSteps {
		steps = thousands(uint64(d.sensors.Steps))
	}
	batCol := th.TextPrimary
	switch {
	case d.power.Battery.Charging:
		batCol = th.Success
	case d.power.Battery.Present && d.power.Battery.Critical():
		batCol = th.Danger
	}
	comps := []comp{{batteryIcon(d.power), batteryText(d.power), batCol}, {IconSteps, steps, th.TextPrimary}, {IconHeartRate, hr, th.TextPrimary}}
	isz := c.dp(24)
	gap := c.dp(14)
	total := -gap
	widths := make([]int, len(comps))
	for i, cp := range comps {
		widths[i] = isz + c.dp(5) + m.TextWidth(tsBodyNum, cp.text)
		total += widths[i] + gap
	}
	x := cx - total/2
	for i, cp := range comps {
		col := cp.col
		if cp.text == "--" {
			col = th.TextDisabled
		}
		if cp.icon == IconHeartRate && !aod {
			// While a measurement runs, the heart of the face beats with it.
			now := heartNow()
			if look := liveHeartLook(th, now); look.live {
				markHeartBeating(now)
				drawHeart(dc, x+isz/2, y+isz/2, isz, look)
				x += widths[i] + gap
				continue
			}
		}
		p.Icon(cp.icon, Rect{x, y, isz, isz}, col, 255, false)
		p.Text(m, x+isz+c.dp(5), y+isz/2+m.CapHeight(tsBodyNum)/2, cp.text, tsBodyNum, col)
		x += widths[i] + gap
	}
	// Status line under the complications: navigation, queued actions or unread.
	line, lineCol := "", th.TextSecondary
	switch {
	case d.nav.Active:
		line, lineCol = fmt.Sprintf("%s · %d m", d.nav.Maneuver, d.nav.DistanceM), th.Success
	case d.queued > 0:
		line = fmt.Sprintf(tr(c.lang, "home.queued"), d.queued)
	}
	if line != "" {
		r := m.FitRect(cy+capH/2+c.dp(76), c.dp(30), c.dp(16))
		p.TextAligned(m, r, m.Ellipsize(tsCaption, line, r.W), tsCaption, lineCol, AlignCenter)
	}
	// Unread count: a small accent dot and number at the top.
	if n := len(d.alerts); n > 0 {
		txt := fmt.Sprintf("%d", n)
		w := m.TextWidth(tsSmall, txt) + c.dp(24)
		r := Rect{cx - w/2, int(m.CY-m.R) + c.dp(26), w, c.dp(30)}
		p.FillRoundRect(r, r.H/2, th.AccentMuted, 255)
		p.FillCircle(float64(r.X+c.dp(11)), float64(r.CY()), float64(c.dp(4)), th.Accent, 255)
		p.TextAligned(m, Rect{r.X + c.dp(18), r.Y, r.W - c.dp(22), r.H}, txt, tsSmall, th.TextPrimary, AlignCenter)
	}
}

// ---- tiles -----------------------------------------------------------------

func (c *sceneCtx) tileTitle(dc *drawCtx, title string) {
	dc.p.TextAligned(dc.m, dc.m.FitRect(c.dp(40), c.dp(40), c.dp(20)), title, tsLabel, dc.th.TextSecondary, AlignCenter)
}

// tileScene builds the page of one information tile. Tiles show only measured
// data: when a value is missing they say so instead of inventing one.
func (c *sceneCtx) tileScene(kind string) *uiScene {
	u, m, d, th := c.u, c.m, c.d, c.th
	sc := &uiScene{id: "tile/" + kind, opaque: true}
	cx := m.W / 2
	big := func(dc *drawCtx, y int, s string, col RGB) {
		dc.p.TextAligned(dc.m, Rect{0, y, m.W, c.dp(64)}, s, tsDisplay, col, AlignCenter)
	}
	caption := func(dc *drawCtx, y int, s string) {
		dc.p.TextAligned(dc.m, dc.m.FitRect(y, c.dp(30), c.dp(18)), s, tsBody, dc.th.TextSecondary, AlignCenter)
	}
	empty := func(icon IconID, title, sub string) {
		sc.items = append(sc.items, &uiItem{kind: kEmpty, icon: icon, label: title, sub: sub, r: m.FitRect(c.dp(150), c.dp(190), c.dp(40))})
	}
	switch kind {
	case "activity":
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			c.tileTitle(dc, c.t("tile.activity"))
			if d.sensors.HasSteps {
				dc.p.Icon(IconSteps, Rect{cx - c.dp(24), c.dp(120), c.dp(48), c.dp(48)}, th.Accent, 255, false)
				big(dc, c.dp(184), thousands(uint64(d.sensors.Steps)), th.TextPrimary)
				caption(dc, c.dp(256), c.t("tile.steps.today"))
			}
		}
		if !d.sensors.HasSteps {
			empty(IconSteps, c.t("tile.nodata"), c.t("tile.steps.hint"))
		}
	case "heart":
		on := sensorOn(d, sensorFeatureHR)
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			c.tileTitle(dc, c.t("tile.heart"))
			now := heartNow()
			if look := liveHeartLook(th, now); look.live {
				// A window runs: the heart beats at the rate it measures.
				markHeartBeating(now)
				drawHeart(dc, cx, c.dp(118), c.dp(52), look)
				value, col := "--", th.TextDisabled
				switch {
				case look.hasBPM:
					value, col = fmt.Sprintf("%.0f", look.bpm), th.TextPrimary
				case d.sensors.HasHeartRate:
					value = fmt.Sprintf("%d", d.sensors.HeartRateBPM)
				}
				big(dc, c.dp(150), value, col)
				caption(dc, c.dp(210), c.t("hrlive.measuring"))
				return
			}
			switch {
			case d.sensors.HasHeartRate:
				dc.p.Icon(IconHeartRate, Rect{cx - c.dp(22), c.dp(92), c.dp(44), c.dp(44)}, th.Danger, 255, false)
				big(dc, c.dp(140), fmt.Sprintf("%d", d.sensors.HeartRateBPM), th.TextPrimary)
				caption(dc, c.dp(200), c.t("tile.bpm"))
			case on:
				dc.p.Icon(IconHeartRate, Rect{cx - c.dp(22), c.dp(112), c.dp(44), c.dp(44)}, th.TextDisabled, 255, false)
				caption(dc, c.dp(176), c.t("health.hr.none"))
			}
		}
		if !d.sensors.HasHeartRate && !on {
			empty(IconHeartRate, c.t("tile.nodata"), c.t("tile.hr.hint"))
		}
		if on {
			sc.items = append(sc.items, c.hrNowButton("tile-hr-now", m.FitRect(m.H-c.dp(176), c.dp(66), c.dp(34))))
		}
	case "media":
		rem := d.media.Remote
		sc.chrome = func(dc *drawCtx, ox, oy int) { c.tileTitle(dc, c.t("tile.media")) }
		if rem.App == "" && rem.Capabilities == 0 {
			empty(IconMusic, c.t("media.none"), c.t("media.none.hint"))
		} else {
			c.mediaItems(sc, c.dp(120), true)
		}
	case "workout":
		sc.chrome = func(dc *drawCtx, ox, oy int) { c.tileTitle(dc, c.t("tile.workout")) }
		if w := d.workout; w != nil {
			sc.chrome = func(dc *drawCtx, ox, oy int) {
				c.tileTitle(dc, c.t("tile.workout"))
				big(dc, c.dp(150), fmt.Sprintf("%02d:%02d", w.MovingSec/60, w.MovingSec%60), th.TextPrimary)
				caption(dc, c.dp(222), workoutName(c.lang, w.Profile))
			}
		} else {
			sc.chrome = func(dc *drawCtx, ox, oy int) {
				c.tileTitle(dc, c.t("tile.workout"))
				dc.p.Icon(IconWorkout, Rect{cx - c.dp(30), c.dp(130), c.dp(60), c.dp(60)}, th.Accent, 255, false)
			}
		}
		btn := c.dp(70)
		sc.items = append(sc.items, &uiItem{id: "tile-open", kind: kButton, primary: true, enabled: true, label: c.t("tile.workout.open"),
			r: m.FitRect(m.H-c.dp(176), btn, c.dp(34)), tap: func() { u.with(func() { u.pushLocked(routeApps+"workout", true) }) }})
	case "navigation":
		nav := d.nav
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			c.tileTitle(dc, c.t("tile.navigation"))
			if nav.Active {
				dc.p.Icon(IconNavigation, Rect{cx - c.dp(28), c.dp(110), c.dp(56), c.dp(56)}, th.Accent, 255, false)
				big(dc, c.dp(172), fmt.Sprintf("%d m", nav.DistanceM), th.TextPrimary)
				caption(dc, c.dp(244), strings.Title(nav.Maneuver))
			}
		}
		if !nav.Active {
			empty(IconNavigation, c.t("road.idle"), c.t("road.idle.hint"))
		}
		sc.items = append(sc.items, &uiItem{id: "tile-road", kind: kButton, enabled: true, label: c.t("tile.road.open"),
			r: m.FitRect(m.H-c.dp(176), c.dp(70), c.dp(34)), tap: func() { u.with(func() { u.pushLocked(routeApps+"road", true) }) }})
	case "battery":
		sc.chrome = func(dc *drawCtx, ox, oy int) {
			c.tileTitle(dc, c.t("tile.battery"))
			col := th.TextPrimary
			if d.power.Battery.Charging {
				col = th.Success
			} else if d.power.Battery.Present && d.power.Battery.Critical() {
				col = th.Danger
			}
			dc.p.Icon(batteryIcon(d.power), Rect{cx - c.dp(24), c.dp(120), c.dp(48), c.dp(48)}, col, 255, false)
			big(dc, c.dp(184), batteryText(d.power), col)
			state := c.t("tile.battery.discharging")
			if d.power.Battery.Charging {
				state = c.t("tile.battery.charging")
			}
			if d.cfg.BatterySaver {
				state = c.t("tile.battery.saver")
			}
			caption(dc, c.dp(256), state)
		}
	case "alarm":
		sc.chrome = func(dc *drawCtx, ox, oy int) { c.tileTitle(dc, c.t("tile.alarm")) }
		next, ok := c.nextAlarm()
		if ok {
			sc.chrome = func(dc *drawCtx, ox, oy int) {
				c.tileTitle(dc, c.t("tile.alarm"))
				dc.p.Icon(IconAlarms, Rect{cx - c.dp(24), c.dp(120), c.dp(48), c.dp(48)}, th.Accent, 255, false)
				big(dc, c.dp(184), fmt.Sprintf("%02d:%02d", next.Hour, next.Minute), th.TextPrimary)
				if next.Label != "" {
					caption(dc, c.dp(256), next.Label)
				}
			}
		} else {
			empty(IconAlarms, c.t("tile.alarm.none"), c.t("tile.alarm.hint"))
		}
		sc.items = append(sc.items, &uiItem{id: "tile-clock", kind: kButton, enabled: true, label: c.t("tile.clock.open"),
			r: m.FitRect(m.H-c.dp(176), c.dp(70), c.dp(34)), tap: func() { u.with(func() { u.pushLocked(routeApps+"clock", true) }) }})
	}
	_ = th
	return sc
}

func (c *sceneCtx) nextAlarm() (WatchAlarm, bool) {
	if c.u.rt == nil || c.u.rt.alarms == nil {
		return WatchAlarm{}, false
	}
	var best WatchAlarm
	found := false
	nowMin := c.d.now.Hour()*60 + c.d.now.Minute()
	bestDelta := 24 * 60
	for _, a := range c.u.rt.alarms.ListAlarms() {
		if !a.Enabled {
			continue
		}
		delta := (a.Hour*60 + a.Minute - nowMin + 24*60) % (24 * 60)
		if delta < bestDelta || !found {
			best, bestDelta, found = a, delta, true
		}
	}
	return best, found
}

// ---- media -----------------------------------------------------------------

// mediaItems adds the title, state and transport controls of the phone media
// session. Controls only exist for capabilities the session reports.
func (c *sceneCtx) mediaItems(sc *uiScene, top int, compact bool) {
	u, m, d, th := c.u, c.m, c.d, c.th
	rem := d.media.Remote
	prev := sc.chrome
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		if prev != nil {
			prev(dc, ox, oy)
		}
		r := m.FitRect(top, c.dp(40), c.dp(24))
		dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsTitle, nonEmpty(rem.Title, rem.App), r.W), tsTitle, th.TextPrimary, AlignCenter)
		r = m.FitRect(top+c.dp(44), c.dp(30), c.dp(24))
		dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsBody, rem.Artist, r.W), tsBody, th.TextSecondary, AlignCenter)
		if rem.DurationSec > 0 {
			pr := m.FitRect(top+c.dp(92), c.dp(14), c.dp(50))
			drawProgressBar(dc, &uiItem{r: pr, frac: float64(rem.PositionSec) / float64(rem.DurationSec)})
		}
		src := c.t("media.source.phone")
		dc.p.TextAligned(dc.m, m.FitRect(top+c.dp(112), c.dp(26), c.dp(30)), src, tsSmall, th.TextDisabled, AlignCenter)
	}
	buttons := watchMediaButtons(rem)
	icons := [3]IconID{IconPrev, IconPlay, IconNext}
	if rem.Capabilities&MediaCapSkip != 0 && rem.Kind != MediaKindMusic {
		icons[0], icons[2] = IconSkipBack, IconSkipFwd
	}
	if rem.State == MediaStatePlaying {
		icons[1] = IconPause
	}
	by := top + c.dp(146)
	side, mid := c.dp(60), c.dp(76)
	gap := c.dp(14)
	x := m.W/2 - (side*2+mid+gap*2)/2
	for i, bt := range buttons {
		w := side
		if i == 1 {
			w = mid
		}
		h := w
		it := &uiItem{id: fmt.Sprintf("media-%d", i), kind: kIconBtn, icon: icons[i], primary: i == 1, enabled: bt.cmd != 0,
			r: Rect{x, by + (mid-h)/2, w, h}}
		if bt.cmd != 0 {
			cmd, arg := bt.cmd, bt.arg
			it.tap = func() {
				if u.rt == nil || u.rt.media == nil {
					return
				}
				if err := u.rt.media.SendRemoteCommand(cmd, arg); err != nil {
					u.with(func() { u.toastLocked(tr(u.langLocked(), "media.unavailable"), true) })
				}
			}
		}
		sc.items = append(sc.items, it)
		x += w + gap
	}
	_ = compact
}

// ---- notification centre ---------------------------------------------------

func alertIcon(category string) (IconID, bool) {
	switch category {
	case "zap":
		return IconZap, true
	case "like":
		return IconHeart, true
	case "comment", "mention":
		return IconComment, true
	}
	return IconNotifications, false
}

func (c *sceneCtx) alertAccent(category string) RGB {
	switch category {
	case "zap":
		return c.th.Accent
	case "like":
		return colorRose
	}
	return c.th.SurfaceElev
}

// alertTitle is the readable headline of an alert, in the language of the UI.
// The text itself is never altered, only labelled.
func (c *sceneCtx) alertTitle(a CachedAlert) string {
	switch a.Category {
	case "zap":
		if a.Sats > 0 && !c.d.cfg.FxHideZapAmount {
			return fmt.Sprintf("%s sats", thousands(a.Sats))
		}
		return c.t("notif.zap")
	case "like":
		return c.t("notif.like")
	case "comment":
		return c.t("notif.comment")
	case "mention":
		return c.t("notif.mention")
	}
	// A phone notification is headed by its sender (the chat, the caller),
	// then by its app; the text is the body, never the title.
	return nonEmpty(a.Author, overlayAppName(c.lang, a), a.Summary, c.t("notif.generic"))
}

func (c *sceneCtx) notificationScene() *uiScene {
	u := c.u
	if r := u.navS.sheetRoute; strings.HasPrefix(r, "dictate:") {
		var ts int64
		var idx int
		fmt.Sscanf(r, routeDictateFmt, &ts, &idx)
		for _, a := range c.d.alerts {
			if a.Timestamp.UnixNano() == ts && a.isReplyAction(idx) {
				return c.dictationScene(a, idx)
			}
		}
		go voice.Cancel()
		u.navS.sheetRoute = ""
	}
	if r := u.navS.sheetRoute; strings.HasPrefix(r, "reply:") {
		var ts int64
		var idx int
		fmt.Sscanf(r, routeReplyFmt, &ts, &idx)
		for _, a := range c.d.alerts {
			if a.Timestamp.UnixNano() == ts && a.isReplyAction(idx) {
				return c.quickReplyScene(a, idx)
			}
		}
		u.navS.sheetRoute = ""
	}
	if r := u.navS.sheetRoute; strings.HasPrefix(r, "detail:") {
		var ts int64
		fmt.Sscanf(r, "detail:%d", &ts)
		for _, a := range c.d.alerts {
			if a.Timestamp.UnixNano() == ts {
				return c.notificationDetailScene(a)
			}
		}
		u.navS.sheetRoute = "" // it was dismissed meanwhile
	}
	alerts := c.d.alerts
	sc := c.listScene("notif", c.t("notif.title"), false, func(b *listBuilder) {
		if len(alerts) == 0 {
			b.row(c.dp(200), func(r Rect) *uiItem {
				return &uiItem{kind: kEmpty, r: r, icon: IconNotifications, label: c.t("notif.empty"), sub: c.t("notif.empty.hint")}
			})
			return
		}
		// Newest first, grouped by source so a burst from one client reads as a block.
		for i := len(alerts) - 1; i >= 0; i-- {
			a := alerts[i]
			ic, _ := alertIcon(a.Category)
			// Wrap for the narrowest row (the one at the top of the list), so the
			// text fits wherever the card is scrolled to.
			narrow := c.m.FitRect(c.dp(92), c.dp(60), c.dp(10)).Inset(c.dp(6)).W - 2*c.dp(16)
			lines := c.m.Wrap(tsBody, nonEmpty(a.Summary, a.Author), narrow, 2)
			h := c.dp(16+34+6) + (len(lines)+1)*c.m.LineHeight(tsBody) + c.dp(14) // +1: the headline
			ts := a.Timestamp
			b.row(h, func(r Rect) *uiItem {
				it := &uiItem{
					id: fmt.Sprintf("notif-%d", ts.UnixNano()), kind: kCard, r: r, enabled: true, icon: ic,
					col: c.alertAccent(a.Category), label: "", sub: nonEmpty(a.SourceClient, a.Source, "Nostr"),
					value: ago(c.lang, ts, c.d.now), lines: append([]string{c.alertTitle(a)}, lines...),
				}
				it.label = "title"
				if it.id == u.navS.dismissID {
					it.r = it.r.Offset(int(u.navS.dismissDX), 0)
				}
				it.tap = func() { u.with(func() { u.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, ts.UnixNano()) }) }
				it.dismiss = func() { u.dismissAlert(ts) }
				return it
			})
			b.gap(8)
		}
		b.gap(4)
		b.row(c.dp(60), func(r Rect) *uiItem {
			return &uiItem{id: "notif-clear", kind: kButton, r: r, enabled: true, small: true, icon: IconTrash, label: c.t("notif.clear"),
				tap: func() {
					u.with(func() {
						u.showModalLocked(&modalSpec{title: c.t("notif.clear.title"), body: c.t("notif.clear.body"), confirm: c.t("notif.clear"), cancel: c.t("common.cancel"), danger: true,
							onConfirm: func() {
								if u.rt != nil && u.rt.store != nil {
									_ = u.rt.store.ClearAlerts()
								}
								u.with(func() { u.dirty = true })
							}})
					})
				}}
		})
	})
	sc.items = append(sc.items, &uiItem{id: "notif-close", kind: kIconBtn, fixed: true, enabled: true, icon: IconChevronDown,
		r: Rect{c.m.W/2 - c.dp(26), c.m.H - c.dp(66), c.dp(52), c.dp(48)}, tap: func() { u.with(func() { u.closeSheetLocked(true) }) }})
	return sc
}

// dismissAlert removes one alert from the cache (swipe away).
func (u *WatchUIShell) dismissAlert(ts time.Time) {
	if u.rt != nil && u.rt.store != nil {
		_, _ = u.rt.store.RemoveAlert(ts)
	}
	u.with(func() { u.dirty = true })
}

// notificationDetailScene shows one alert in full: wrapped, UTF-8, with the
// actions its origin supports (a phone notification's own actions and quick
// replies, a like for a Nostr event). A sideways swipe anywhere throws it
// away; the side button goes back to the list.
func (c *sceneCtx) notificationDetailScene(a CachedAlert) *uiScene {
	u, m := c.u, c.m
	sc := c.listScene("notif-detail", c.alertTitle(a), false, func(b *listBuilder) {
		meta := joinNonEmpty(" · ", overlayAppName(c.lang, a), ago(c.lang, a.Timestamp, c.d.now))
		b.row(c.dp(34), func(r Rect) *uiItem { return &uiItem{kind: kText, r: r, label: meta} })
		if a.Author != "" && a.Author != overlayAppName(c.lang, a) && a.Author != c.alertTitle(a) {
			for _, ln := range m.Wrap(tsLabel, a.Author, m.FitRect(c.dp(110), c.dp(40), c.dp(30)).W, 2) {
				ln := ln
				b.row(c.dp(40), func(r Rect) *uiItem { return &uiItem{kind: kText, r: r, label: ln} })
			}
		}
		if a.Category == "zap" && a.VerificationStatus != "" {
			b.row(c.dp(46), func(r Rect) *uiItem {
				return &uiItem{kind: kChip, r: Rect{r.CX() - c.dp(80), r.Y + c.dp(4), c.dp(160), c.dp(36)}, icon: IconPrivacy, label: a.VerificationStatus, on: a.VerificationStatus == "verified"}
			})
		}
		w := m.FitRect(c.dp(150), c.dp(40), c.dp(30)).W
		for _, ln := range m.Wrap(tsBody, a.Summary, w, 0) {
			ln := ln
			b.row(m.LineHeight(tsBody), func(r Rect) *uiItem { return &uiItem{kind: kText, r: r, label: ln} })
		}
		b.gap(10)
		if a.PhoneID != 0 {
			for i, label := range a.Actions {
				i, label := i, label
				icon, primary := IconChevronRight, false
				if a.isReplyAction(i) {
					icon, primary = IconComment, true
				}
				b.row(c.dp(64), func(r Rect) *uiItem {
					return &uiItem{id: fmt.Sprintf("notif-act-%d", i), kind: kButton, primary: primary, enabled: true, r: r, icon: icon, label: label,
						tap: func() { u.runAlertAction(a, i) }}
				})
				b.gap(8)
			}
		}
		if a.EventID != "" && a.AuthorHex != "" && u.rt != nil && u.rt.outbox != nil {
			b.row(c.dp(64), func(r Rect) *uiItem {
				return &uiItem{id: "notif-like", kind: kButton, primary: true, enabled: true, r: r, icon: IconHeart, label: c.t("notif.like.action"),
					tap: func() { u.likeAlert(a) }}
			})
		}
		b.gap(30) // the last line can be scrolled clear of the round bottom
	})
	sc.swipeAway = func() {
		u.dismissAlert(a.Timestamp)
		u.with(func() { u.navS.sheetRoute = "" })
	}
	if u.navS.dismissID == swipeAwayID(sc.id) {
		for _, it := range sc.items {
			it.r = it.r.Offset(int(u.navS.dismissDX), 0)
		}
	}
	return sc
}

// runAlertAction runs action i of a phone notification: an action that takes
// text opens the quick replies, any other runs on the phone at once.
func (u *WatchUIShell) runAlertAction(a CachedAlert, i int) {
	if a.isReplyAction(i) {
		u.with(func() { u.navS.sheetRoute = fmt.Sprintf(routeReplyFmt, a.Timestamp.UnixNano(), i) })
		return
	}
	lang := u.langSnapshot()
	if err := phoneAction(u.rt, a.PhoneID, i); err != nil {
		u.with(func() { u.toastLocked(tr(lang, "notif.phone.away"), true) })
		return
	}
	u.with(func() {
		u.toastLocked(tr(lang, "notif.sent"), false)
		u.navS.sheetRoute = ""
	})
}

// quickReplyScene offers ready-made replies to a phone notification; the
// phone sends the chosen one through the app's own reply action.
func (c *sceneCtx) quickReplyScene(a CachedAlert, idx int) *uiScene {
	u := c.u
	return c.listScene("notif-reply", c.t("notif.reply.title"), false, func(b *listBuilder) {
		// Dictation first: it is the reply that says what the wearer means.
		b.row(c.dp(66), func(r Rect) *uiItem {
			return &uiItem{id: "reply-dictate", kind: kButton, primary: true, enabled: true, r: r,
				icon: IconMic, label: c.t("dict.button"), tap: func() { u.startDictation(a, idx) }}
		})
		b.gap(12)
		for i, text := range quickReplies(c.lang) {
			i, text := i, text
			lines := c.m.Wrap(tsBody, text, c.m.FitRect(c.dp(150), c.dp(40), c.dp(40)).W, 2)
			h := c.dp(20) + len(lines)*c.m.LineHeight(tsBody)
			b.row(max(h, c.dp(60)), func(r Rect) *uiItem {
				return &uiItem{id: fmt.Sprintf("reply-%d", i), kind: kButton, enabled: true, r: r, label: text,
					tap: func() { u.sendQuickReply(a, idx, text) }}
			})
			b.gap(8)
		}
		b.gap(30)
	})
}

// startDictation opens the dictation screen and starts listening.
func (u *WatchUIShell) startDictation(a CachedAlert, idx int) {
	lang := u.langSnapshot()
	if err := voice.Start(phoneSender(u.rt), a.PhoneID, idx, lang); err != nil {
		key := "notif.phone.away"
		if errors.Is(err, errDictationBusy) {
			key = "dict.err.busy"
		}
		u.with(func() { u.toastLocked(tr(lang, key), true) })
		return
	}
	u.with(func() { u.navS.sheetRoute = fmt.Sprintf(routeDictateFmt, a.Timestamp.UnixNano(), idx) })
}

// dictationScene: the microphone listening, what the phone heard so far, and
// then the text to send or to say again.
func (c *sceneCtx) dictationScene(a CachedAlert, idx int) *uiScene {
	u, m, th := c.u, c.m, c.th
	v := voice.View()
	sc := &uiScene{id: "notif-dictate", opaque: true, keepGoing: v.Phase >= dictPreparing && v.Phase <= dictWaiting}
	cx := m.W / 2
	textTop, textBottom := c.dp(214), m.H-c.dp(186)
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		r := dc.m.FitRect(c.dp(34), c.dp(40), c.dp(8))
		dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsLabel, nonEmpty(a.Author, c.t("dict.title")), r.W), tsLabel, th.TextPrimary, AlignCenter)
		disc, iconCol, icon := th.Surface, th.TextDisabled, IconMic
		radius := float64(c.dp(44))
		caption := ""
		switch v.Phase {
		case dictPreparing:
			caption = c.t("dict.preparing")
		case dictListening:
			disc, iconCol = th.Accent, th.OnAccent
			radius *= 1 + 0.35*v.Level
			caption = c.t("dict.listening")
		case dictWaiting:
			caption = c.t("dict.writing")
		case dictFailed:
			icon, iconCol = IconMicOff, th.Danger
			caption = c.t(nonEmpty(v.Err, "dict.err.recognizer"))
		}
		cy := float64(c.dp(130))
		if v.Phase != dictDone {
			dc.p.FillCircle(float64(cx), cy, radius, disc, 255)
			s := c.dp(40)
			dc.p.Icon(icon, Rect{cx - s/2, int(cy) - s/2, s, s}, iconCol, 255, false)
		}
		text, ts, col := v.Partial, tsBody, th.TextSecondary
		top := textTop
		if v.Phase == dictDone {
			text, ts, col, top = v.Final, tsBody, th.TextPrimary, c.dp(90)
		} else if caption != "" {
			r := dc.m.FitRect(c.dp(184), dc.m.LineHeight(tsSmall), c.dp(30))
			dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsSmall, caption, r.W), tsSmall, th.TextSecondary, AlignCenter)
		}
		if v.Phase == dictFailed {
			text = ""
		}
		for _, ln := range wrapInCircle(dc.m, ts, text, top, textBottom, c.dp(26)) {
			dc.p.TextAligned(dc.m, ln.r, ln.text, ts, col, AlignCenter)
		}
	}
	main := m.FitRect(m.H-c.dp(176), c.dp(66), c.dp(34))
	second := Rect{cx - c.dp(80), m.H - c.dp(100), c.dp(160), c.dp(52)}
	switch v.Phase {
	case dictPreparing, dictListening:
		sc.items = append(sc.items, &uiItem{id: "dict-done", kind: kButton, primary: v.Phase == dictListening,
			enabled: v.Phase == dictListening, icon: IconCheck, label: c.t("dict.done"), r: main, tap: func() { voice.Finish() }})
	case dictDone:
		sc.items = append(sc.items,
			&uiItem{id: "dict-send", kind: kButton, primary: true, enabled: true, icon: IconCheck, label: c.t("dict.send"), r: main,
				tap: func() {
					if text, ok := voice.Take(); ok {
						u.sendQuickReply(a, idx, text)
					}
				}},
			&uiItem{id: "dict-retry", kind: kButton, enabled: true, small: true, icon: IconRestart, label: c.t("dict.retry"), r: second,
				tap: func() { voice.Cancel(); u.startDictation(a, idx) }})
	case dictFailed:
		sc.items = append(sc.items, &uiItem{id: "dict-retry", kind: kButton, primary: true, enabled: true, icon: IconRestart,
			label: c.t("dict.retry"), r: main, tap: func() { voice.Cancel(); u.startDictation(a, idx) }})
	}
	return sc
}

// sendQuickReply sends text as the reply to action idx of a.
func (u *WatchUIShell) sendQuickReply(a CachedAlert, idx int, text string) {
	lang := u.langSnapshot()
	if err := phoneReply(u.rt, a.PhoneID, idx, text); err != nil {
		u.with(func() { u.toastLocked(tr(lang, "notif.phone.away"), true) })
		return
	}
	u.with(func() {
		u.toastLocked(tr(lang, "notif.reply.sent"), false)
		u.navS.sheetRoute = ""
	})
}

// likeAlert queues a NIP-25 reaction for the event behind an alert.
func (u *WatchUIShell) likeAlert(a CachedAlert) {
	lang := u.langSnapshot()
	if u.rt == nil || u.rt.outbox == nil {
		return
	}
	if _, err := u.rt.outbox.Enqueue(PendingAction{
		Kind: "reaction", TargetEventID: a.EventID, TargetAuthorHex: a.AuthorHex, Content: "+",
	}); err != nil {
		if u.rt.logs != nil {
			u.rt.logs.Log("warn", "ui-shell", "queue reaction failed: %v", err)
		}
		u.with(func() { u.toastLocked(tr(lang, "notif.like.failed"), true) })
		return
	}
	if u.rt.haptics != nil {
		_ = u.rt.haptics.Play(HapticTick, 0)
	}
	u.with(func() { u.toastLocked(tr(lang, "notif.like.queued"), false) })
}

// ---- launcher --------------------------------------------------------------

type launcherApp struct {
	id    string
	label string
	icon  IconID
	route string
	show  func(c *sceneCtx) bool
}

func (c *sceneCtx) launcherApps() []launcherApp {
	always := func(*sceneCtx) bool { return true }
	return []launcherApp{
		{"clock", "app.clock", IconClock, routeApps + "clock", always},
		{"workout", "app.workouts", IconWorkout, routeApps + "workout", always},
		{"health", "app.health", IconHeartRate, routeApps + "health", always},
		{"media", "app.music", IconMusic, routeApps + "media", always},
		{"road", "app.roadstr", IconMapPin, routeApps + "road", always},
		{"faces", "app.faces", IconWatchFaces, routeApps + "faces", always},
		{"flashlight", "app.flashlight", IconFlashlight, routeApps + "flashlight", func(c *sceneCtx) bool { return c.u.rt != nil && c.u.rt.power != nil }},
		{"settings", "app.settings", IconSettings, routeSettings, always},
	}
}

func (c *sceneCtx) launcherScene() *uiScene {
	u := c.u
	apps := c.launcherApps()
	open := func(a launcherApp) func() {
		return func() {
			u.with(func() {
				u.pushLocked(a.route, true)
				u.touchRecent(a.id)
			})
		}
	}
	return c.listScene("launcher", c.t("launcher.title"), false, func(b *listBuilder) {
		// Recently used first, then the rest in their fixed order; nothing is hidden.
		ordered := u.orderedApps(apps)
		for _, a := range ordered {
			if a.show != nil && !a.show(c) {
				continue
			}
			a := a
			if c.d.cfg.LauncherGrid {
				continue
			}
			b.row(c.dp(72), func(r Rect) *uiItem {
				return &uiItem{id: "app-" + a.id, kind: kRow, r: r, enabled: true, icon: a.icon, label: c.t(a.label), trail: trChevron, tap: open(a)}
			})
			b.gap(8)
		}
		if c.d.cfg.LauncherGrid {
			var vis []launcherApp
			for _, a := range ordered {
				if a.show == nil || a.show(c) {
					vis = append(vis, a)
				}
			}
			for i := 0; i < len(vis); i += 2 {
				a := vis[i]
				var other *launcherApp
				if i+1 < len(vis) {
					o := vis[i+1]
					other = &o
				}
				mk := func(a launcherApp) func(Rect) *uiItem {
					return func(r Rect) *uiItem {
						return &uiItem{id: "app-" + a.id, kind: kTile, action: true, enabled: true, r: r, icon: a.icon, label: c.t(a.label), tap: open(a)}
					}
				}
				var right func(Rect) *uiItem
				if other != nil {
					right = mk(*other)
				}
				b.pair(c.dp(92), 10, mk(a), right)
				b.gap(10)
			}
		}
	})
}

// orderedApps puts recently used apps first (most recent first), then the rest.
func (u *WatchUIShell) orderedApps(apps []launcherApp) []launcherApp {
	var out []launcherApp
	seen := map[string]bool{}
	for _, id := range u.recent {
		for _, a := range apps {
			if a.id == id && !seen[id] {
				out = append(out, a)
				seen[id] = true
			}
		}
	}
	for _, a := range apps {
		if !seen[a.id] {
			out = append(out, a)
		}
	}
	return out
}

func (u *WatchUIShell) touchRecent(id string) {
	rest := []string{id}
	for _, r := range u.recent {
		if r != id && len(rest) < 3 {
			rest = append(rest, r)
		}
	}
	u.recent = rest
}

// ---- apps ------------------------------------------------------------------

func workoutName(lang string, p WorkoutProfile) string { return workoutDisplayName(lang, p) }

// workoutMenuScene is the exercise menu: every type the watch can record, in
// sections, one tap to start. A line at the top leads to the other apps.
func (c *sceneCtx) workoutMenuScene() *uiScene {
	u := c.u
	return c.listScene("workout-menu", c.t("app.workouts"), true, func(b *listBuilder) {
		b.row(c.dp(64), func(r Rect) *uiItem {
			return &uiItem{id: "wk-apps", kind: kRow, r: r, enabled: true, label: c.t("workout.all_apps"), trail: trChevron,
				tap: func() { u.with(func() { u.pushLocked(routeLauncher, true) }) }}
		})
		b.gap(6)
		for _, g := range workoutGroups {
			b.header(workoutGroupTitle(c.lang, g))
			for _, k := range workoutExerciseGroup(g) {
				k := k
				b.row(c.dp(66), func(r Rect) *uiItem {
					return &uiItem{id: "wk-" + string(k.Profile), kind: kRow, r: r, enabled: true, icon: k.Icon, label: workoutDisplayName(c.lang, k.Profile),
						tap: func() { u.startWorkout(k.Profile) }}
				})
				b.gap(6)
			}
		}
	})
}

// startWorkout begins recording a workout of the given type.
func (u *WatchUIShell) startWorkout(p WorkoutProfile) {
	if u.rt == nil || u.rt.workouts == nil {
		u.with(func() { u.toastLocked(tr(u.langLocked(), "workout.error"), true) })
		return
	}
	if _, err := u.rt.workouts.Start(p, ""); err != nil {
		u.with(func() { u.toastLocked(tr(u.langLocked(), "workout.error"), true) })
		return
	}
	u.with(func() { u.dirty = true })
}

func (c *sceneCtx) workoutScene() *uiScene {
	u, m, d, th := c.u, c.m, c.d, c.th
	w := d.workout
	if w == nil {
		return c.workoutMenuScene()
	}
	sc := &uiScene{id: "app/workout", opaque: true}
	cx := m.W / 2
	paused := w.State == "paused"
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		state := workoutName(c.lang, w.Profile)
		col := th.TextSecondary
		if paused {
			state, col = c.t("workout.paused"), th.Warning
		}
		dc.p.TextAligned(dc.m, m.FitRect(c.dp(40), c.dp(34), c.dp(24)), state, tsLabel, col, AlignCenter)
		dc.p.TextAligned(dc.m, Rect{0, c.dp(82), m.W, c.dp(86)}, fmt.Sprintf("%02d:%02d", w.MovingSec/60, w.MovingSec%60), tsClock, th.TextPrimary, AlignCenter)
		hr := "--"
		if d.sensors.HasHeartRate {
			hr = fmt.Sprintf("%d", d.sensors.HeartRateBPM)
		}
		dist := fmt.Sprintf("%.2f km", w.DistanceM/1000)
		r := m.FitRect(c.dp(176), c.dp(40), c.dp(30))
		half := r.W / 2
		dc.p.Icon(IconHeartRate, Rect{r.X + half/2 - c.dp(46), r.Y + c.dp(6), c.dp(26), c.dp(26)}, th.Danger, 255, false)
		dc.p.Text(m, r.X+half/2-c.dp(16), r.CY()+m.CapHeight(tsLabelNum)/2, hr, tsLabelNum, th.TextPrimary)
		dc.p.TextAligned(dc.m, Rect{r.X + half, r.Y, half, r.H}, dist, tsLabelNum, th.TextPrimary, AlignCenter)
		gps := c.t("workout.gps.none")
		gcol := th.TextDisabled
		if d.sensors.HasGNSSFix {
			gps, gcol = fmt.Sprintf(c.t("workout.gps.fix"), d.sensors.GNSSSatellites), th.Success
		}
		dc.p.TextAligned(dc.m, m.FitRect(c.dp(224), c.dp(28), c.dp(30)), gps, tsSmall, gcol, AlignCenter)
	}
	bw := c.dp(124)
	y := c.dp(262)
	label, icon := c.t("workout.pause"), IconPause
	if paused {
		label, icon = c.t("workout.resume"), IconPlay
	}
	sc.items = append(sc.items,
		&uiItem{id: "wk-toggle", kind: kButton, primary: true, enabled: true, icon: icon, label: label, small: true, r: Rect{cx - bw - c.dp(6), y, bw, c.dp(70)},
			tap: func() {
				var err error
				if paused {
					err = u.rt.workouts.Resume()
				} else {
					err = u.rt.workouts.Pause()
				}
				if err != nil {
					u.with(func() { u.toastLocked(tr(u.langLocked(), "workout.error"), true) })
				}
			}},
		&uiItem{id: "wk-finish", kind: kButton, enabled: true, icon: IconClose, label: c.t("workout.finish"), small: true, r: Rect{cx + c.dp(6), y, bw, c.dp(70)},
			tap: func() {
				u.with(func() {
					u.showModalLocked(&modalSpec{title: c.t("workout.finish.title"), body: c.t("workout.finish.body"), confirm: c.t("workout.finish"), cancel: c.t("workout.keep"),
						onConfirm: func() {
							if _, err := u.rt.workouts.Finish(); err != nil {
								u.with(func() { u.toastLocked(tr(u.langLocked(), "workout.error"), true) })
								return
							}
							u.with(func() { u.toastLocked(tr(u.langLocked(), "workout.saved"), false) })
						}})
				})
			}},
	)
	sc.items = append(sc.items, c.backPill(func() { u.backAction() }))
	sc.keepGoing = true // the elapsed time changes every second
	return sc
}

func (c *sceneCtx) mediaScene() *uiScene {
	u, m, th := c.u, c.m, c.th
	sc := &uiScene{id: "app/media", opaque: true}
	rem := c.d.media.Remote
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.p.TextAligned(dc.m, m.FitRect(c.dp(32), c.dp(40), c.dp(24)), c.t("app.music"), tsLabel, th.TextSecondary, AlignCenter)
	}
	if rem.App == "" && rem.Capabilities == 0 {
		sc.items = append(sc.items, &uiItem{kind: kEmpty, icon: IconMusic, label: c.t("media.none"), sub: c.t("media.none.hint"), r: m.FitRect(c.dp(130), c.dp(200), c.dp(40))})
	} else {
		c.mediaItems(sc, c.dp(100), false)
	}
	sc.items = append(sc.items, c.backPill(func() { u.backAction() }))
	return sc
}

func (c *sceneCtx) roadScene() *uiScene {
	u, m, th := c.u, c.m, c.th
	nav := c.d.nav
	if !nav.Active {
		reports := c.d.roads
		if len(reports) == 0 {
			sc := &uiScene{id: "app/road", opaque: true}
			sc.chrome = func(dc *drawCtx, ox, oy int) {
				dc.p.TextAligned(dc.m, m.FitRect(c.dp(32), c.dp(40), c.dp(24)), c.t("app.roadstr"), tsLabel, th.TextSecondary, AlignCenter)
			}
			sc.items = append(sc.items, &uiItem{kind: kEmpty, icon: IconMapPin, label: c.t("road.idle"), sub: c.t("road.idle.hint"), r: m.FitRect(c.dp(130), c.dp(200), c.dp(40))})
			sc.items = append(sc.items, c.backPill(func() { u.backAction() }))
			return sc
		}
		return c.listScene("app/road", c.t("app.roadstr"), true, func(b *listBuilder) {
			for i, r := range reports {
				r := r
				b.row(c.dp(96), func(rc Rect) *uiItem {
					return &uiItem{id: fmt.Sprintf("road-%d", i), kind: kCard, r: rc, icon: IconMapPin, sub: strings.ToUpper(r.Geohash), value: r.Remaining,
						lines: []string{strings.Title(r.Category), fmt.Sprintf(c.t("road.score"), r.Score)}, label: "title"}
				})
				b.row(c.dp(60), func(rc Rect) *uiItem {
					half := rc.W/2 - c.dp(5)
					_ = half
					return &uiItem{id: fmt.Sprintf("road-still-%d", i), kind: kButton, small: true, enabled: r.ReportID != "", r: Rect{rc.X, rc.Y, rc.W/2 - c.dp(5), rc.H},
						label: c.t("road.still"), tap: func() { u.voteRoad(r, true) }}
				})
				// "gone" shares the row with "still there".
				if last := len(b.items) - 1; last >= 0 {
					prev := b.items[last]
					b.add(&uiItem{id: fmt.Sprintf("road-gone-%d", i), kind: kButton, small: true, enabled: r.ReportID != "",
						r: Rect{prev.r.Right() + c.dp(10), prev.r.Y, prev.r.W, prev.r.H}, label: c.t("road.gone"), tap: func() { u.voteRoad(r, false) }})
				}
				b.gap(10)
			}
		})
	}
	sc := &uiScene{id: "app/road", opaque: true}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		cx := m.W / 2
		arrow := c.dp(96)
		dc.p.Icon(IconNavigation, Rect{cx - arrow/2, c.dp(46), arrow, arrow}, th.Accent, 255, false)
		dc.p.TextAligned(dc.m, Rect{0, c.dp(150), m.W, c.dp(70)}, fmt.Sprintf("%d m", nav.DistanceM), tsDisplay, th.TextPrimary, AlignCenter)
		r := m.FitRect(c.dp(222), c.dp(36), c.dp(26))
		dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsLabel, nonEmpty(nav.Street, strings.Title(nav.Maneuver)), r.W), tsLabel, th.TextPrimary, AlignCenter)
		if nav.NextStreet != "" {
			r = m.FitRect(c.dp(258), c.dp(30), c.dp(26))
			dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsBody, c.t("road.next")+" "+nav.NextStreet, r.W), tsBody, th.TextSecondary, AlignCenter)
		}
		eta := fmt.Sprintf(c.t("road.eta"), nav.ETAMin)
		gps := c.t("workout.gps.none")
		if c.d.sensors.HasGNSSFix {
			gps = fmt.Sprintf(c.t("workout.gps.fix"), c.d.sensors.GNSSSatellites)
		}
		r = m.FitRect(c.dp(296), c.dp(28), c.dp(40))
		dc.p.TextAligned(dc.m, r, joinNonEmpty(" · ", eta, gps, c.t("road.offline")), tsSmall, th.TextDisabled, AlignCenter)
	}
	sc.items = append(sc.items, c.backPill(func() { u.backAction() }))
	return sc
}

// voteRoad queues a Roadstr confirmation or denial.
func (u *WatchUIShell) voteRoad(r RoadSummary, still bool) {
	lang := u.langSnapshot()
	if u.rt == nil || u.rt.outbox == nil || r.ReportID == "" {
		u.with(func() { u.toastLocked(tr(lang, "road.vote.failed"), true) })
		return
	}
	if _, err := u.rt.outbox.Enqueue(PendingAction{Kind: "road_vote", TargetEventID: r.ReportID, StillThere: still}); err != nil {
		u.with(func() { u.toastLocked(tr(lang, "road.vote.failed"), true) })
		return
	}
	if u.rt.haptics != nil {
		_ = u.rt.haptics.Play(HapticTick, 0)
	}
	key := "road.voted.gone"
	if still {
		key = "road.voted.still"
	}
	u.with(func() { u.toastLocked(tr(lang, key), false) })
}

// clockScene is the Clock app: the time, the next alarm and the alarm list.
func (c *sceneCtx) clockScene() *uiScene {
	u, d := c.u, c.d
	return c.listScene("app/clock", c.t("app.clock"), true, func(b *listBuilder) {
		b.row(c.dp(120), func(r Rect) *uiItem {
			label := formatClock(d.now, d.cfg.Clock12h)
			if d.cfg.Clock12h {
				label += " " + ampm(d.now)
			}
			return &uiItem{kind: kDisplay, r: r, label: label, sub: formatDate(c.lang, d.now)}
		})
		var alarms []WatchAlarm
		if u.rt != nil && u.rt.alarms != nil {
			alarms = u.rt.alarms.ListAlarms()
		}
		if len(alarms) == 0 {
			b.row(c.dp(190), func(r Rect) *uiItem {
				return &uiItem{kind: kEmpty, r: r, icon: IconAlarms, label: c.t("alarm.none"), sub: c.t("alarm.none.hint")}
			})
			return
		}
		b.header(c.t("app.alarms"))
		for _, a := range alarms {
			a := a
			b.row(c.dp(72), func(r Rect) *uiItem {
				return &uiItem{id: "alarm-" + a.ID, kind: kRow, r: r, enabled: true, icon: IconAlarms, label: fmt.Sprintf("%02d:%02d", a.Hour, a.Minute), sub: a.Label,
					trail: trSwitch, on: a.Enabled, mix: u.mixFor("alarm-"+a.ID, boolF(a.Enabled)),
					tap: func() { _, _ = u.rt.alarms.ToggleAlarm(a.ID) }}
			})
			b.gap(8)
		}
	})
}

func boolF(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// healthScene shows measured values only, each with its availability.
func (c *sceneCtx) healthScene() *uiScene {
	d := c.d
	return c.listScene("app/health", c.t("app.health"), true, func(b *listBuilder) {
		hr, hrSub := "--", c.t("health.hr.none")
		if d.sensors.HasHeartRate {
			hr, hrSub = fmt.Sprintf("%d %s", d.sensors.HeartRateBPM, c.t("tile.bpm")), c.t("health.hr.recent")
		}
		steps, stSub := "--", c.t("health.steps.none")
		if d.sensors.HasSteps {
			steps, stSub = thousands(uint64(d.sensors.Steps)), c.t("tile.steps.today")
		}
		if hrLiveSnapshot().Active {
			b.row(c.dp(150), func(r Rect) *uiItem {
				label := "--"
				if d.sensors.HasHeartRate {
					label = fmt.Sprintf("%d", d.sensors.HeartRateBPM)
				}
				return &uiItem{kind: kHeart, r: r, label: label, sub: c.t("hrlive.measuring")}
			})
		} else {
			b.row(c.dp(80), func(r Rect) *uiItem {
				return &uiItem{kind: kRow, r: r, icon: IconHeartRate, label: hr, sub: hrSub}
			})
		}
		if st := rhythmStatusLine(c.lang); st != "" {
			b.gap(8)
			b.row(c.dp(80), func(r Rect) *uiItem {
				return &uiItem{kind: kRow, r: r, icon: IconHeart, label: c.t("rhythm.title"), sub: st}
			})
		}
		if sensorOn(d, sensorFeatureHR) {
			b.gap(8)
			b.row(c.dp(66), func(r Rect) *uiItem { return c.hrNowButton("health-hr-now", r) })
		}
		b.gap(8)
		b.row(c.dp(80), func(r Rect) *uiItem {
			return &uiItem{kind: kRow, r: r, icon: IconSteps, label: steps, sub: stSub}
		})
		b.gap(8)
		b.row(c.dp(80), func(r Rect) *uiItem {
			sub := c.t("health.sensor.on")
			if !sensorOn(d, sensorFeatureHR) {
				sub = c.t("health.sensor.off")
			}
			return &uiItem{kind: kRow, r: r, icon: IconDeviceInfo, label: c.t("health.sensors"), sub: sub}
		})
	})
}

// facesScene lists the face that is active and the built-in fallback; applying
// the built-in face is explicit.
func (c *sceneCtx) facesScene() *uiScene {
	u := c.u
	return c.listScene("app/faces", c.t("app.faces"), true, func(b *listBuilder) {
		b.row(c.dp(84), func(r Rect) *uiItem {
			return &uiItem{id: "face-default", kind: kRow, r: r, enabled: true, icon: IconWatchFaces, label: c.t("faces.default"), sub: c.t("faces.default.sub"),
				trail: trCheck, selected: !c.d.hasFace,
				tap: func() {
					if c.d.hasFace {
						u.with(func() {
							u.showModalLocked(&modalSpec{title: c.t("faces.reset.title"), body: c.t("faces.reset.body"), confirm: c.t("faces.reset"), cancel: c.t("common.cancel"),
								onConfirm: func() {
									if u.resetWatchFace() == nil {
										u.with(func() { u.toastLocked(tr(u.langLocked(), "faces.reset.done"), false) })
									}
								}})
						})
					}
				}}
		})
		b.gap(8)
		if c.d.hasFace {
			b.row(c.dp(84), func(r Rect) *uiItem {
				return &uiItem{id: "face-custom", kind: kRow, r: r, icon: IconPalette, label: c.t("faces.custom"), sub: c.t("faces.custom.sub"), trail: trCheck, selected: true}
			})
		} else {
			b.row(c.dp(150), func(r Rect) *uiItem {
				return &uiItem{kind: kEmpty, r: r, icon: IconWatchFaces, label: c.t("faces.none"), sub: c.t("faces.none.hint")}
			})
		}
	})
}

// ---- power menu and flashlight ---------------------------------------------

func (c *sceneCtx) powerScene() *uiScene {
	u := c.u
	return c.listScene(routePower, c.t("power.title"), true, func(b *listBuilder) {
		b.row(c.dp(76), func(r Rect) *uiItem {
			return &uiItem{id: "power-restart", kind: kRow, r: r, enabled: true, icon: IconRestart, label: c.t("power.restart"),
				tap: func() {
					u.with(func() {
						u.showModalLocked(&modalSpec{title: c.t("power.restart.title"), body: c.t("power.restart.body"), confirm: c.t("power.restart"), cancel: c.t("common.cancel"),
							onConfirm: func() { u.doPower(false) }})
					})
				}}
		})
		b.gap(8)
		b.row(c.dp(76), func(r Rect) *uiItem {
			return &uiItem{id: "power-off", kind: kRow, r: r, enabled: true, icon: IconPower, label: c.t("power.off"), danger: true,
				tap: func() {
					u.with(func() {
						u.showModalLocked(&modalSpec{title: c.t("power.off.title"), body: c.t("power.off.body"), confirm: c.t("power.off"), cancel: c.t("common.cancel"), danger: true,
							onConfirm: func() { u.doPower(true) }})
					})
				}}
		})
	})
}

func (c *sceneCtx) flashlightScene() *uiScene {
	u := c.u
	sc := &uiScene{id: "app/flashlight"}
	white := RGB{255, 255, 255}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.p.Canvas().Clear(white)
		dc.p.TextAligned(dc.m, dc.m.FitRect(dc.m.H-c.dp(110), c.dp(34), c.dp(30)), c.t("flashlight.hint"), tsBody, RGB{70, 70, 75}, AlignCenter)
	}
	// The whole disc is the control: it is the visible thing, and tapping it turns the light off.
	sc.items = append(sc.items, &uiItem{id: "flash-off", kind: kText, enabled: true, r: Rect{0, 0, c.m.W, c.m.H},
		tap: func() { u.with(func() { u.popLocked(false) }) }})
	return sc
}

// hrNowButton is the "Measure now" button. While a measurement runs it shows
// where it is (looking for the wrist, then the seconds left) and does nothing.
func (c *sceneCtx) hrNowButton(id string, r Rect) *uiItem {
	u := c.u
	v := hrNowSnapshot(bootTime())
	label, running := c.t("hrnow.button"), false
	switch v.Phase {
	case hrNowWaiting, hrNowSearching:
		label, running = c.t("hrnow.searching"), true
	case hrNowMeasuring:
		left := max(int((v.Length-v.Elapsed+time.Second-1)/time.Second), 0)
		label, running = fmt.Sprintf(c.t("hrnow.measuring"), left), true
	}
	return &uiItem{id: id, kind: kButton, primary: !running, enabled: !running, icon: IconHeartRate, label: label, small: true, r: r,
		tap: func() {
			if hrNowAsk(bootTime()) {
				u.with(func() {})
			}
		}}
}

// hrNowText is what the wearer is told when a requested measurement ends.
func hrNowText(lang string, v hrNowView) string {
	switch v.Outcome {
	case hrNowOK:
		return fmt.Sprintf(tr(lang, "hrnow.ok"), int(v.BPM+0.5))
	case hrNowNoWrist:
		return tr(lang, "hrnow.nowrist")
	case hrNowStill:
		return tr(lang, "hrnow.still")
	case hrNowWeak:
		return tr(lang, "hrnow.weak")
	}
	return tr(lang, "hrnow.busy")
}
