//go:build linux

package main

import (
	"math"
	"time"
)

// Shared animation scheduler. Progress is derived from a monotonic clock, never
// from frame counts or wall-clock time, so a slow frame stretches nothing and a
// companion time sync cannot make an animation jump. Every tween is keyed: a new
// tween with the same key replaces the running one and starts from the value
// the caller reads at that moment, which is what makes gestures interrupt
// transitions cleanly.

// uiTime is the monotonic UI clock: time since the shell started.
type uiTime = time.Duration

const (
	durPress  = 80 * time.Millisecond
	durToggle = 150 * time.Millisecond
	durScreen = 200 * time.Millisecond
	durShade  = 220 * time.Millisecond
	durModal  = 190 * time.Millisecond
	durToast  = 150 * time.Millisecond
)

type easeFn func(t float64) float64

func easeLinear(t float64) float64 { return t }
func easeOutCubic(t float64) float64 {
	u := 1 - t
	return 1 - u*u*u
}
func easeInOutCubic(t float64) float64 {
	if t < 0.5 {
		return 4 * t * t * t
	}
	u := -2*t + 2
	return 1 - u*u*u/2
}

type tween struct {
	key       string
	from, to  float64
	start     uiTime
	dur       time.Duration
	ease      easeFn
	set       func(float64)
	done      func()
	completed bool
}

type animator struct {
	tweens  []*tween
	reduced bool
}

// start (re)starts the tween with this key from `from` to `to`. With reduced
// motion, or a zero duration, the end value is applied at once.
func (a *animator) start(key string, now uiTime, from, to float64, dur time.Duration, ease easeFn, set func(float64), done func()) {
	a.cancel(key)
	if ease == nil {
		ease = easeOutCubic
	}
	if a.reduced || dur <= 0 || from == to {
		set(to)
		if done != nil {
			done()
		}
		return
	}
	set(from)
	a.tweens = append(a.tweens, &tween{key: key, from: from, to: to, start: now, dur: dur, ease: ease, set: set, done: done})
}

func (a *animator) cancel(key string) {
	for i, t := range a.tweens {
		if t.key == key {
			a.tweens = append(a.tweens[:i], a.tweens[i+1:]...)
			return
		}
	}
}

func (a *animator) running(key string) bool {
	for _, t := range a.tweens {
		if t.key == key {
			return true
		}
	}
	return false
}

// active reports whether any tween is still running, i.e. whether the frame
// loop has to keep ticking.
func (a *animator) active() bool { return len(a.tweens) > 0 }

// clear drops every tween without finishing it (used when the screen turns off).
func (a *animator) clear() { a.tweens = nil }

// finishAll jumps every tween to its end value (used on wake, so stale
// transitions are reconciled instead of replayed).
func (a *animator) finishAll() {
	ts := a.tweens
	a.tweens = nil
	for _, t := range ts {
		t.set(t.to)
		if t.done != nil {
			t.done()
		}
	}
}

// step advances every tween to `now`; it returns true while any remain.
func (a *animator) step(now uiTime) bool {
	ts := append([]*tween(nil), a.tweens...)
	for _, t := range ts {
		p := 1.0
		if t.dur > 0 {
			p = float64(now-t.start) / float64(t.dur)
		}
		p = math.Max(0, math.Min(1, p))
		t.set(t.from + (t.to-t.from)*t.ease(p))
		if p >= 1 {
			t.completed = true
		}
	}
	live := a.tweens[:0]
	var done []func()
	for _, t := range a.tweens {
		if t.completed {
			if t.done != nil {
				done = append(done, t.done)
			}
			continue
		}
		live = append(live, t)
	}
	a.tweens = live
	for _, f := range done {
		f()
	}
	return len(a.tweens) > 0
}

func lerpRGB(a, b RGB, t float64) RGB { return mixRGB(a, b, t) }
