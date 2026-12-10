//go:build linux

package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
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
)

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
	if hrWindowLogPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(hrWindowLogPath), 0o700); err != nil {
		return
	}
	if info, err := os.Stat(hrWindowLogPath); err == nil && info.Size() > hrWindowLogMax {
		_ = os.Rename(hrWindowLogPath, hrWindowLogPath+".1")
	}
	f, err := os.OpenFile(hrWindowLogPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	fmt.Fprintln(f, line)
	_ = f.Sync()
	f.Close()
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
