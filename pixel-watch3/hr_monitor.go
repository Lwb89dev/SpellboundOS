//go:build linux

package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// Automatic heart rate. The stock USF HeartRate sensor emits no samples
// under SpellboundOS, so the pulse rate is estimated from the raw USF PPG
// stream (validated on the wrist on 2026-12-10). The fitness service turns
// the PPG LEDs on only for a short window, repeated periodically, as Wear
// OS does at rest.
const (
	hrWindow     = 45 * time.Second
	hrInterval   = 5 * time.Minute
	hrValidFor   = hrInterval + time.Minute
	hrMinUpdates = 3
	// The hub holds back PPG samples for at most this long (slot 2 of the
	// StartSampling request, found with diag usf-batch) and then hands them
	// over in one burst, so the application processor can sleep in
	// between. The hub's FIFO holds 95 samples, so in practice the bursts
	// come every 3.8 s at 25 Hz whatever is asked above that.
	hrBatchSlot    = 2
	hrBatchLatency = 30 * time.Second
)

// hrRequest asks the fitness service for one window after a delay, even on
// the charger if force is set (bench tests; sensors hr-window).
var hrRequest struct {
	sync.Mutex
	pending bool
	force   bool
	delay   time.Duration
}

func requestHRWindow(delay time.Duration, force bool) {
	hrRequest.Lock()
	hrRequest.pending, hrRequest.force, hrRequest.delay = true, force, delay
	hrRequest.Unlock()
}

// takeHRRequest returns the pending request, if any, and clears it.
func takeHRRequest() (delay time.Duration, force, ok bool) {
	hrRequest.Lock()
	defer hrRequest.Unlock()
	if !hrRequest.pending {
		return 0, false, false
	}
	hrRequest.pending = false
	return hrRequest.delay, hrRequest.force, true
}

// hrStatus is the last measurement, for `sensors hr`.
var hrStatus struct {
	sync.Mutex
	lastAt       time.Time
	lastBPM      float64
	lastQuality  float64
	windows      int
	misses       int
	strayFrames  int
	chargerSkips int
}

// hrWindowResult is the median of the estimates accepted in one window;
// at least hrMinUpdates are needed, so a short lucky stretch while the
// watch is off the wrist does not count.
func hrWindowResult(estimates []float64) (float64, bool) {
	if len(estimates) < hrMinUpdates {
		return 0, false
	}
	sorted := append([]float64(nil), estimates...)
	sort.Float64s(sorted)
	return sorted[len(sorted)/2], true
}

type hrWindowState struct {
	mu        sync.Mutex
	ppg       ppgEstimator
	lastEst   time.Time
	estimates []float64
	quality   float64
	channels  []int // channel of each accepted estimate

	// Hub timestamps, mapped to the time axis of the first sample.
	haveBase  bool
	baseAt    time.Time
	baseStamp uint64
	lastAt    time.Time
	lastStamp uint64
}

// hubStampJump is the largest step of the hub clock between two samples
// that is still taken as continuous; a bigger one, or a step back, starts
// a new time base.
const hubStampJump = 10 * time.Second

// addStamped adds one sample with the hub's timestamp (ns). The hub hands
// samples over in bursts, so the arrival time says nothing about when each
// was taken; the stamps keep the 25 Hz spacing.
func (w *hrWindowState) addStamped(arrival time.Time, stamp uint64, values []float32) {
	w.mu.Lock()
	if !w.haveBase || stamp < w.lastStamp || stamp-w.lastStamp > uint64(hubStampJump) {
		base := arrival
		if w.haveBase && w.lastAt.After(base) {
			base = w.lastAt
		}
		w.baseAt, w.baseStamp, w.haveBase = base, stamp, true
	}
	at := w.baseAt.Add(time.Duration(stamp - w.baseStamp))
	w.lastAt, w.lastStamp = at, stamp
	w.mu.Unlock()
	w.addAt(at, values)
}

