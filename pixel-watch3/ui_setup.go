//go:build linux

package main

import (
	"errors"
	"time"
)

// First-boot question: lock the USB console with a passphrase?
//
// The watch has no keyboard, so it chooses the passphrase itself and shows it
// once. Nothing is stored until the owner confirms they have written it down
// (and the confirmation needs two taps, so a touch that merely wakes the
// screen cannot lose the passphrase). Skipping, or never answering, leaves the
// console open as it was; `console setup` asks again.
const (
	setupPassphraseShownFor = 3 * time.Minute
	setupConfirmWindow      = 5 * time.Second
)

type consoleSetupStage int

const (
	setupNone consoleSetupStage = iota
	setupOffer
	setupShowPassphrase
)

type consoleSetup struct {
	stage      consoleSetupStage
	passphrase string
	deadline   time.Time // when a shown passphrase is discarded
	armedUntil time.Time // first confirmation tap is valid until then
}

type uiRect struct{ x, y, w, h int }

func (r uiRect) contains(px, py int) bool {
	return px >= r.x && px < r.x+r.w && py >= r.y && py < r.y+r.h
}

// setupLayout holds the buttons of both pages. Drawing and hit testing use
// the same rectangles, so what is drawn is what can be tapped.
type setupLayout struct {
	protect, skip, confirm, cancel uiRect
}

func newSetupLayout(width, height int) setupLayout {
	unit := min(width, height)
	cx, cy := width/2, height/2
	bw, bh := unit*240/456, unit*56/456
	gap := unit * 12 / 456
	x := cx - bw/2
	var l setupLayout
	l.protect = uiRect{x, cy + unit*10/456, bw, bh}
	l.skip = uiRect{x, l.protect.y + bh + gap, bw, bh}
	l.confirm = uiRect{x, cy + unit*40/456, bw, bh}
	l.cancel = uiRect{x, l.confirm.y + bh + gap, bw, bh * 5 / 6}
	return l
}

func fillPill(c *Canvas, r uiRect, col RGB) {
	rad := r.h / 2
	c.FillCircle(r.x+rad, r.y+rad, rad, col)
	c.FillCircle(r.x+r.w-rad, r.y+rad, rad, col)
	c.FillRect(r.x+rad, r.y, r.w-2*rad, r.h, col)
}

func drawPillLabel(c *Canvas, r uiRect, label string, scale int, fill, text RGB) {
	fillPill(c, r, fill)
	c.DrawTextCentered(r.y+(r.h-7*scale)/2, label, scale, text)
}

func renderConsoleSetup(c *Canvas, cx, cy int, st consoleSetup, now time.Time) {
	l := newSetupLayout(c.Width, c.Height)
	switch st.stage {
	case setupOffer:
		c.DrawTextCentered(cy-130, "USB CONSOLE", 2, colorOrange)
		c.DrawTextCentered(cy-96, "LOCK WITH A", 3, colorWhite)
		c.DrawTextCentered(cy-68, "PASSPHRASE?", 3, colorWhite)
		c.DrawTextCentered(cy-36, "OTHERWISE ANY USB HOST", 1, colorMuted)
		c.DrawTextCentered(cy-24, "GETS A ROOT SHELL", 1, colorMuted)
		drawPillLabel(c, l.protect, "PROTECT", 3, colorOrange, colorBlack)
		drawPillLabel(c, l.skip, "SKIP", 3, colorSurface, colorWhite)
		c.DrawTextCentered(l.skip.y+l.skip.h+12, "SIDE BUTTON: LATER", 1, colorMuted)
	case setupShowPassphrase:
		c.DrawTextCentered(cy-130, "WRITE IT DOWN", 2, colorOrange)
		c.DrawTextCentered(cy-84, st.passphrase, 3, colorWhite)
		c.DrawTextCentered(cy-52, "SHOWN ONLY ONCE", 1, colorMuted)
		c.DrawTextCentered(cy-38, "USB: UNLOCK <PASSPHRASE>", 1, colorMuted)
		if now.Before(st.armedUntil) {
			drawPillLabel(c, l.confirm, "TAP AGAIN", 3, colorGreen, colorBlack)
		} else {
			drawPillLabel(c, l.confirm, "I WROTE IT DOWN", 2, colorOrange, colorBlack)
		}
		drawPillLabel(c, l.cancel, "CANCEL", 2, colorSurface, colorMuted)
	}
}

