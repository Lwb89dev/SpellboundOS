//go:build linux

package main

import (
	"math"
	"sync"
	"time"
)

// A red heart that beats at the rate being measured while a heart-rate window
// runs (the automatic one every 15 minutes, or "Measure now"). The hub hands
// the PPG over in bursts every 3.8 s, so the heart follows the latest
// estimate of the rate, not each beat as it happens: the beats on the screen
// come about four seconds after the real ones, at the same pace.

// heartBeatFPS is the frame rate while the heart beats: smooth enough for a
// pulse, half the panel's rate to spare the battery.
const heartBeatFPS = 30

// heartSearchBPM is the slow pulse of a grey heart while the window still
// looks for a wrist or has no estimate yet.
const heartSearchBPM = 40

// heartBeat keeps the phase of the beat continuous when the rate changes, so
// the heart never jumps.
type heartBeat struct {
	mu    sync.Mutex
	phase float64 // beats since the start, the fraction is where in a beat
	last  time.Time
}

var screenHeart heartBeat

// heartNow is the animation's clock; screenshots stop it so two renders of
// the same screen are the same image.
var heartNow = time.Now

// advance moves the beat to now at bpm and returns the fraction of the beat.
func (h *heartBeat) advance(now time.Time, bpm float64) float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.last.IsZero() && now.After(h.last) {
		dt := min(now.Sub(h.last).Seconds(), 0.25) // after a pause, do not race to catch up
		h.phase += dt * bpm / 60
	}
	h.last = now
	_, frac := math.Modf(h.phase)
	return frac
}

// heartPulse is the size of the heart at fraction f of a beat: a strong
// contraction ("lub") and a weaker one ("dub") just after, then rest.
func heartPulse(f float64) float64 {
	bump := func(at, width float64) float64 {
		d := (f - at) / width
		return math.Exp(-d * d)
	}
	return bump(0.08, 0.06) + 0.55*bump(0.28, 0.06)
}

// heartLook is how to draw the heart now: its scale (1 at rest), its colour,
// and whether it moves at all.
type heartLook struct {
	scale  float64
	col    RGB
	live   bool // a window runs: keep animating
	hasBPM bool
	bpm    float64
}

// liveHeartLook reads the running window and advances the beat.
func liveHeartLook(th *Theme, now time.Time) heartLook {
	v := hrLiveSnapshot()
	if !v.Active {
		return heartLook{scale: 1, col: th.Danger}
	}
	look := heartLook{live: true, col: th.Danger}
	bpm := v.BPM
	amp := 0.20
	if bpm <= 0 || !v.Found {
		bpm, amp, look.col = heartSearchBPM, 0.10, th.TextDisabled
	} else {
		look.hasBPM, look.bpm = true, bpm
	}
	look.scale = 1 + amp*heartPulse(screenHeart.advance(now, bpm))
	return look
}

// drawHeart paints the heart icon centred on (cx, cy) at its size times scale.
func drawHeart(dc *drawCtx, cx, cy, size int, look heartLook) {
	s := int(float64(size) * look.scale)
	dc.p.Icon(IconHeartRate, Rect{cx - s/2, cy - s/2, s, s}, look.col, 255, false)
}

// heartBeatingVisible is set while a scene on screen draws a live heart, so
// the frame loop keeps drawing at heartBeatFPS.
var heartBeatingVisible struct {
	sync.Mutex
	until time.Time
}

func markHeartBeating(now time.Time) {
	heartBeatingVisible.Lock()
	heartBeatingVisible.until = now.Add(200 * time.Millisecond)
	heartBeatingVisible.Unlock()
}

func heartIsBeating(now time.Time) bool {
	heartBeatingVisible.Lock()
	defer heartBeatingVisible.Unlock()
	return now.Before(heartBeatingVisible.until)
}
