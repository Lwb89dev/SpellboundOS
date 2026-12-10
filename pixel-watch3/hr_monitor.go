//go:build linux

package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Automatic heart rate. The stock USF HeartRate sensor emits no samples
// under SpellboundOS, so the pulse rate is estimated from the raw USF PPG
// stream (validated on the wrist on 2026-12-10). The PPG LEDs are only on
// during a short window, repeated periodically, as Wear OS does at rest.
const (
	hrWindow     = 45 * time.Second
	hrInterval   = 5 * time.Minute
	hrValidFor   = hrInterval + time.Minute
	hrMinUpdates = 3
)

// hrStatus is the last measurement, for `sensors hr`.
var hrStatus struct {
	sync.Mutex
	lastAt      time.Time
	lastBPM     float64
	lastQuality float64
	windows     int
	misses      int
	lastErr     string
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
}

func (w *hrWindowState) onSample(sensor usfFitnessSensor, _ uint64, values []float32) {
	if !strings.EqualFold(sensor.name, "ppg sensor") {
		return
	}
	w.addAt(time.Now(), values)
}

func (w *hrWindowState) addAt(now time.Time, values []float32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ppg.add(now, values)
	if now.Sub(w.lastEst) < time.Second {
		return
	}
	w.lastEst = now
	if bpm, q, _, ok := w.ppg.estimate(); ok {
		w.estimates = append(w.estimates, bpm)
		w.quality = q
	}
}

// runHRMonitor measures heart rate in windows until ctx ends. It pauses
// while a diagnostic field test owns the USF stream.
func runHRMonitor(ctx context.Context, rt *osRuntime) {
	first := true
	for {
		hrEnabled := rt == nil || rt.sensors == nil || rt.sensors.IsFeatureEnabled(sensorFeatureHR)
		// The user's HR toggle (watch or companion app) also stops the LEDs.
		if hrEnabled && activeFieldTest.Load() == nil {
			first = measureHeartRate(rt, first)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(hrInterval - hrWindow):
		}
	}
}

// measureHeartRate runs one window and returns whether the next one still
// needs to load the USF registry.
func measureHeartRate(rt *osRuntime, needRegistry bool) bool {
	w := &hrWindowState{}
	obs := w.onSample
	usfSampleObserver.Store(&obs)
	args := []string{"--all-ppg", strconv.Itoa(int(hrWindow.Seconds()))}
	if needRegistry {
		args = append([]string{"--init-registry"}, args...)
	}
	err := runDiagNanohubUSF(io.Discard, args, rt)
	usfSampleObserver.CompareAndSwap(&obs, nil)

	w.mu.Lock()
	bpm, ok := hrWindowResult(w.estimates)
	n, q, samples := len(w.estimates), w.quality, w.ppg.samples
	w.mu.Unlock()

	hrStatus.Lock()
	hrStatus.windows++
	if err != nil {
		hrStatus.lastErr = err.Error()
	}
	if ok {
		hrStatus.lastAt, hrStatus.lastBPM, hrStatus.lastQuality = time.Now(), bpm, q
	} else {
		hrStatus.misses++
	}
	hrStatus.Unlock()

	if rt != nil && rt.logs != nil {
		switch {
		case err != nil:
			rt.logs.Log("warn", "hr", "measurement window failed: %v", err)
		case ok:
			rt.logs.Log("info", "hr", "heart rate %.0f bpm (estimates=%d q=%.2f samples=%d)", bpm, n, q, samples)
		default:
			rt.logs.Log("info", "hr", "no reliable pulse (estimates=%d samples=%d); watch off the wrist?", n, samples)
		}
	}
	if ok && rt != nil && rt.sensors != nil {
		rt.sensors.ingestPeriodicHeartRate(uint16(bpm+0.5), hrValidFor)
	}
	return needRegistry && err != nil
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
	if hrStatus.lastErr != "" {
		s += " last_error=" + hrStatus.lastErr
	}
	return s
}
