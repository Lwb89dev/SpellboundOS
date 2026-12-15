//go:build linux

package main

import (
	"fmt"
	"time"
)

// Calls on the watch on the screen: the pairing number, the ringing call
// answered through Bluetooth (so its voice comes here), and the call in
// progress with its time, mute, where the voice is, volume and hang-up.

// Invalidate asks for a new frame from any goroutine.
func (u *WatchUIShell) Invalidate() {
	u.mu.Lock()
	u.dirty = true
	u.mu.Unlock()
	u.requestRender()
}

// showCallsPairing asks the owner to compare the number with the phone's.
func (u *WatchUIShell) showCallsPairing(number uint32, answer func(bool)) {
	lang := u.langSnapshot()
	u.with(func() {
		u.showModalLocked(&modalSpec{
			title:     tr(lang, "calls.pair.title"),
			body:      fmt.Sprintf(tr(lang, "calls.pair.body"), number/1000, number%1000),
			confirm:   tr(lang, "calls.pair.yes"),
			cancel:    tr(lang, "common.cancel"),
			onConfirm: func() { answer(true) },
			onCancel:  func() { answer(false) },
			keepAwake: true,
		})
	})
	u.requestRender()
}

func (u *WatchUIShell) callsPaired(ok bool) {
	lang := u.langSnapshot()
	key := "calls.paired"
	if !ok {
		key = "calls.pair.failed"
	}
	u.with(func() {
		if u.modal != nil && u.modal.keepAwake {
			u.modal = nil
		}
		u.toastLocked(tr(lang, key), !ok)
	})
	u.requestRender()
}

// installCallHooks follows the phone's call through HFP.
func (u *WatchUIShell) installCallHooks(m *callManager) {
	m.mu.Lock()
	m.onChange = u.onCallChange
	m.mu.Unlock()
}

func (u *WatchUIShell) onCallChange(v, prev callView) {
	lang := u.langSnapshot()
	ringStart := false
	u.mu.Lock()
	ov := &u.overlay
	switch {
	case v.State == hfpIncoming && prev.State != hfpIncoming:
		// The phone's notification may come later, or not at all (app off):
		// Bluetooth alone is enough to ring.
		if !(ov.active && ov.kind == "incall") {
			who := nonEmpty(v.Name, v.Number, tr(lang, "call.unknown"))
			*ov = uiOverlay{active: true, kind: "incall", title: who, expiresAt: u.now().Add(incomingCallTTL),
				alert: CachedAlert{Timestamp: time.Now(), Category: "call", Source: "bluetooth", SourceClient: tr(lang, "calls.app"),
					Author: who, Summary: tr(lang, "call.incoming"), Actions: []string{"Decline", "Answer"}}}
			ringStart = true
		} else if v.Name != "" || v.Number != "" {
			if ov.alert.Author == "" {
				ov.alert.Author = nonEmpty(v.Name, v.Number)
			}
		}
	case v.State == hfpIncoming && ov.active && ov.kind == "incall" && ov.alert.Source == "bluetooth":
		ov.alert.Author = nonEmpty(v.Name, v.Number, ov.alert.Author)
	case v.State != hfpIncoming && prev.State == hfpIncoming && ov.active && ov.kind == "incall":
		ov.active = false // answered, declined or missed
	}
	if v.State == hfpActive {
		if !(ov.active && ov.kind == "oncall") {
			*ov = uiOverlay{active: true, kind: "oncall"}
		}
	} else if ov.active && ov.kind == "oncall" {
		ov.active = false
	}
	u.dirty = true
	u.mu.Unlock()
	if ringStart && u.rt != nil && u.rt.haptics != nil {
		go u.rt.haptics.ring()
	}
	if ringStart && u.rt != nil && u.rt.power != nil {
		u.rt.power.NotifyActivity("call")
	}
	u.requestRender()
}

// incomingCallChoices are the two buttons of a ringing call: with Bluetooth
// up they act on the call itself, else on the phone notification's actions.
func incomingCallChoices(a CachedAlert) (answer, decline int, viaHFP bool) {
	if phoneCalls.HFPReady() {
		return 1, 0, true
	}
	answer, decline = a.callActions()
	return answer, decline, false
}