func (w *hrWindowState) addAt(now time.Time, values []float32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ppg.add(now, values)
	if now.Sub(w.lastEst) < time.Second {
		return
	}
	w.lastEst = now
	if bpm, q, ch, ok := w.ppg.estimate(); ok {
		w.estimates = append(w.estimates, bpm)
		w.quality = q
		w.channels = append(w.channels, ch)
	}
}

// ppgChannelStats summarizes each raw PPG channel as mean/std, so wrist
// and off-wrist windows (for example on the charging cradle) can be told
// apart from the logs.
func ppgChannelStats(chans [][]float64) string {
	var b strings.Builder
	for i, ch := range chans {
		if len(ch) == 0 {
			continue
		}
		var sum, sq float64
		for _, v := range ch {
			sum += v
		}
		mean := sum / float64(len(ch))
		for _, v := range ch {
			sq += (v - mean) * (v - mean)
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "c%d=%.4g/%.3g", i, mean, math.Sqrt(sq/float64(len(ch))))
	}
	return b.String()
}

// hrWindowLogPath, when set, keeps one line per heart-rate window on
// userdata, so windows measured off the cradle (no USB console) can be
// read after a reboot.
var hrWindowLogPath string

const hrWindowLogMax = 64 * 1024

func appendHRWindowLog(line string) {
	if hrWindowLogPath != "" {
		appendRotatingLog(hrWindowLogPath, hrWindowLogMax, line)
	}
}

// finishHRWindow reports one window measured by the fitness service.
func finishHRWindow(rt *osRuntime, w *hrWindowState) {
	w.mu.Lock()
	bpm, ok := hrWindowResult(w.estimates)
	n, q, samples := len(w.estimates), w.quality, w.ppg.samples
	stats := ppgChannelStats(w.ppg.chans)
	chans := fmt.Sprint(w.channels)
	w.mu.Unlock()

	hrStatus.Lock()
	hrStatus.windows++
	if ok {
		hrStatus.lastAt, hrStatus.lastBPM, hrStatus.lastQuality = time.Now(), bpm, q
	} else {
		hrStatus.misses++
	}
	hrStatus.Unlock()

	var line string
	if ok {
		line = fmt.Sprintf("heart rate %.0f bpm (estimates=%d q=%.2f samples=%d ch=%s) %s", bpm, n, q, samples, chans, stats)
	} else {
		line = fmt.Sprintf("no reliable pulse (estimates=%d samples=%d); watch off the wrist? %s", n, samples, stats)
	}
	if rt != nil && rt.logs != nil {
		rt.logs.Log("info", "hr", "%s", line)
	}
	now := time.Now().UTC()
	if rt != nil && rt.clock != nil {
		now = rt.clock.LocalTime(now)
	}
	appendHRWindowLog(now.Format(time.RFC3339) + " " + line)
	if ok && rt != nil && rt.sensors != nil {
		rt.sensors.ingestPeriodicHeartRate(uint16(bpm+0.5), hrValidFor)
	}
}

func formatHRStatus() string {
	hrStatus.Lock()
	defer hrStatus.Unlock()
	last := "none yet"
	if !hrStatus.lastAt.IsZero() {
		last = fmt.Sprintf("%.0f bpm q=%.2f %s ago", hrStatus.lastBPM, hrStatus.lastQuality,
			time.Since(hrStatus.lastAt).Truncate(time.Second))
	}
	s := fmt.Sprintf("Heart rate monitor: every %s for %s; last %s; windows=%d misses=%d",
		hrInterval, hrWindow, last, hrStatus.windows, hrStatus.misses)
	if hrStatus.chargerSkips > 0 {
		s += fmt.Sprintf(" skipped_on_charger=%d", hrStatus.chargerSkips)
	}
	if hrStatus.strayFrames > 0 {
		s += fmt.Sprintf(" stray_frames=%d", hrStatus.strayFrames)
	}
	return s
}
