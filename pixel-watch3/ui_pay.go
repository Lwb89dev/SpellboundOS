//go:build linux

package main

import (
	"context"
	"fmt"
	"time"
)

// The Pay screen: open it, hold the watch to the terminal. The payment window
// (nfc_pay.go) lives exactly as long as this screen is on top.

func (c *sceneCtx) canPay() bool {
	if c.u.rt == nil || c.u.rt.pay == nil || !c.d.cfg.NFC {
		return false
	}
	_, ok := c.u.rt.pay.Card()
	return ok
}

// syncPayLocked opens the window when the screen comes up and closes it, with
// the controller powered off, when the screen goes.
func (u *WatchUIShell) syncPayLocked() {
	if u.rt == nil || u.rt.pay == nil {
		return
	}
	on := u.topRouteLocked() == routeApps+"pay"
	if on == u.payOn {
		return
	}
	u.payOn = on
	pay := u.rt.pay
	if !on {
		u.queueLocked(func() { pay.Close() })
		return
	}
	if u.rt.store == nil || !u.rt.store.Config().NFC {
		return // never powered against the setting
	}
	u.queueLocked(u.startPay)
}

func (u *WatchUIShell) startPay() {
	ctx := u.rt.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	u.rt.pay.Start(ctx)
}

// payLitLocked: the screen stays lit while the card can be read, and long
// enough afterwards to see the outcome.
func (u *WatchUIShell) payLitLocked() bool {
	if !u.payOn || u.rt == nil || u.rt.pay == nil {
		return false
	}
	switch v := u.rt.pay.View(); v.Phase {
	case payStarting, payReady:
		return true
	case payRead:
		return time.Since(v.Since) < payDonePeriod
	}
	return false
}

// payEvent is told of every step of a payment window.
func (u *WatchUIShell) payEvent(phase payPhase) {
	if u.rt != nil && u.rt.haptics != nil {
		switch phase {
		case payReady:
			_ = u.rt.haptics.Play(HapticTick, 0)
		case payRead:
			_ = u.rt.haptics.Play(HapticZap, 0)
		}
	}
	u.requestDirty()
}

func (c *sceneCtx) payScene() *uiScene {
	u := c.u
	sc := &uiScene{id: "app/pay", opaque: true}
	var v payView
	if u.rt != nil && u.rt.pay != nil {
		v = u.rt.pay.View()
	}
	title, sub := c.t("pay.starting"), ""
	col, icon := c.th.TextSecondary, IconNFC
	again := false
	switch v.Phase {
	case payReady:
		title, col = c.t("pay.ready"), c.th.Accent
		if left := v.Until.Sub(u.now()); left > 0 {
			sub = fmt.Sprintf("%d", int(left.Seconds()+0.99))
		}
	case payRead:
		title, sub, col, icon = c.t("pay.read"), c.t("pay.read.sub"), c.th.Success, IconCheck
	case payTimeout:
		title, again = c.t("pay.timeout"), true
	case payFailed:
		title, col, again = c.t("pay.failed"), c.th.Danger, true
	}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		p, m := dc.p, dc.m
		if v.Phase == payReady {
			left := v.Until.Sub(u.now()).Seconds() / payWindow.Seconds()
			p.StrokeRing(m.CX+float64(ox), m.CY+float64(oy), m.R-float64(m.dp(4)), float64(m.dp(7)), 0, clampF(left, 0, 1), col, 255, true)
		}
		size := m.dp(110)
		p.Icon(icon, Rect{int(m.CX) - size/2 + ox, m.dp(84) + oy, size, size}, col, 255, false)
		y := m.dp(226)
		for _, line := range m.Wrap(tsLabel, title, m.FitRect(y, m.dp(40), m.dp(26)).W, 2) {
			r := m.FitRect(y, m.LineHeight(tsLabel), m.dp(20))
			r.X, r.Y = r.X+ox, r.Y+oy
			p.TextAligned(m, r, line, tsLabel, dc.th.TextPrimary, AlignCenter)
			y += m.LineHeight(tsLabel)
		}
		for _, line := range m.Wrap(tsBody, sub, m.FitRect(y+m.dp(6), m.dp(30), m.dp(26)).W, 2) {
			r := m.FitRect(y+m.dp(6), m.LineHeight(tsBody), m.dp(20))
			r.X, r.Y = r.X+ox, r.Y+oy
			p.TextAligned(m, r, line, tsBody, dc.th.TextSecondary, AlignCenter)
			y += m.LineHeight(tsBody)
		}
	}
	if again {
		sc.items = append(sc.items, &uiItem{id: "pay-again", kind: kText, enabled: true, r: Rect{0, 0, c.m.W, c.m.H},
			tap: func() {
				if u.rt.store != nil && u.rt.store.Config().NFC {
					u.startPay()
				}
				u.with(func() {})
			}})
	}
	return sc
}
