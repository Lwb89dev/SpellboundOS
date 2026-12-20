//go:build linux

package main

import (
	"fmt"
	"strings"
	"time"
)

// The "Pair phone" screen. The watch makes its pairing key together with the
// phone: this screen opens the window, shows the six-digit number the phone
// shows too, and takes the owner's "same / different". See pairing_protocol.go.

// pairCodeText spaces the number in two groups, "123 456".
func pairCodeText(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}

func (c *sceneCtx) pairScene() *uiScene {
	u, m, th := c.u, c.m, c.th
	hub := u.rt.pairing
	st := pairStatus{}
	if hub != nil {
		st = hub.Status()
	}
	sc := &uiScene{id: routePair, opaque: true}
	cx := m.W / 2
	title := c.t("set.pair")
	var lines []string
	big := ""
	bigCol := th.TextPrimary
	wide := m.FitRect(c.dp(196), c.dp(30), c.dp(40)).W

	switch st.Phase {
	case pairWaiting:
		lines = m.Wrap(tsBody, c.t("pair.waiting"), wide, 2)
		lines = append(lines, fmt.Sprintf(c.t("pair.time"), int(st.Remaining/time.Minute), int(st.Remaining/time.Second)%60))
		lines = append(lines, "")
		lines = append(lines, m.Wrap(tsCaption, c.t("pair.intro"), wide, 3)...)
	case pairComparing:
		big = pairCodeText(st.Code)
		lines = m.Wrap(tsBody, c.t("pair.compare"), wide, 2)
	case pairAccepted:
		big = pairCodeText(st.Code)
		lines = m.Wrap(tsBody, c.t("pair.accepted"), wide, 2)
	case pairSucceeded:
		title = c.t("pair.done")
		lines = m.Wrap(tsCaption, c.t("pair.done.sub"), wide, 2)
		bigCol = th.Success
	case pairFailed:
		title = c.t("pair.fail")
		why := c.t("pair.why." + st.Reason)
		if strings.HasPrefix(why, "pair.why.") || why == "" {
			why = ""
		}
		lines = m.Wrap(tsBody, why, wide, 3)
		bigCol = th.Danger
	default:
		lines = m.Wrap(tsBody, c.t("pair.intro"), wide, 5)
	}

	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.p.TextAligned(dc.m, m.FitRect(c.dp(34), c.dp(40), c.dp(8)), dc.m.Ellipsize(tsLabel, title, m.FitRect(c.dp(34), c.dp(40), c.dp(8)).W), tsLabel, th.TextPrimary, AlignCenter)
		y := c.dp(88)
		if big != "" {
			dc.p.TextAligned(dc.m, Rect{0, y, m.W, c.dp(64)}, big, tsDisplay, bigCol, AlignCenter)
			y += c.dp(72)
		} else if st.Phase == pairSucceeded {
			dc.p.Icon(IconBluetooth, Rect{cx - c.dp(24), y, c.dp(48), c.dp(48)}, bigCol, 255, false)
			y += c.dp(60)
		}
		for _, line := range lines {
			dc.p.TextAligned(dc.m, Rect{c.dp(20), y, m.W - c.dp(40), c.dp(30)}, line, tsBody, th.TextSecondary, AlignCenter)
			y += m.LineHeight(tsBody)
		}
	}

	bw, by, bh := c.dp(132), m.H-c.dp(86), c.dp(66)
	switch st.Phase {
	case pairComparing:
		// Two buttons side by side sit higher than a single one: the round bezel
		// cuts the lower corners (same placement as the workout buttons).
		cw, cy, ch := c.dp(144), c.dp(262), c.dp(70)
		sc.items = append(sc.items,
			&uiItem{id: "pair-same", kind: kButton, primary: true, enabled: true, icon: IconCheck, label: c.t("pair.same"), small: true,
				r: Rect{cx - cw - c.dp(6), cy, cw, ch}, tap: func() { hub.Accept() }},
			&uiItem{id: "pair-differ", kind: kButton, enabled: true, icon: IconClose, label: c.t("pair.differ"), small: true,
				r: Rect{cx + c.dp(6), cy, cw, ch}, tap: func() { hub.Reject() }})
	case pairWaiting, pairAccepted:
		sc.items = append(sc.items,
			&uiItem{id: "pair-stop", kind: kButton, enabled: true, icon: IconClose, label: c.t("pair.cancel"), small: true,
				r: Rect{cx - bw/2, by, bw, bh}, tap: func() { hub.Cancel() }})
	default:
		label := c.t("pair.start")
		if st.Phase == pairSucceeded {
			label = c.t("pair.again")
		}
		sc.items = append(sc.items,
			&uiItem{id: "pair-start", kind: kButton, primary: true, enabled: hub != nil, label: label, small: true,
				r: Rect{cx - bw, m.H - c.dp(166), 2 * bw, c.dp(64)}, tap: func() { hub.Open(0) }})
		sc.items = append(sc.items, c.backPill(func() { u.backAction() }))
	}
	sc.keepGoing = st.Phase == pairWaiting // the time left changes
	return sc
}

// pairingChanged is called by the hub (outside its lock) whenever the pairing
// state moves: it wakes the screen, buzzes when a number is ready, and brings
// the pairing screen up so the owner sees the number at once.
func (rt *osRuntime) pairingChanged() {
	if rt == nil || rt.pairing == nil {
		return
	}
	st := rt.pairing.Status()
	if st.Phase == pairComparing && rt.power != nil {
		rt.power.NotifyActivity("pairing")
	}
	if rt.ui == nil {
		return
	}
	u := rt.ui
	buzz := false
	u.with(func() {
		switch {
		case st.Phase == pairSucceeded && u.onboardOpenLocked():
			u.onboardPairedLocked()
		case st.Phase == pairComparing && u.topRouteLocked() != routePair && u.onboardOpenLocked():
			// The guide stays underneath: back from the number returns to it.
			u.pushLocked(routePair, false)
			buzz = true
		case st.Phase == pairComparing && u.topRouteLocked() != routePair:
			u.goHomeLocked()
			u.pushLocked(routeSettings, false)
			u.pushLocked(routePair, false)
			buzz = true
		}
	})
	if buzz && rt.haptics != nil {
		_ = rt.haptics.Play(HapticTick, 0)
	}
}
