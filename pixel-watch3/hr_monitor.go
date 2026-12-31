//go:build linux

package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Automatic heart rate. The stock USF HeartRate sensor emits no samples
// under SpellboundOS, so the pulse rate is estimated from the raw USF PPG
// stream (validated on the wrist on 2026-12-10). The fitness service turns
// the PPG LEDs on only for a short window, repeated periodically, as Wear
// OS does at rest.
const (
	hrWindow = 45 * time.Second
	// hrInterval is the time between two windows. The LEDs and the hub's
	// flushes (a wake every 3.8 s) of a window are the largest thing the watch
	// does while it is worn: every 5 minutes made 12 windows an hour, 144 of
	// the 204 wakes an hour of 2026-12-14, and 57 of the 61 windows were
	// rejected for motion or a weak signal. The wearer can measure at once
	// (hrNowAsk) whenever a value is wanted.
	hrInterval   = 15 * time.Minute
	hrValidFor   = hrInterval + time.Minute
	hrMinUpdates = 3
	// hrWorkoutInterval is the time between two windows while a watch app shows
	// a workout that runs on the phone: the screen is on anyway, and the wearer
	// wants the pulse of now, not that of a quarter of an hour ago.
	hrWorkoutInterval = 2 * time.Minute
	hrWorkoutValidFor = 5 * time.Minute
	// The hub holds back PPG samples for at most this long (slot 2 of the
	// StartSampling request, found with diag usf-batch) and then hands them
	// over in one burst, so the application processor can sleep in
	// between. The hub's FIFO holds 95 samples, so in practice the bursts
	// come every 3.8 s at 25 Hz whatever is asked above that.
	hrBatchSlot    = 2
	hrBatchLatency = 30 * time.Second
)

// A window first looks for a wrist. If the first seconds of PPG show no skin
// in front of the sensor, the LEDs go off and the sensor stays off until one
// of the motion sensors (steps, tilt, gaze) fires: a watch lying on a desk
// all night must not keep searching for a wrist.
const (
	// hrProbe is how long a window looks for a wrist before giving up.
	hrProbe = 5 * time.Second
	// hrProbeLate is the latest the verdict may wait for samples: the hub
	// hands them over in bursts, the first one about 3.8 s after the start.
	hrProbeLate = 8 * time.Second
	// hrProbeMinSamples is the least data (2.4 s at 25 Hz) a verdict rests on.
	hrProbeMinSamples = 60
	// hrWristHighPass is the width (1 s at 25 Hz) of the moving average that is
	// taken off the signal first. The first window on the charging cradle read
	// as a wrist because the LED level drifts for a few seconds after the LEDs
	// come on, and a drift is as smooth as a pulse.
	hrWristHighPass = 25
	// hrWristSmooth is the lag-1 autocorrelation of the high-passed signal a
	// contact channel must reach. Sensor noise (white) and drifts stay at
	// about 0 (never above 0.4 in 200 simulated windows of 95 samples with a
	// 2000-count settling), a pulse of 100 counts over 45 counts of noise
	// reaches 0.6 to 0.8 and a clean one 0.9, so the bar sits between.
	hrWristSmooth = 0.5
	// hrMotionHold is the least time between two searches that found no wrist,
	// doubled with every miss up to hrMotionHoldMax, so a watch carried in a
	// bag does not search at every step.
	hrMotionHold    = 10 * time.Second
	hrMotionHoldMax = time.Minute
	// hrNever parks the next window while the sensor rests.
	hrNever = 100 * 24 * time.Hour
)

// ppgAmbientChannels are the PPG channels that follow the room light (mains
// flicker, offset steps: their spread jumps by a factor of 50 on a desk), so
// they say nothing about skin.
var ppgAmbientChannels = map[int]bool{0: true, 4: true}

// wristEvidence is what the first seconds of PPG say about a wrist.
type wristEvidence struct {
	found, enough bool
	smooth        float64 // best smoothness of the high-passed signal
	channel       int     // the channel it came from, -1 if none had enough data
	raw           float64 // smoothness of the same channel without the high-pass (log only)
}

// highPass subtracts a centred moving average of the given (odd) width and
// drops half a width at each end, where the average is not complete.
func highPass(x []float64, width int) []float64 {
	half := width / 2
	if len(x) <= 2*half {
		return nil
	}
	out := make([]float64, 0, len(x)-2*half)
	var sum float64
	for i := 0; i < width; i++ {
		sum += x[i]
	}
	for i := half; i+half < len(x); i++ {
		out = append(out, x[i]-sum/float64(width))
		if i+half+1 < len(x) {
			sum += x[i+half+1] - x[i-half]
		}
	}
	return out
}