// ongoingCallButtons: volume down, mute, voice here/there, volume up, and
// the hang-up below.
func ongoingCallButtons(m Metrics) (row [4]Rect, hangup Rect) {
	d, gap := m.dp(58), m.dp(10)
	total := 4*d + 3*gap
	x0, y := m.W/2-total/2, m.H/2+m.dp(6)
	for i := range row {
		row[i] = Rect{x0 + i*(d+gap), y, d, d}
	}
	h := m.dp(84)
	return row, Rect{m.W/2 - h/2, m.H - m.dp(52) - h, h, h}
}

func drawOngoingCall(dc *drawCtx) {
	m, th, p := dc.m, dc.th, dc.p
	v := phoneCalls.View()
	p.StrokeRing(m.CX, m.CY, m.R-float64(m.dp(4)), float64(m.dp(8)), 0, 1, th.Success, 255, false)
	where := tr(dc.lang, "calls.on.watch")
	if !v.Audio {
		where = tr(dc.lang, "calls.on.phone")
		if v.Pending {
			where = tr(dc.lang, "calls.moving")
		}
	}
	r := m.FitRect(m.dp(62), m.LineHeight(tsSmall), m.dp(30))
	p.TextAligned(m, r, m.Ellipsize(tsSmall, where, r.W), tsSmall, th.Success, AlignCenter)
	who := nonEmpty(v.Name, v.Number, tr(dc.lang, "call.unknown"))
	r = m.FitRect(m.dp(92), m.LineHeight(tsTitle), m.dp(28))
	p.TextAligned(m, r, m.Ellipsize(tsTitle, who, r.W), tsTitle, th.TextPrimary, AlignCenter)
	if !v.Since.IsZero() {
		s := int(time.Since(v.Since).Seconds())
		r = m.FitRect(r.Y+r.H+m.dp(2), m.LineHeight(tsBody), m.dp(30))
		p.TextAligned(m, r, fmt.Sprintf("%d:%02d", s/60, s%60), tsBody, th.TextSecondary, AlignCenter)
	}
	row, hang := ongoingCallButtons(m)
	icons := [4]IconID{IconMinus, IconMic, IconSound, IconPlus}
	if v.Muted {
		icons[1] = IconMicOff
	}
	if !v.Audio {
		icons[2] = IconCompanion
	}
	for i, b := range row {
		bg, fg := th.Surface, th.TextPrimary
		if (i == 1 && v.Muted) || (i == 2 && v.Audio) {
			bg, fg = th.Accent, th.OnAccent
		}
		p.FillCircle(float64(b.CX()), float64(b.CY()), float64(b.W)/2, bg, 255)
		p.Icon(icons[i], b.Inset(m.dp(16)), fg, 255, false)
	}
	p.FillCircle(float64(hang.CX()), float64(hang.CY()), float64(hang.W)/2, th.Danger, 255)
	p.Icon(IconHangUp, hang.Inset(m.dp(22)), RGB{255, 255, 255}, 255, false)
}

func (u *WatchUIShell) ongoingCallTapLocked(x, y int) {
	w, h := u.displaySizeLocked()
	m := newMetrics(w, h, u.theme.TextScale)
	row, hang := ongoingCallButtons(m)
	v := phoneCalls.View()
	var act func()
	switch {
	case hang.Inset(-m.dp(8)).Contains(x, y):
		act = func() { phoneCalls.Hangup() }
	case row[0].Inset(-m.dp(4)).Contains(x, y):
		act = func() { phoneCalls.StepVolume(-2) }
	case row[1].Inset(-m.dp(4)).Contains(x, y):
		act = func() { phoneCalls.SetMuted(!v.Muted) }
	case row[2].Inset(-m.dp(4)).Contains(x, y):
		act = func() { phoneCalls.MoveAudio(!v.Audio) }
	case row[3].Inset(-m.dp(4)).Contains(x, y):
		act = func() { phoneCalls.StepVolume(2) }
	default:
		return
	}
	if u.rt != nil && u.rt.haptics != nil {
		_ = u.rt.haptics.Play(HapticTick, 0)
	}
	u.queueLocked(act)
	u.dirty = true
}
