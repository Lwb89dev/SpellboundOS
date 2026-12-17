//go:build linux

package main

import (
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHRWindowResult(t *testing.T) {
	if _, ok := hrWindowResult([]float64{70, 72}); ok {
		t.Fatal("two estimates accepted")
	}
	if bpm, ok := hrWindowResult([]float64{90, 71, 70, 72, 140}); !ok || bpm != 72 {
		t.Fatalf("median=%v ok=%v", bpm, ok)
	}
}

func TestHRWindowStateEstimatesFromPPG(t *testing.T) {
	w := &hrWindowState{}
	raw := synthPPG(64, 25, 20, 3, 5)
	base := time.Now()
	for i, v := range raw {
		w.addAt(base.Add(time.Duration(i)*40*time.Millisecond), []float32{float32(v)})
	}
	bpm, ok := hrWindowResult(w.estimates)
	if !ok || bpm < 61 || bpm > 67 {
		t.Fatalf("bpm=%.1f ok=%v n=%d", bpm, ok, len(w.estimates))
	}
}

func TestPeriodicHeartRateStaysValid(t *testing.T) {
	rt := &osRuntime{}
	sm := newSensorManager(rt, t.TempDir())
	sm.ingestPeriodicHeartRate(72, time.Hour)
	if snap := sm.Snapshot(); !snap.HasHeartRate || snap.HeartRateBPM != 72 {
		t.Fatalf("periodic HR not visible: %+v", snap)
	}
	sm.mu.Lock()
	sm.heartRateAt = time.Now().Add(-2 * time.Hour)
	sm.mu.Unlock()
	if sm.Snapshot().HasHeartRate {
		t.Fatal("expired periodic HR still visible")
	}
	if !strings.Contains(formatHRStatus(), "every 15m0s") {
		t.Fatal(formatHRStatus())
	}
}

func TestPPGChannelStatsAndWindowLog(t *testing.T) {
	got := ppgChannelStats([][]float64{{1, 3}, nil, {5, 5}})
	if got != "c0=2/1 c2=5/0" {
		t.Fatalf("stats %q", got)
	}
	hrWindowLogPath = filepath.Join(t.TempDir(), "fitness", "hr_windows.log")
	defer func() { hrWindowLogPath = "" }()
	appendHRWindowLog("a")
	appendHRWindowLog("b")
	raw, err := os.ReadFile(hrWindowLogPath)
	if err != nil || string(raw) != "a\nb\n" {
		t.Fatalf("log %q %v", raw, err)
	}
	if info, _ := os.Stat(hrWindowLogPath); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

// The hub hands PPG samples over in bursts: every sample of a burst arrives
// at the same moment, so the stamps must carry the 25 Hz spacing.
func TestHRWindowStateBurstsGiveSamePulse(t *testing.T) {
	raw := synthPPG(64, 25, 20, 3, 5)
	streamed := &hrWindowState{}
	base := time.Now()
	for i, v := range raw {
		streamed.addAt(base.Add(time.Duration(i)*40*time.Millisecond), []float32{float32(v)})
	}
	want, ok := hrWindowResult(streamed.estimates)
	if !ok {
		t.Fatal("reference window has no result")
	}

	bursty := &hrWindowState{}
	const burst = 95 // the hub FIFO, 3.8 s
	for i, v := range raw {
		arrival := base.Add(time.Duration(i/burst+1) * burst * 40 * time.Millisecond)
		bursty.addStamped(arrival, 5_000_000_000+uint64(i)*40_000_000, []float32{float32(v)})
	}
	got, ok := hrWindowResult(bursty.estimates)
	if !ok || got < want-2 || got > want+2 {
		t.Fatalf("bursts: %.1f bpm ok=%v n=%d, streaming gave %.1f", got, ok, len(bursty.estimates), want)
	}
	if r := bursty.ppg.rate(); r < 24.9 || r > 25.1 {
		t.Fatalf("rate %.2f Hz, want 25", r)
	}
}

func TestHRWindowStateRebasesOnStampJump(t *testing.T) {
	w := &hrWindowState{}
	now := time.Now()
	for i := 0; i < 10; i++ {
		w.addStamped(now, 1_000_000_000+uint64(i)*40_000_000, []float32{1})
	}
	before := w.lastAt
	// The hub clock restarts: the new stamps are far below the old ones.
	w.addStamped(now.Add(time.Second), 100, []float32{1})
	if w.lastAt.Before(before) {
		t.Fatalf("time went back by %s", before.Sub(w.lastAt))
	}
	w.addStamped(now.Add(time.Second), 100+40_000_000, []float32{1})
	if d := w.lastAt.Sub(before); d < 0 || d > time.Second {
		t.Fatalf("after the restart the axis moved by %s", d)
	}
	// A forward jump beyond hubStampJump starts a new base too.
	last := w.lastAt
	w.addStamped(now.Add(2*time.Second), 100+40_000_000+uint64(time.Hour), []float32{1})
	if w.lastAt.Sub(last) > time.Second {
		t.Fatalf("a one-hour jump moved the axis by %s", w.lastAt.Sub(last))
	}
}

func TestHRWindowRequestIsTakenOnce(t *testing.T) {
	takeHRRequest() // clear leftovers
	if _, _, ok := takeHRRequest(); ok {
		t.Fatal("request without asking")
	}
	requestHRWindow(40*time.Second, hrBenchProbe)
	delay, bench, ok := takeHRRequest()
	if !ok || delay != 40*time.Second || bench != hrBenchProbe {
		t.Fatalf("got %v %v %v", delay, bench, ok)
	}
	if _, _, ok := takeHRRequest(); ok {
		t.Fatal("request taken twice")
	}
}

// ppgFrames builds 12-channel PPG samples like the hub's: six pairs, the
// first and fifth of them following the room light, the others the LEDs. The
// desk levels and the noise (about 45 counts on every channel) are those read
// from a night of windows with the watch lying on a table.
func ppgFrames(n int, seed int64, led func(i int, ch int) float64, ambient func(i int) float64) [][]float32 {
	rng := rand.New(rand.NewSource(seed))
	levels := []float64{1950, 2900, 1.08e5, 1.14e5, 1480, 2380, 2.7e5, 2.87e5, 2050, 2990, 850, 810}
	out := make([][]float32, n)
	for i := range out {
		row := make([]float32, len(levels))
		for c, lvl := range levels {
			v := lvl + 45*rng.NormFloat64()
			switch c {
			case 0, 4:
				v += ambient(i)
			case 2, 3, 6, 7:
				v += led(i, c)
			}
			row[c] = float32(v)
		}
		out[i] = row
	}
	return out
}

// onSkin gives frames the level of channels 10 and 11 read on a worn watch.
func onSkin(frames [][]float32) [][]float32 {
	for _, f := range frames {
		f[10], f[11] = f[10]+1.8e5, f[11]+1.5e4
	}
	return frames
}

func feedBurst(w *hrWindowState, frames [][]float32) {
	base := time.Now()
	for i, f := range frames {
		w.addStamped(base, 5_000_000_000+uint64(i)*40_000_000, f)
	}
}

func TestWristVerdictFromTheFirstBurst(t *testing.T) {
	none := func(int, int) float64 { return 0 }
	still := func(int) float64 { return 0 }

	// A desk: noise only on every channel, as in the night log.
	desk := &hrWindowState{}
	feedBurst(desk, ppgFrames(95, 1, none, still))
	if found, enough, detail := desk.wristVerdict(); found || !enough {
		t.Fatalf("desk: found=%v enough=%v (%s)", found, enough, detail)
	}

	// A desk in a flickering room: the ambient channels swing by thousands of
	// counts, smoothly, and must not pass for skin.
	flicker := &hrWindowState{}
	feedBurst(flicker, ppgFrames(95, 2, none, func(i int) float64 { return 2500 * math.Sin(float64(i)/4) }))
	if found, _, detail := flicker.wristVerdict(); found {
		t.Fatalf("ambient flicker taken for a wrist (%s)", detail)
	}

	// A wrist: a 72 bpm pulse, 300 counts on the LED channels.
	pulse := func(i int, ch int) float64 { return 300 * math.Sin(2*math.Pi*1.2*float64(i)/25) }
	wrist := &hrWindowState{}
	feedBurst(wrist, onSkin(ppgFrames(95, 3, pulse, still)))
	if found, enough, detail := wrist.wristVerdict(); !found || !enough {
		t.Fatalf("wrist: found=%v enough=%v (%s)", found, enough, detail)
	}

	// Too little data for a verdict, whatever it looks like.
	short := &hrWindowState{}
	feedBurst(short, onSkin(ppgFrames(hrProbeMinSamples-1, 4, pulse, still)))
	if found, enough, _ := short.wristVerdict(); found || enough {
		t.Fatalf("short: found=%v enough=%v", found, enough)
	}

	// A dead (constant) channel is not skin.
	flat := make([][]float64, 12)
	for c := range flat {
		flat[c] = make([]float64, 95)
		for i := range flat[c] {
			flat[c][i] = 1000
		}
	}
	if ev := ppgWristEvidence(flat); ev.found {
		t.Fatal("a constant signal was taken for a wrist")
	}
}

// The first search on the charging cradle took the LED level settling after
// switch-on for a pulse: a drift is as smooth as a pulse, so only what is left
// after the slow part is removed counts.
func TestWristVerdictIgnoresDriftAndSettling(t *testing.T) {
	still := func(int) float64 { return 0 }
	drifts := map[string]func(i int, ch int) float64{
		"ramp":     func(i, ch int) float64 { return 1500 * float64(i) / 95 },
		"settling": func(i, ch int) float64 { return 2000 * math.Exp(-float64(i)/25/1.5) },
		"slow":     func(i, ch int) float64 { return 300 * math.Sin(2*math.Pi*0.2*float64(i)/25) },
	}
	for name, led := range drifts {
		for seed := int64(10); seed < 30; seed++ {
			w := &hrWindowState{}
			feedBurst(w, ppgFrames(95, seed, led, still))
			if found, _, detail := w.wristVerdict(); found {
				t.Fatalf("%s (seed %d) taken for a wrist: %s", name, seed, detail)
			}
		}
	}
	// A pulse on top of the same settling is still a wrist.
	both := func(i, ch int) float64 {
		return 2000*math.Exp(-float64(i)/25/1.5) + 150*math.Sin(2*math.Pi*1.2*float64(i)/25)
	}
	w := &hrWindowState{}
	feedBurst(w, onSkin(ppgFrames(95, 40, both, still)))
	if found, _, detail := w.wristVerdict(); !found {
		t.Fatalf("a pulse on a settling level was missed: %s", detail)
	}
	// Weak pulses: 100 counts over 45 counts of noise is found, every time.
	for seed := int64(50); seed < 70; seed++ {
		w := &hrWindowState{}
		feedBurst(w, onSkin(ppgFrames(95, seed, func(i, ch int) float64 { return 100 * math.Sin(2*math.Pi*1.2*float64(i)/25) }, still)))
		if found, _, detail := w.wristVerdict(); !found {
			t.Fatalf("a 100-count pulse missed (seed %d): %s", seed, detail)
		}
	}
}

func TestWindowLineCarriesTheWristSearch(t *testing.T) {
	hrWindowLogPath = filepath.Join(t.TempDir(), "fitness", "hr_windows.log")
	defer func() { hrWindowLogPath = "" }()
	w := &hrWindowState{}
	w.setProbe("samples=95 smooth=0.91 ch=6 raw=0.97 offbody=none")
	finishHRWindow(nil, w)
	raw, err := os.ReadFile(hrWindowLogPath)
	if err != nil || !strings.Contains(string(raw), "| wrist search: samples=95 smooth=0.91 ch=6") {
		t.Fatalf("log %q err %v", raw, err)
	}
}

func TestWristVerdictTakesTheHubsOffBodyReading(t *testing.T) {
	w := &hrWindowState{}
	feedBurst(w, ppgFrames(95, 5, func(int, int) float64 { return 0 }, func(int) float64 { return 0 }))
	w.setOffBody(0)
	if found, _, detail := w.wristVerdict(); found || !strings.Contains(detail, "offbody=0") {
		t.Fatalf("off body: found=%v (%s)", found, detail)
	}
	w.setOffBody(1)
	if found, enough, detail := w.wristVerdict(); !found || !enough || !strings.Contains(detail, "offbody=1") {
		t.Fatalf("on body: found=%v enough=%v (%s)", found, enough, detail)
	}
}

func resetHRRest() {
	hrRestFound()
	hrRest.Lock()
	hrRest.holdUntil = time.Time{}
	hrRest.Unlock()
}

func TestHRRestWaitsForMotionAfterTheHold(t *testing.T) {
	resetHRRest()
	defer resetHRRest()
	boot := time.Unix(1000, 0)

	hrMotion() // not resting: motion is not remembered
	if hrRestDue(boot) {
		t.Fatal("a sensor that is not resting was woken")
	}

	until := hrRestMiss(boot)
	if !hrIsResting() || until.Sub(boot) != hrMotionHold {
		t.Fatalf("resting=%v hold=%s", hrIsResting(), until.Sub(boot))
	}
	if hrRestDue(boot.Add(time.Hour)) {
		t.Fatal("rest ended with no motion, only because time passed")
	}
	hrMotion()
	if hrRestDue(boot.Add(hrMotionHold - time.Second)) {
		t.Fatal("motion started a search inside the hold")
	}
	if !hrRestDue(boot.Add(hrMotionHold)) || hrIsResting() {
		t.Fatal("motion after the hold did not end the rest")
	}
	if hrRestDue(boot.Add(2 * hrMotionHold)) {
		t.Fatal("one motion started two searches")
	}
}

func TestHRRestHoldDoublesWithEveryMissAndResetsOnAWrist(t *testing.T) {
	resetHRRest()
	defer resetHRRest()
	boot := time.Unix(2000, 0)
	var holds []time.Duration
	for i := 0; i < 6; i++ {
		holds = append(holds, hrRestMiss(boot).Sub(boot))
	}
	want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute, time.Minute}
	for i := range want {
		if holds[i] != want[i] {
			t.Fatalf("hold after miss %d = %s, want %s (all: %v)", i+1, holds[i], want[i], holds)
		}
	}
	hrRestFound()
	if hrIsResting() {
		t.Fatal("still resting after a wrist was found")
	}
	if got := hrRestMiss(boot).Sub(boot); got != hrMotionHold {
		t.Fatalf("hold after a wrist = %s, want %s", got, hrMotionHold)
	}
}

func TestHRRestParkOnChargerAndBenchRequest(t *testing.T) {
	resetHRRest()
	defer resetHRRest()
	boot := time.Unix(3000, 0)
	hrRestPark(boot)
	hrMotion()
	if !hrRestDue(boot.Add(hrMotionHold)) {
		t.Fatal("motion did not end the rest on the charger")
	}
	hrRestPark(boot)
	hrRestStop()
	hrMotion()
	if hrRestDue(boot.Add(time.Hour)) || hrIsResting() {
		t.Fatal("a bench request did not take the sensor out of rest")
	}
}

func TestHRStatusSaysWhenTheSensorRests(t *testing.T) {
	resetHRRest()
	defer resetHRRest()
	if strings.Contains(formatHRStatus(), "waits for motion") {
		t.Fatal(formatHRStatus())
	}
	hrRestMiss(time.Unix(4000, 0))
	finishHRProbe(nil, "samples=95 smooth=0.01 ch=3 offbody=none", true)
	got := formatHRStatus()
	if !strings.Contains(got, "waits for motion") || !strings.Contains(got, "no_wrist=") {
		t.Fatal(got)
	}
}

func steadyEstimates(n int, bpm float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = bpm + float64(i%3) - 1
	}
	return out
}