// initConsoleSetup shows the question when it is due.
func (u *WatchUIShell) initConsoleSetup() {
	if u.rt == nil || u.rt.console == nil || !u.rt.console.setupPending() {
		return
	}
	u.mu.Lock()
	u.setup = consoleSetup{stage: setupOffer}
	u.dirty = true
	u.mu.Unlock()
}

// OfferConsoleSetup asks the question again (`console setup`).
func (u *WatchUIShell) OfferConsoleSetup() error {
	if u.rt == nil || u.rt.console == nil {
		return errors.New("console lock unavailable")
	}
	if u.rt.console.configured() {
		return errors.New("a console passphrase is already set; remove it first with: console pin clear")
	}
	if u.rt.console.persistent != nil && !u.rt.console.persistent() {
		return errors.New("userdata is not mounted, so a passphrase would not survive a reboot")
	}
	if err := u.rt.console.reopenSetup(); err != nil {
		return err
	}
	u.mu.Lock()
	u.setup = consoleSetup{stage: setupOffer}
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
	return nil
}

// setupTickLocked runs once a second while the screen is on. It discards a
// passphrase nobody confirmed and reports whether the screen should be kept
// lit so the owner can copy it down.
func (u *WatchUIShell) setupTickLocked(now time.Time) (keepAwake bool) {
	if u.setup.stage != setupShowPassphrase {
		return false
	}
	if !now.Before(u.setup.deadline) {
		u.setup = consoleSetup{stage: setupOffer}
		u.dirty = true
		return false
	}
	if !u.setup.armedUntil.IsZero() && !now.Before(u.setup.armedUntil) {
		u.setup.armedUntil = time.Time{}
		u.dirty = true
	}
	return true
}

func (u *WatchUIShell) displaySizeLocked() (int, int) {
	w, h := defaultWatchSize, defaultWatchSize
	if u.rt != nil && u.rt.display != nil {
		if info := u.rt.display.Info(); info.Width > 0 && info.Height > 0 {
			w, h = info.Width, info.Height
		}
	}
	return w, h
}

// planSetupTapLocked handles a tap while the question is on screen. The
// caller holds u.mu; the returned work (hashing, file writes) runs after the
// lock is released.
func (u *WatchUIShell) planSetupTapLocked(x, y int, now time.Time) func() {
	w, h := u.displaySizeLocked()
	l := newSetupLayout(w, h)
	guard := u.rt.console
	switch u.setup.stage {
	case setupOffer:
		switch {
		case l.protect.contains(x, y):
			pass, err := generateConsolePassphrase()
			if err != nil {
				return func() { u.setToast("NO RANDOM DATA") }
			}
			u.setup = consoleSetup{
				stage:      setupShowPassphrase,
				passphrase: pass,
				deadline:   now.Add(setupPassphraseShownFor),
			}
		case l.skip.contains(x, y):
			return func() {
				if err := guard.markSetupDone(); err != nil {
					u.setToast("SAVE FAILED")
					return
				}
				u.mu.Lock()
				u.setup = consoleSetup{}
				u.dirty = true
				u.mu.Unlock()
				u.setToast("CONSOLE OPEN")
			}
		}
	case setupShowPassphrase:
		switch {
		case l.confirm.contains(x, y):
			if !now.Before(u.setup.armedUntil) {
				u.setup.armedUntil = now.Add(setupConfirmWindow)
				return nil
			}
			pass := u.setup.passphrase
			return func() {
				if err := guard.set(pass); err != nil {
					if u.rt.logs != nil {
						u.rt.logs.Log("warn", "ui-shell", "console passphrase not saved: %v", err)
					}
					u.setToast("SAVE FAILED")
					return
				}
				u.mu.Lock()
				u.setup = consoleSetup{}
				u.dirty = true
				u.mu.Unlock()
				if u.rt.haptics != nil {
					_ = u.rt.haptics.Play(HapticTick, 0)
				}
				u.setToast("CONSOLE LOCKED")
			}
		case l.cancel.contains(x, y):
			u.setup = consoleSetup{stage: setupOffer}
		}
	}
	return nil
}