// lag1 is the lag-1 autocorrelation of x around its mean, 0 for a constant.
func lag1(x []float64) float64 {
	if len(x) < 2 {
		return 0
	}
	var mean float64
	for _, v := range x {
		mean += v
	}
	mean /= float64(len(x))
	var num, den float64
	for i, v := range x {
		d := v - mean
		den += d * d
		if i+1 < len(x) {
			num += d * (x[i+1] - mean)
		}
	}
	if den == 0 {
		return 0
	}
	return num / den
}

// ppgWristEvidence looks for a smooth, pulse-like signal on the contact
// channels of the raw PPG samples taken so far. It is scale free: it needs no
// reading of the LED level, only that what is left after the slow drift is
// removed is not white noise. enough is false until some channel holds
// hrProbeMinSamples samples.
func ppgWristEvidence(chans [][]float64) wristEvidence {
	ev := wristEvidence{channel: -1}
	for c, raw := range chans {
		if ppgAmbientChannels[c] || len(raw) < hrProbeMinSamples {
			continue
		}
		ev.enough = true
		r := lag1(highPass(raw, hrWristHighPass))
		if ev.channel < 0 || r > ev.smooth {
			ev.smooth, ev.channel, ev.raw = r, c, lag1(raw)
		}
	}
	ev.found = ev.channel >= 0 && ev.smooth >= hrWristSmooth
	return ev
}

// The level of channels 10 and 11 tells skin from anything else. In 85 windows
// worn on 2026-12-16 and 17 their means stayed at 1.5e5 to 2.1e5 and 1.05e4 to
// 2.15e4. On the cradle they were 2.8e4 to 3.0e4 and 720 to 770; off the wrist
// channel 11 was 7.2e4 to 1.05e5, or both 3.5e3 to 3.9e3 near a lamp. A lamp
// flickers so regularly that such windows passed for 58 bpm at a quality of
// 0.92: the shape of the signal alone does not tell. The limits sit midway, on
// a logarithmic scale.
const (
	hrSkinMin10 = 7e4
	hrSkinMin11 = 6e3
	hrSkinMax11 = 4e4
	// hrSkinSamples is how much of the end of the data is read (1 s at 25 Hz):
	// the LEDs have settled by then.
	hrSkinSamples = 25
)

// ppgSkinLevel reads the last n samples. ok is true also when the channels are
// missing: no evidence against a wrist.
func ppgSkinLevel(chans [][]float64, n int) (ok bool, l10, l11 float64) {
	if len(chans) < 12 || len(chans[10]) == 0 || len(chans[11]) == 0 {
		return true, 0, 0
	}
	median := func(x []float64) float64 {
		s := append([]float64(nil), x[max(0, len(x)-n):]...)
		sort.Float64s(s)
		return s[len(s)/2]
	}
	l10, l11 = median(chans[10]), median(chans[11])
	return l10 >= hrSkinMin10 && l11 >= hrSkinMin11 && l11 <= hrSkinMax11, l10, l11
}

// hrRest is whether the sensor is resting because the last search found no
// wrist. Motion ends the rest, but not before the hold after the last miss.
var hrRest struct {
	sync.Mutex
	resting   bool
	motion    bool
	misses    int
	holdUntil time.Time
}

// hrRestMiss records a search that found no wrist and returns when motion may
// start the next one.
func hrRestMiss(boot time.Time) time.Time {
	hrRest.Lock()
	defer hrRest.Unlock()
	hold := hrMotionHold
	for i := 0; i < hrRest.misses && hold < hrMotionHoldMax; i++ {
		hold *= 2
	}
	hrRest.misses++
	hrRest.resting, hrRest.motion = true, false
	hrRest.holdUntil = boot.Add(min(hold, hrMotionHoldMax))
	return hrRest.holdUntil
}

// hrRestFound clears the rest after a window that found a wrist.
func hrRestFound() {
	hrRest.Lock()
	hrRest.resting, hrRest.motion, hrRest.misses = false, false, 0
	hrRest.Unlock()
}

// hrRestStop drops the rest without touching the miss count: a bench request
// or the charger took over.
func hrRestStop() {
	hrRest.Lock()
	hrRest.resting, hrRest.motion = false, false
	hrRest.Unlock()
}

// hrRestPark puts the sensor to rest without counting a miss (on the charger).
func hrRestPark(boot time.Time) {
	hrRest.Lock()
	hrRest.resting, hrRest.motion = true, false
	hrRest.holdUntil = boot.Add(hrMotionHold)
	hrRest.Unlock()
}

