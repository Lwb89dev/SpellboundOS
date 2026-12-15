//go:build linux

package main

import (
	"fmt"
	"math"
	"sort"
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
	if !v.Active && !hrNowRunning() {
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

// heartMeasuring reports whether a measurement runs or has been asked for:
// the heart then takes the screen and "Measure now" goes away.
func heartMeasuring() bool { return hrLiveSnapshot().Active || hrNowRunning() }

// heartCaption says what the measurement is doing.
func heartCaption(lang string) string {
	if v := hrLiveSnapshot(); v.Active && v.Found {
		return tr(lang, "hrlive.measuring")
	}
	return tr(lang, "hrnow.searching")
}

// drawHeart paints the heart icon centred on (cx, cy) at its size times scale.
func drawHeart(dc *drawCtx, cx, cy, size int, look heartLook) {
	s := int(float64(size) * look.scale)
	dc.p.Icon(IconHeartRate, Rect{cx - s/2, cy - s/2, s, s}, look.col, 255, false)
}

// heartMaster is the side of the mask the big heart is resampled from: drawing
// the outline anew for each size of a beat would be too slow on the watch.
const heartMaster = 288

var (
	heartMaskOnce sync.Once
	heartMask     []uint8
)

// bigHeartMask fills the same curve as the heart icon, with enough points to
// look round at this size. Each row sums the spans of eight thinner ones.
func bigHeartMask() []uint8 {
	heartMaskOnce.Do(func() {
		const n, sub = heartMaster, 8
		pts := heartPoints(240)
		scale := float64(n) / 24
		acc := make([]float64, n)
		heartMask = make([]uint8, n*n)
		for y := 0; y < n; y++ {
			clear(acc)
			for k := 0; k < sub; k++ {
				sy := (float64(y) + (float64(k)+0.5)/sub) / scale
				var xs []float64
				for i, j := 0, len(pts)/2-1; i < len(pts)/2; j, i = i, i+1 {
					xi, yi, xj, yj := pts[2*i], pts[2*i+1], pts[2*j], pts[2*j+1]
					if (yi > sy) != (yj > sy) {
						xs = append(xs, ((xj-xi)*(sy-yi)/(yj-yi)+xi)*scale)
					}
				}
				sort.Float64s(xs)
				for i := 0; i+1 < len(xs); i += 2 {
					for x := max(int(xs[i]), 0); x < n && float64(x) < xs[i+1]; x++ {
						acc[x] += max(min(xs[i+1], float64(x+1))-max(xs[i], float64(x)), 0) / sub
					}
				}
			}
			for x, v := range acc {
				heartMask[y*n+x] = uint8(min(v, 1)*255 + 0.5)
			}
		}
	})
	return heartMask
}

// drawBigHeart paints a large heart centred on (cx, cy), with the rate inside
// once there is one. Its size changes by fractions of a pixel, so the beat is
// smooth at any size.
func drawBigHeart(dc *drawCtx, cx, cy, size int, look heartLook) {
	mask := bigHeartMask()
	side := float64(size) * look.scale
	n := int(math.Ceil(side)) + 2
	step := heartMaster / side
	out := make([]uint8, n*n)
	// First sample: the centre of the output sits on the centre of the mask.
	first := (0.5-float64(n)/2)*step + heartMaster/2 - 0.5
	for j := 0; j < n; j++ {
		sy := first + float64(j)*step
		y0 := int(math.Floor(sy))
		if y0 < 0 || y0+1 >= heartMaster {
			continue
		}
		fy := uint32((sy - float64(y0)) * 256)
		a, b := mask[y0*heartMaster:(y0+1)*heartMaster], mask[(y0+1)*heartMaster:(y0+2)*heartMaster]
		for i := 0; i < n; i++ {
			sx := first + float64(i)*step
			x0 := int(math.Floor(sx))
			if x0 < 0 || x0+1 >= heartMaster {
				continue
			}
			fx := uint32((sx - float64(x0)) * 256)
			top := uint32(a[x0])*(256-fx) + uint32(a[x0+1])*fx
			bot := uint32(b[x0])*(256-fx) + uint32(b[x0+1])*fx
			out[j*n+i] = uint8((top*(256-fy) + bot*fy) >> 16)
		}
	}
	dc.p.BlendMask(cx-n/2, cy-n/2, n, n, out, look.col, 255)
	if look.hasBPM {
		h := dc.m.LineHeight(tsDisplay)
		dc.text(Rect{cx - size/2, cy - size*6/100 - h/2, size, h}, fmt.Sprintf("%.0f", look.bpm), tsDisplay, RGB{255, 255, 255}, AlignCenter)
	}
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