func TestHRWindowVerdict(t *testing.T) {
	if bpm, ok, why := hrWindowVerdict(steadyEstimates(35, 72), 0.92, 0); !ok || bpm != 72 || why != "" {
		t.Fatalf("a window at rest: %v %v %q", bpm, ok, why)
	}
	if _, ok, why := hrWindowVerdict(steadyEstimates(35, 72), 0.92, -1); !ok {
		t.Fatalf("unknown steps rejected the window: %q", why)
	}
	if _, ok, why := hrWindowVerdict(steadyEstimates(20, 171), 0.72, 60); ok || why != "moving (60 steps)" {
		t.Fatalf("walking window: %v %q", ok, why)
	}
	if _, ok, why := hrWindowVerdict(steadyEstimates(9, 222), 0.43, 0); ok || why != "too few estimates (9)" {
		t.Fatalf("few estimates: %v %q", ok, why)
	}
	if _, ok, why := hrWindowVerdict(steadyEstimates(20, 80), 0.41, 0); ok || why != "low quality (0.41)" {
		t.Fatalf("low quality: %v %q", ok, why)
	}
	scattered := []float64{44, 50, 61, 75, 88, 95, 110, 120, 133, 140, 150, 160, 170, 180}
	if _, ok, why := hrWindowVerdict(scattered, 0.8, 0); ok || why == "" {
		t.Fatalf("scattered estimates accepted (%q)", why)
	}
	if _, ok, why := hrWindowVerdict([]float64{70, 71}, 0.9, 0); ok || why != "" {
		t.Fatalf("a miss: %v %q", ok, why)
	}
}