// hrMotion is called when any motion sensor reports.
func hrMotion() {
	hrRest.Lock()
	if hrRest.resting {
		hrRest.motion = true
	}
	hrRest.Unlock()
}

// hrRestDue reports whether motion has ended the rest, and if so clears it.
func hrRestDue(boot time.Time) bool {
	hrRest.Lock()
	defer hrRest.Unlock()
	if !hrRest.resting || !hrRest.motion || boot.Before(hrRest.holdUntil) {
		return false
	}
	hrRest.resting, hrRest.motion = false, false
	return true
}

func hrIsResting() bool {
	hrRest.Lock()
	defer hrRest.Unlock()
	return hrRest.resting
}

// hrBench is how a bench request differs from a normal window.
type hrBench int

const (
	hrBenchNone  hrBench = iota
	hrBenchForce         // runs on the charger and for the full length
	hrBenchProbe         // runs on the charger, with the search for a wrist
	hrBenchNow           // the wearer asked: the search, then hrWindowNow, also on the charger
)

// hrRequest asks the fitness service for one window after a delay, even on
// the charger for a bench run (sensors hr-window).
var hrRequest struct {
	sync.Mutex
	pending bool
	bench   hrBench
	delay   time.Duration
}

func requestHRWindow(delay time.Duration, bench hrBench) {
	hrRequest.Lock()
	hrRequest.pending, hrRequest.bench, hrRequest.delay = true, bench, delay
	hrRequest.Unlock()
}

// takeHRRequest returns the pending request, if any, and clears it.
func takeHRRequest() (delay time.Duration, bench hrBench, ok bool) {
	hrRequest.Lock()
	defer hrRequest.Unlock()
	if !hrRequest.pending {
		return 0, hrBenchNone, false
	}
	hrRequest.pending = false
	return hrRequest.delay, hrRequest.bench, true
}

// hrWindowNow is the length of a measurement the wearer asked for: it has to
// be quicker than the periodic window, and 30 s still gives about 23 estimates
// (hrGoodEstimates is 12).
const hrWindowNow = 30 * time.Second

// hrWindowNowMax is how long such a measurement goes on while it has no value
// yet: the wearer who stops moving halfway still gets one.
const hrWindowNowMax = 60 * time.Second

// hrNowStartWait is how long a request may wait for its window to start
// (the fitness service may be busy or the sensor switched off) before the
// wearer is told the sensor is busy.
const hrNowStartWait = 20 * time.Second

type hrNowPhase int

const (
	hrNowIdle      hrNowPhase = iota
	hrNowWaiting              // asked, the window has not started
	hrNowSearching            // looking for the wrist (first seconds)
	hrNowMeasuring            // a wrist was found, the window runs
	hrNowDone                 // finished: see the outcome
)

type hrNowOutcome int

const (
	hrNowNone    hrNowOutcome = iota
	hrNowOK                   // a trustworthy value, in bpm
	hrNowNoWrist              // no skin in front of the sensor
	hrNowStill                // the wearer moved: keep still and try again
	hrNowWeak                 // a weak or inconsistent signal
	hrNowBusy                 // the sensor could not start
)

// hrNow is the measurement the wearer asked for ("measure now"), as the
// screen shows it. Times are boot time, which keeps running in suspend.
var hrNow struct {
	sync.Mutex
	phase   hrNowPhase
	asked   time.Time
	began   time.Time
	length  time.Duration
	outcome hrNowOutcome
	bpm     float64
	doneAt  time.Time
	seq     uint64 // counts finished measurements, so the screen notices a new result
}

// hrNowAsk asks for a measurement at once. It is false when one is already on
// its way.
func hrNowAsk(boot time.Time) bool {
	hrNow.Lock()
	if hrNow.phase == hrNowWaiting || hrNow.phase == hrNowSearching || hrNow.phase == hrNowMeasuring {
		hrNow.Unlock()
		return false
	}
	hrNow.phase, hrNow.asked, hrNow.outcome, hrNow.bpm = hrNowWaiting, boot, hrNowNone, 0
	hrNow.Unlock()
	requestHRWindow(0, hrBenchNow)
	return true
}

// hrCancel asks the fitness service to end the window that runs, if any.
var hrCancel atomic.Bool

// hrNowCancel drops the measurement on screen: no value, no message.
func hrNowCancel() {
	hrNow.Lock()
	if hrNow.phase != hrNowDone {
		hrNow.phase = hrNowIdle
	}
	hrNow.Unlock()
	hrCancel.Store(true)
	hrLiveEnd() // the screen does not wait for the sensor
}

