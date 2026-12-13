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
	quality      float64
	channels     []int // channel of each accepted estimate

	// The hub's off-body detector reports on change only; a reading of "on
	// body" counts as a wrist, "off body" is only logged.
	obdSeen bool
	obd     float32
	probe   string // evidence of the search for a wrist, for the log line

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
	detail = fmt.Sprintf("samples=%d smooth=%.2f ch=%d raw=%.2f offbody=%s", w.ppg.samples, ev.smooth, ev.channel, ev.raw, obd)
	if w.obdSeen && w.obd >= 0.5 {
		return true, true, detail
	}
	return ev.found, ev.enough, detail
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
	hrGoodQuality   = 0.55 // quality of the last estimate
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

// finishHRWindow reports one window measured by the fitness service.
func finishHRWindow(rt *osRuntime, w *hrWindowState) {
	w.mu.Lock()
	steps := -1
	if w.haveSteps {
		if now, ok := currentStepTotal(); ok && now >= w.stepsAtStart {
			steps = int(now - w.stepsAtStart)
		}
	}
	bpm, ok, reason := hrWindowVerdict(w.estimates, w.quality, steps)
	measured := ok || reason != ""
	n, q, samples := len(w.estimates), w.quality, w.ppg.samples
	stats := ppgChannelStats(w.ppg.chans)
	chans := fmt.Sprint(w.channels)
	probe := w.probe
	w.mu.Unlock()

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
	if probe != "" {
		line += " | wrist search: " + probe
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
	if ok {
		healthLog.recordHeartRate(time.Now(), uint16(bpm+0.5))
	}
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
