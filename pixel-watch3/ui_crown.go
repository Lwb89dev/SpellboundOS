//go:build linux

package main

import (
	"math"
	"time"
)

// Crown normaliser. The raw stream differs per device and driver: whole detents
// in Delta, or fractional steps in Raw (1/120 of a detent). This turns either
// into scroll pixels with a dead zone (a brush of the crown does nothing), a
// per-event cap, a rate cap (a spin cannot jump a whole list) and a short
// bounded acceleration for fast turns. The owner picks the sensitivity in
// Settings; the default is off.

const crownRawPerDetent = 120

type crownProfile struct {
	pxPerDetent float64 // scroll pixels for one detent
	deadZone    float64 // detents that must accumulate before anything moves
	maxEvent    float64 // px per event
	maxPerSec   float64 // px per second
	accelMax    float64 // largest speed multiplier
}

var crownProfiles = map[string]crownProfile{
	crownLow:    {pxPerDetent: 14, deadZone: 0.35, maxEvent: 40, maxPerSec: 700, accelMax: 1.0},
	crownNormal: {pxPerDetent: 28, deadZone: 0.25, maxEvent: 70, maxPerSec: 1100, accelMax: 1.5},
	crownHigh:   {pxPerDetent: 48, deadZone: 0.2, maxEvent: 110, maxPerSec: 1600, accelMax: 2.0},
}

type crownNorm struct {
	acc     float64 // detents not yet turned into movement
	last    uiTime
	budget  float64 // px still allowed in the current rate window
	windowT uiTime
}

// feed returns the scroll delta in pixels for a crown event (positive = list
// moves up, i.e. content offset grows).
func (c *crownNorm) feed(ev WatchInputEvent, now uiTime, mode string) float64 {
	prof, ok := crownProfiles[mode]
	if !ok {
		return 0
	}
	detents := float64(ev.Delta)
	if ev.Raw != 0 {
		detents = float64(ev.Raw) / crownRawPerDetent
	}
	if detents == 0 {
		return 0
	}
	// A direction change drops what was left over: no phantom step back.
	if c.acc != 0 && (c.acc > 0) != (detents > 0) {
		c.acc = 0
	}
	if now-c.last > 400*time.Millisecond {
		c.acc = 0 // a pause ends the turn
	}
	dt := (now - c.last).Seconds()
	c.last = now
	c.acc += detents
	if math.Abs(c.acc) < prof.deadZone {
		return 0
	}
	speed := 1.0
	if dt > 0 && dt < 0.15 {
		speed = math.Min(prof.accelMax, 1+(0.15-dt)/0.15*(prof.accelMax-1))
	}
	px := c.acc * prof.pxPerDetent * speed
	c.acc = 0
	px = clampF(px, -prof.maxEvent, prof.maxEvent)
	// Rate cap over a rolling one-second window.
	if now-c.windowT >= time.Second {
		c.windowT, c.budget = now, prof.maxPerSec
	}
	if c.budget <= 0 {
		return 0
	}
	if math.Abs(px) > c.budget {
		px = math.Copysign(c.budget, px)
	}
	c.budget -= math.Abs(px)
	return px
}