// hrNowWanted says whether somebody is waiting for a window to finish.
func hrNowWanted() bool {
	hrNow.Lock()
	defer hrNow.Unlock()
	return hrNow.phase == hrNowWaiting || hrNow.phase == hrNowSearching || hrNow.phase == hrNowMeasuring
}

// hrNowBegin is called when a window starts; length is how long it will run if
// it finds a wrist.
func hrNowBegin(boot time.Time, length time.Duration) {
	hrNow.Lock()
	if hrNow.phase == hrNowWaiting {
		hrNow.phase, hrNow.began, hrNow.length = hrNowSearching, boot, length
	}
	hrNow.Unlock()
}

// hrNowFound is called when the window has found a wrist.
func hrNowFound() {
	hrNow.Lock()
	if hrNow.phase == hrNowSearching {
		hrNow.phase = hrNowMeasuring
	}
	hrNow.Unlock()
}

// hrNowExtend tells the screen that the measurement goes on.
func hrNowExtend(length time.Duration) {
	hrNow.Lock()
	if hrNow.phase == hrNowMeasuring {
		hrNow.length = length
	}
	hrNow.Unlock()
}

// hrNowFinish closes the measurement somebody is waiting for; without a
// waiter it does nothing, and a second call does nothing.
func hrNowFinish(outcome hrNowOutcome, bpm float64) {
	hrNow.Lock()
	defer hrNow.Unlock()
	switch hrNow.phase {
	case hrNowWaiting, hrNowSearching, hrNowMeasuring:
		hrNow.phase, hrNow.outcome, hrNow.bpm = hrNowDone, outcome, bpm
		hrNow.doneAt = bootTime()
		hrNow.seq++
	}
}

// hrNowView is what the screen draws.
type hrNowView struct {
	Phase   hrNowPhase
	Elapsed time.Duration
	Length  time.Duration
	Outcome hrNowOutcome
	BPM     float64
	DoneAt  time.Time // boot time of the result
	Seq     uint64
}

// hrNowSnapshot reads the state, and gives up on a request whose window never
// started.
func hrNowSnapshot(boot time.Time) hrNowView {
	hrNow.Lock()
	defer hrNow.Unlock()
	if hrNow.phase == hrNowWaiting && boot.Sub(hrNow.asked) > hrNowStartWait {
		hrNow.phase, hrNow.outcome, hrNow.bpm = hrNowDone, hrNowBusy, 0
		hrNow.doneAt = boot
		hrNow.seq++
	}
	v := hrNowView{Phase: hrNow.phase, Length: hrNow.length, Outcome: hrNow.outcome, BPM: hrNow.bpm, DoneAt: hrNow.doneAt, Seq: hrNow.seq}
	if hrNow.phase == hrNowSearching || hrNow.phase == hrNowMeasuring {
		v.Elapsed = max(boot.Sub(hrNow.began), 0)
	}
	return v
}

// hrNowRunning says whether a measurement is on its way (the screen keeps
// lit and redraws every second meanwhile).
func hrNowRunning() bool { return hrNowWanted() }

// hrNowOutcomeFor maps the verdict of a finished window to what the wearer is told.
func hrNowOutcomeFor(ok, measured bool, reason string) hrNowOutcome {
	switch {
	case ok:
		return hrNowOK
	case measured && strings.HasPrefix(reason, "moving"):
		return hrNowStill
	default:
		return hrNowWeak
	}
}

// hrLive is the window running now, automatic or asked for, as the screen
// shows it: a heart that beats at the rate being measured.
var hrLive struct {
	sync.Mutex
	active  bool      // a window is open
	found   bool      // it has found a wrist
	bpm     float64   // the latest estimate, 0 before the first
	updated time.Time // wall time of the latest estimate
}

// hrLiveView is a copy of hrLive.
type hrLiveView struct {
	Active, Found bool
	BPM           float64
}

// hrLiveStale is how old an estimate may be before the heart stops beating
// at its rate (the hub hands samples over every 3.8 s).
const hrLiveStale = 10 * time.Second

func hrLiveBegin() {
	hrLive.Lock()
	hrLive.active, hrLive.found, hrLive.bpm = true, false, 0
	hrLive.Unlock()
}

func hrLiveFound() {
	hrLive.Lock()
	hrLive.found = hrLive.active
	hrLive.Unlock()
}