// Levels of real windows (mean of channels 10 and 11). The cradle of
// 2026-12-17 21:06 showed 144 bpm; the two beside a lamp were kept as 58 bpm.
func TestOnlySkinCountsAsAWrist(t *testing.T) {
	pulse := func(i, ch int) float64 { return 300 * math.Sin(2*math.Pi*2.4*float64(i)/25) }
	still := func(int) float64 { return 0 }
	for _, c := range []struct {
		name     string
		l10, l11 float32
		worn     bool
	}{
		{"worn, lowest", 1.54e5, 1.05e4, true}, {"worn, usual", 1.85e5, 1.6e4, true}, {"worn, highest", 2.08e5, 2.15e4, true},
		{"cradle", 2.97e4, 770, false}, {"desk", 1.06e5, 7.52e4, false}, {"desk 2", 1.53e5, 1.05e5, false},
		{"lamp", 3.86e3, 3.46e3, false}, {"night", 9.76e4, 7.2e4, false},
	} {
		frames := ppgFrames(95, 7, pulse, still)
		for _, f := range frames {
			f[10], f[11] = c.l10, c.l11
		}
		w := &hrWindowState{}
		feedBurst(w, frames)
		found, enough, detail := w.wristVerdict()
		if found != c.worn || enough != c.worn {
			t.Errorf("%s: found=%v enough=%v (%s)", c.name, found, enough, detail)
		}

		// The verdict at the end holds too: the watch may come off meanwhile.
		resetHRNow(t)
		hrNowAsk(time.Unix(100, 0))
		hrNowBegin(time.Unix(101, 0), hrWindowNow)
		w.quality, w.estimates = 0.92, nil
		for i := 0; i < 30; i++ {
			w.estimates = append(w.estimates, 58)
		}
		finishHRWindow(nil, w)
		want := hrNowNoWrist
		if c.worn {
			want = hrNowOK
		}
		if v := hrNowSnapshot(time.Unix(130, 0)); v.Outcome != want {
			t.Errorf("%s: told %+v", c.name, v)
		}
	}
}

func TestTheLiveRateWaitsForEstimatesThatAgree(t *testing.T) {
	for _, c := range []struct {
		in     []float64
		want   float64
		steady bool
	}{{nil, 0, false}, {[]float64{144}, 0, false}, {[]float64{70, 144, 71}, 0, false}, {[]float64{144, 70, 74, 71}, 71, true}} {
		if got, ok := hrSteady(c.in); ok != c.steady || ok && got != c.want {
			t.Errorf("%v: %v %v", c.in, got, ok)
		}
	}
}