func hrLiveEstimate(bpm float64) {
	if bpm < hrPlausibleLow || bpm > hrPlausibleHigh {
		return
	}
	hrLive.Lock()
	if hrLive.active {
		hrLive.bpm, hrLive.updated = bpm, time.Now()
	}
	hrLive.Unlock()
}

func hrLiveEnd() {
	hrLive.Lock()
	hrLive.active, hrLive.found, hrLive.bpm = false, false, 0
	hrLive.Unlock()
}

func hrLiveSnapshot() hrLiveView {
	hrLive.Lock()
	defer hrLive.Unlock()
	v := hrLiveView{Active: hrLive.active, Found: hrLive.found}
	if hrLive.active && hrLive.bpm > 0 && time.Since(hrLive.updated) < hrLiveStale {
		v.BPM = hrLive.bpm
	}
	return v
}

// hrSteady is the rate to show while a window runs: the middle of the last
// three estimates, once they agree. A single one can be anything.
func hrSteady(estimates []float64) (float64, bool) {
	if len(estimates) < 3 {
		return 0, false
	}
	last := append([]float64(nil), estimates[len(estimates)-3:]...)
	sort.Float64s(last)
	return last[1], last[2]-last[0] <= hrGoodSpread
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
	rejected     int
	noWrist      int
	lastNoWrist  time.Time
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
	mu sync.Mutex
	// stepsAtStart is the day's step total when the window opened, to tell
	// a window measured while walking (haveSteps false: unknown).
	stepsAtStart uint32
	haveSteps    bool
	ppg          ppgEstimator
	lastEst      time.Time
	estimates    []float64
	qualities    []float64   // of each accepted estimate
	estimateAt   []time.Time // when each was made
	channels     []int       // channel of each accepted estimate

	// The hub's off-body detector reports on change only; a reading of "on
	// body" counts as a wrist, "off body" is only logged.
	obdSeen bool
	obd     float32
	probe   string // evidence of the search for a wrist, for the log line

	// The whole window, for the beat-to-beat rhythm analysis: sample times
	// (s since the first sample) and every channel.
	rhythmT0 time.Time
	rhythmT  []float64
	rhythmX  [][]float64
	// motion counts wrist gestures (tilt, gaze) reported during the window.
	motion int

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

// rhythmMaxSamples bounds the stored window (60 s at 25 Hz plus slack).
const rhythmMaxSamples = 2000

func (w *hrWindowState) addAt(now time.Time, values []float32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ppg.add(now, values)
	if len(w.rhythmT) < rhythmMaxSamples {
		if len(w.rhythmT) == 0 {
			w.rhythmT0 = now
		}
		for len(w.rhythmX) < len(values) {
			w.rhythmX = append(w.rhythmX, make([]float64, len(w.rhythmT)))
		}
		w.rhythmT = append(w.rhythmT, now.Sub(w.rhythmT0).Seconds())
		for i := range w.rhythmX {
			v := 0.0
			if i < len(values) {
				v = float64(values[i])
			}
			w.rhythmX[i] = append(w.rhythmX[i], v)
		}
	}
	if now.Sub(w.lastEst) < time.Second {
		return
	}
	w.lastEst = now
	if bpm, q, ch, ok := w.ppg.estimate(); ok {
		w.estimates = append(w.estimates, bpm)
		w.qualities = append(w.qualities, q)
		w.estimateAt = append(w.estimateAt, now)
		w.channels = append(w.channels, ch)
		if live, steady := hrSteady(w.estimates); steady {
			hrLiveEstimate(live)
		}
	}
}

// noteMotion records a wrist gesture during the window.
func (w *hrWindowState) noteMotion() {
	w.mu.Lock()
	w.motion++
	w.mu.Unlock()
}

// rhythmChannel is the channel the estimator chose most often, skipping the
// ambient ones; -1 if none.
func rhythmChannel(chosen []int) int {
	count := map[int]int{}
	best := -1
	for _, c := range chosen {
		if ppgAmbientChannels[c] {
			continue
		}
		count[c]++
		if best < 0 || count[c] > count[best] {
			best = c
		}
	}
	return best
}

// windowRhythm runs the rhythm analysis on a window's best channel.
func windowRhythm(t []float64, x [][]float64, chosen []int) *rhythmResult {
	ch := rhythmChannel(chosen)
	if ch < 0 || ch >= len(x) || len(t) < 100 {
		return nil
	}
	// Times must rise: a hub clock jump can repeat a stamp.
	tt, xx := make([]float64, 0, len(t)), make([]float64, 0, len(t))
	for i, v := range t {
		if len(tt) == 0 || v > tt[len(tt)-1] {
			tt, xx = append(tt, v), append(xx, x[ch][i])
		}
	}
	if len(tt) < 100 {
		return nil
	}
	times, good := detectBeats(tt, xx)
	r := analyzeRhythm(times, good, tt[len(tt)-1]-tt[0])
	return &r
}

// setOffBody records a report of the hub's off-body detector.
func (w *hrWindowState) setOffBody(v float32) {
	w.mu.Lock()
	w.obdSeen, w.obd = true, v
	w.mu.Unlock()
}

// wristVerdict says whether the window has found a wrist, from the hub's
// off-body detector or the smoothness of the PPG. enough is false while there
// is too little data to tell.
func (w *hrWindowState) wristVerdict() (found, enough bool, detail string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ev := ppgWristEvidence(w.ppg.chans)
	obd := "none"
	if w.obdSeen {
		obd = fmt.Sprintf("%.0f", w.obd)
	}
	skin, l10, l11 := ppgSkinLevel(w.ppg.chans, hrSkinSamples)
	detail = fmt.Sprintf("samples=%d smooth=%.2f ch=%d raw=%.2f offbody=%s level=%.3g/%.3g", w.ppg.samples, ev.smooth, ev.channel, ev.raw, obd, l10, l11)
	if w.obdSeen && w.obd >= 0.5 {
		return true, true, detail
	}
	// A pulse at the wrong level: look on until hrProbeLate, the LEDs may still
	// be settling.
	return ev.found && skin, ev.enough && (skin || !ev.found), detail
}

// setProbe keeps the evidence of the search, so the window's log line carries it.
func (w *hrWindowState) setProbe(detail string) {
	w.mu.Lock()
	w.probe = detail
	w.mu.Unlock()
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

// A window is shown only when it is trustworthy. The estimator has no
// motion compensation: on 2026-12-13, 62 of 71 daytime windows had few
// estimates or a low quality and gave 222, 207, 171 (the walking cadence),
// 44 or 39 bpm, while the windows at rest had 20-35 consistent estimates.
const (
	hrGoodEstimates = 12   // of about 35 in a 45 s window
	hrGoodQuality   = 0.55 // median quality of the estimates
	hrGoodSpread    = 12.0 // bpm between the first and third quartile
	hrMovingSteps   = 10   // steps counted during the window
	hrPlausibleLow  = 35.0
	hrPlausibleHigh = 200.0
)

// hrWindowVerdict decides whether a window's median is shown; reason says
// why not. steps is the number counted during the window, or -1.
func hrWindowVerdict(estimates []float64, quality float64, steps int) (bpm float64, ok bool, reason string) {
	bpm, ok = hrWindowResult(estimates)
	if !ok {
		return 0, false, ""
	}
	sorted := append([]float64(nil), estimates...)
	sort.Float64s(sorted)
	spread := sorted[len(sorted)*3/4] - sorted[len(sorted)/4]
	switch {
	case steps >= hrMovingSteps:
		return bpm, false, fmt.Sprintf("moving (%d steps)", steps)
	case len(estimates) < hrGoodEstimates:
		return bpm, false, fmt.Sprintf("too few estimates (%d)", len(estimates))
	case quality < hrGoodQuality:
		return bpm, false, fmt.Sprintf("low quality (%.2f)", quality)
	case spread > hrGoodSpread:
		return bpm, false, fmt.Sprintf("estimates disagree (spread %.0f bpm)", spread)
	case bpm < hrPlausibleLow || bpm > hrPlausibleHigh:
		return bpm, false, "implausible"
	}
	return bpm, true, ""
}

// hrRunGap is the longest pause between two estimates (one a second) of the
// same steady stretch.
const hrRunGap = 2500 * time.Millisecond

func medianOf(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := append([]float64(nil), x...)
	sort.Float64s(s)
	return s[len(s)/2]
}

// hrSteadyRun finds the longest stretch of a window with a clear pulse: at
// least hrGoodEstimates in a row without a pause, all within hrGoodSpread of
// each other, with a good quality. On a bicycle the wrist is still only now and
// then (2026-12-31: every window of a one hour ride was rejected as a whole),
// and the shaken part of a window says nothing against its still part.
func hrSteadyRun(estimates, qualities []float64, at []time.Time) (bpm, quality float64, n int) {
	if len(qualities) != len(estimates) || len(at) != len(estimates) {
		return 0, 0, 0
	}
	for from := range estimates {
		lo, hi := estimates[from], estimates[from]
		to := from + 1
		for ; to < len(estimates) && at[to].Sub(at[to-1]) <= hrRunGap; to++ {
			l, h := min(lo, estimates[to]), max(hi, estimates[to])
			if h-l > hrGoodSpread {
				break
			}
			lo, hi = l, h
		}
		if to-from < hrGoodEstimates || to-from <= n {
			continue
		}
		b, q := medianOf(estimates[from:to]), medianOf(qualities[from:to])
		if q >= hrGoodQuality && b >= hrPlausibleLow && b <= hrPlausibleHigh {
			bpm, quality, n = b, q, to-from
		}
	}
	return bpm, quality, n
}

// verdictLocked judges the window so far: as a whole, or by its longest steady
// stretch (run is that stretch's length, 0 for the whole window).
func (w *hrWindowState) verdictLocked(steps int) (bpm, quality float64, run int, ok bool, reason string) {
	quality = medianOf(w.qualities)
	bpm, ok, reason = hrWindowVerdict(w.estimates, quality, steps)
	if ok || reason == "" || steps >= hrMovingSteps {
		return bpm, quality, 0, ok, reason
	}
	if b, q, n := hrSteadyRun(w.estimates, w.qualities, w.estimateAt); n > 0 {
		return b, q, n, true, ""
	}
	return bpm, quality, 0, false, reason
}

// stepsLocked is the number of steps since the window opened, or -1.
func (w *hrWindowState) stepsLocked() int {
	if w.haveSteps {
		if now, ok := currentStepTotal(); ok && now >= w.stepsAtStart {
			return int(now - w.stepsAtStart)
		}
	}
	return -1
}

// settled reports whether the window would give a value if it ended now.
func (w *hrWindowState) settled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _, _, ok, _ := w.verdictLocked(w.stepsLocked())
	return ok
}

// finishHRWindow reports one window measured by the fitness service.
func finishHRWindow(rt *osRuntime, w *hrWindowState) {
	w.mu.Lock()
	steps := w.stepsLocked()
	bpm, q, run, ok, reason := w.verdictLocked(steps)
	measured := ok || reason != ""
	skin, l10, l11 := ppgSkinLevel(w.ppg.chans, ppgMaxSamples)
	if !skin { // whatever pulsed, it was not a wrist
		ok, measured = false, false
	}
	n, samples := len(w.estimates), w.ppg.samples
	stats := ppgChannelStats(w.ppg.chans)
	chans := fmt.Sprint(w.channels)
	probe := w.probe
	motion := w.motion
	rhT, rhX, chosen := w.rhythmT, w.rhythmX, append([]int(nil), w.channels...)
	stepsNow, haveStepsNow := currentStepTotal()
	w.mu.Unlock()

	// Beat-to-beat rhythm, only on a window measured on a still wrist: motion
	// makes pulses look irregular.
	still := steps >= 0 && steps <= rhythmStillSteps && motion == 0
	var rhythm *rhythmResult
	if measured && still {
		rhythm = windowRhythm(rhT, rhX, chosen)
	}

	hrStatus.Lock()
	hrStatus.windows++
	switch {
	case ok:
		hrStatus.lastAt, hrStatus.lastBPM, hrStatus.lastQuality = time.Now(), bpm, q
	case measured:
		hrStatus.rejected++
	default:
		hrStatus.misses++
	}
	hrStatus.Unlock()

	var line string
	if ok {
		line = fmt.Sprintf("heart rate %.0f bpm (estimates=%d q=%.2f samples=%d steps=%d ch=%s) %s", bpm, n, q, samples, steps, chans, stats)
	} else if measured {
		line = fmt.Sprintf("heart rate rejected: %s; median %.0f bpm (estimates=%d q=%.2f samples=%d steps=%d ch=%s) %s",
			reason, bpm, n, q, samples, steps, chans, stats)
	} else {
		line = fmt.Sprintf("no reliable pulse (estimates=%d samples=%d); watch off the wrist? %s", n, samples, stats)
	}
	if ok && run > 0 {
		line += fmt.Sprintf(" | from a steady stretch of %d estimates", run)
	}
	if !skin {
		line += fmt.Sprintf(" | not skin: level=%.3g/%.3g", l10, l11)
	}
	if probe != "" {
		line += " | wrist search: " + probe
	}
	switch {
	case rhythm != nil:
		line += " | " + rhythm.String()
	case measured && !still:
		line += fmt.Sprintf(" | rhythm skipped: moving (steps=%d gestures=%d)", steps, motion)
	}
	if rt != nil && rt.logs != nil {
		rt.logs.Log("info", "hr", "%s", line)
	}
	now := time.Now().UTC()
	if rt != nil && rt.clock != nil {
		now = rt.clock.LocalTime(now)
	}
	appendHRWindowLog(now.Format(time.RFC3339) + " " + line)
	keepHRRaw(now, line, rhT, rhX)
	if ok && rt != nil && rt.sensors != nil {
		valid := hrValidFor
		if phoneWorkoutLive(bootTime()) {
			valid = hrWorkoutValidFor
		}
		rt.sensors.ingestPeriodicHeartRate(uint16(bpm+0.5), valid)
	}
	if ok {
		healthLog.recordHeartRate(time.Now(), uint16(bpm+0.5))
	}
	// Heart alerts: each needs several windows that agree; a suspicious one
	// brings the next window forward.
	cfg := defaultOSConfig()
	if rt != nil && rt.store != nil {
		cfg = rt.store.Config()
	}
	workout := rt != nil && rt.workouts != nil && rt.workouts.Active() != nil || phoneWorkoutLive(bootTime())
	alerts, next := heartMon.observe(heartWindow{
		At: time.Now(), Wrist: measured, RateOK: ok, BPM: bpm, Still: still,
		Steps: stepsNow, HaveSteps: haveStepsNow, Workout: workout, Rhythm: rhythm,
	}, cfg, effectiveLanguage(cfg.Language))
	raiseHeartAlerts(rt, alerts)
	if next > 0 && fitnessFeatureOn(rt, sensorFeatureHR) {
		requestHRWindow(next, hrBenchNone)
	}
	// Last, so a screen that sees the result also sees the value.
	if !skin {
		hrNowFinish(hrNowNoWrist, 0)
		return
	}
	hrNowFinish(hrNowOutcomeFor(ok, measured, reason), bpm)
}

// finishHRProbe reports a window that found no wrist and was cut short.
func finishHRProbe(rt *osRuntime, detail string, resting bool) {
	hrStatus.Lock()
	hrStatus.windows++
	hrStatus.noWrist++
	hrStatus.lastNoWrist = time.Now()
	hrStatus.Unlock()

	next := "next window on schedule"
	if resting {
		next = "sensor off until motion"
	}
	line := fmt.Sprintf("no wrist within %s (%s); %s", hrProbe, detail, next)
	if rt != nil && rt.logs != nil {
		rt.logs.Log("info", "hr", "%s", line)
	}
	now := time.Now().UTC()
	if rt != nil && rt.clock != nil {
		now = rt.clock.LocalTime(now)
	}
	appendHRWindowLog(now.Format(time.RFC3339) + " " + line)
}

func formatHRStatus() string {
	hrStatus.Lock()
	defer hrStatus.Unlock()
	last := "none yet"
	if !hrStatus.lastAt.IsZero() {
		last = fmt.Sprintf("%.0f bpm q=%.2f %s ago", hrStatus.lastBPM, hrStatus.lastQuality,
			time.Since(hrStatus.lastAt).Truncate(time.Second))
	}
	s := fmt.Sprintf("Heart rate monitor: every %s for %s; last %s; windows=%d misses=%d rejected=%d",
		hrInterval, hrWindow, last, hrStatus.windows, hrStatus.misses, hrStatus.rejected)
	if hrStatus.noWrist > 0 {
		s += fmt.Sprintf(" no_wrist=%d", hrStatus.noWrist)
	}
	if v := hrNowSnapshot(bootTime()); v.Phase != hrNowIdle {
		names := [...]string{"idle", "waiting for the sensor", "looking for the wrist", "measuring", "done"}
		out := [...]string{"-", "ok", "no wrist", "keep still", "weak signal", "sensor busy"}
		s += fmt.Sprintf(" [measure now: %s", names[v.Phase])
		if v.Phase == hrNowDone {
			s += fmt.Sprintf(" (%s, %.0f bpm)", out[v.Outcome], v.BPM)
		} else if v.Phase >= hrNowSearching {
			s += fmt.Sprintf(" %s of %s", v.Elapsed.Truncate(time.Second), v.Length)
		}
		s += "]"
	}
	if hrIsResting() {
		s += " [sensor off: no wrist found, waits for motion]"
	}
	if hrStatus.chargerSkips > 0 {
		s += fmt.Sprintf(" skipped_on_charger=%d", hrStatus.chargerSkips)
	}
	if hrStatus.strayFrames > 0 {
		s += fmt.Sprintf(" stray_frames=%d", hrStatus.strayFrames)
	}
	return s
}
