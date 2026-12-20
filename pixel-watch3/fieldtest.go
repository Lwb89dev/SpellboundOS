//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The Gate D field test runs heart rate (stock USF HeartRate plus a local
// estimate from raw PPG) and a QMI_LOC GNSS session in the background, and
// shows live values on the display. It is started on the console while the
// watch is on the cradle; the owner then unplugs it, wears it and walks
// outside, since the USB console does not come back after an unplug.
// Everything stays in RAM: no RTC, NV or partition writes.

const (
	ppgWindow     = 8 * time.Second
	ppgMaxSamples = 512
	ppgMinQuality = 0.4
	ftLogCap      = 512 * 1024
)

// ppgEstimator estimates pulse rate from raw multi-channel PPG samples by
// normalized autocorrelation over the last few seconds, picking the channel
// with the strongest periodicity in the 40-200 bpm band.
type ppgEstimator struct {
	chans   [][]float64
	samples int
	first   time.Time
	last    time.Time
}

func (p *ppgEstimator) add(at time.Time, values []float32) {
	if p.samples == 0 {
		p.first = at
	}
	p.samples++
	p.last = at
	for len(p.chans) < len(values) {
		p.chans = append(p.chans, nil)
	}
	for i, v := range values {
		ch := append(p.chans[i], float64(v))
		if len(ch) > ppgMaxSamples {
			ch = ch[len(ch)-ppgMaxSamples:]
		}
		p.chans[i] = ch
	}
}

// rate is the long-run sample rate seen on the wire. Samples arrive in small
// batches, so per-sample arrival times are not usable.
func (p *ppgEstimator) rate() float64 {
	span := p.last.Sub(p.first).Seconds()
	if p.samples < 50 || span < 4 {
		return 0
	}
	return float64(p.samples-1) / span
}

// estimate returns bpm, quality (peak normalized autocorrelation) and channel.
func (p *ppgEstimator) estimate() (bpm, quality float64, channel int, ok bool) {
	fs := p.rate()
	if fs < 5 || fs > 500 {
		return 0, 0, -1, false
	}
	return estimatePulse(p.chans, fs)
}

// ppgFlickerMargin is how close (bpm) a channel's rate may come to the
// rhythm of the room light before it is taken for the light.
const ppgFlickerMargin = 4.0

// estimatePulse picks the channel with the strongest pulse. On the watch's
// PPG (12 channels) the room-light channels never count: a lamp's flicker,
// sampled at 25 Hz, folds down to a smooth wave near 1 Hz, and on 2026-12-20
// almost every window that read 58-59 bpm (the owner's pulse was 75-78) had
// taken channel 4, the ambient one, or channel 5 next to it. When the room
// light has a clear rhythm, that rhythm is also struck from the other
// channels, which then show their next peak, or nothing.
func estimatePulse(chans [][]float64, fs float64) (bpm, quality float64, channel int, ok bool) {
	n := int(ppgWindow.Seconds() * fs)
	channel = -1
	if n < 16 {
		return 0, 0, -1, false
	}
	ambient := len(chans) >= ppgAmbientMinChannels
	flicker := 0.0
	if ambient {
		var fq float64
		for c, raw := range chans {
			if !ppgAmbientChannels[c] || len(raw) < n {
				continue
			}
			if b, q := pulseFromSeries(raw[len(raw)-n:], fs, 0); q >= ppgMinQuality && q > fq {
				flicker, fq = b, q
			}
		}
	}
	for c, raw := range chans {
		if len(raw) < n || ambient && ppgAmbientChannels[c] {
			continue
		}
		b, q := pulseFromSeries(raw[len(raw)-n:], fs, flicker)
		if q > quality {
			bpm, quality, channel = b, q, c
		}
	}
	return bpm, quality, channel, channel >= 0 && quality >= ppgMinQuality
}

// ppgAmbientMinChannels: only a stream this wide is the watch's PPG, whose
// channels ppgAmbientChannels names.
const ppgAmbientMinChannels = 8

func movingAverage(x []float64, w int) []float64 {
	if w < 1 {
		w = 1
	}
	out := make([]float64, len(x))
	var sum float64
	for i := range x {
		sum += x[i]
		if i >= w {
			sum -= x[i-w]
		}
		out[i] = sum / float64(min(i+1, w))
	}
	return out
}

// pulseFromSeries estimates the rate of one channel. avoid, when not 0, is a
// rate (bpm) known to be the room light: peaks within ppgFlickerMargin of it
// do not count.
func pulseFromSeries(raw []float64, fs float64, avoid float64) (bpm, quality float64) {
	// First difference removes DC and slow drift; light smoothing then
	// suppresses sample noise. The mean is removed before autocorrelation.
	lo := movingAverage(raw, max(1, int(fs/6)))
	if len(lo) < 16 {
		return 0, 0
	}
	x := make([]float64, 0, len(lo)-1)
	var mean float64
	for i := 1; i < len(lo); i++ {
		d := lo[i] - lo[i-1]
		x = append(x, d)
		mean += d
	}
	mean /= float64(len(x))
	for i := range x {
		x[i] -= mean
	}
	minLag := int(math.Floor(fs * 60 / 200))
	maxLag := int(math.Ceil(fs * 60 / 40))
	if minLag < 1 {
		minLag = 1
	}
	if maxLag >= len(x)/2 {
		maxLag = len(x)/2 - 1
	}
	if maxLag <= minLag {
		return 0, 0
	}
	acf := func(lag int) float64 {
		var sxy, sxx, syy float64
		for i := 0; i+lag < len(x); i++ {
			a, b := x[i], x[i+lag]
			sxy += a * b
			sxx += a * a
			syy += b * b
		}
		if sxx == 0 || syy == 0 {
			return 0
		}
		return sxy / math.Sqrt(sxx*syy)
	}
	r := make([]float64, maxLag+2)
	for lag := minLag - 1; lag <= maxLag+1; lag++ {
		if lag >= 1 {
			r[lag] = acf(lag)
		}
	}
	light := func(lag int) bool { return avoid > 0 && math.Abs(60*fs/float64(lag)-avoid) < ppgFlickerMargin }
	best := -1
	for lag := minLag; lag <= maxLag; lag++ {
		// Local maxima only, so a slow baseline ramp at maxLag is not a pulse.
		if !light(lag) && r[lag] >= r[lag-1] && r[lag] >= r[lag+1] && (best < 0 || r[lag] > r[best]) {
			best = lag
		}
	}
	if best < 0 || r[best] <= 0 {
		return 0, 0
	}
	// Prefer the fundamental: a strong peak near half the lag means the
	// winner was a subharmonic (two beats per lag).
	for {
		half, found := best/2, -1
		for lag := max(minLag, half-2); lag <= min(maxLag, half+2); lag++ {
			if !light(lag) && r[lag] >= r[lag-1] && r[lag] >= r[lag+1] && r[lag] >= 0.8*r[best] && (found < 0 || r[lag] > r[found]) {
				found = lag
			}
		}
		if found < 0 {
			break
		}
		best = found
	}
	// Parabolic interpolation around the peak.
	lag := float64(best)
	if den := r[best-1] - 2*r[best] + r[best+1]; den != 0 {
		lag += 0.5 * (r[best-1] - r[best+1]) / den
	}
	return 60 * fs / lag, r[best]
}

type fieldTest struct {
	mu      sync.Mutex
	started time.Time
	until   time.Time
	log     bytes.Buffer

	hrBPM      float32
	hrAt       time.Time
	hrCount    int
	hrRejected int
	hrAccuracy uint64

	steps    uint32
	hasSteps bool
	obd      float32
	hasOBD   bool
	ppg      ppgEstimator
	ppgBPMs  []float64
	ppgBPM   float64
	ppgQ     float64
	ppgCh    int
	ppgEstAt time.Time

	gnssPhase string
	posCount  int
	svCount   int
	nmeaCount int
	gnss      GNSSFixReport
	firstFix  time.Duration
	usfDone   string
	gnssDone  string
}

var activeFieldTest atomic.Pointer[fieldTest]

type fieldTestWriter struct {
	ft  *fieldTest
	tag string
}

func (w fieldTestWriter) Write(b []byte) (int, error) {
	w.ft.mu.Lock()
	defer w.ft.mu.Unlock()
	if w.ft.log.Len() < ftLogCap {
		for _, line := range strings.SplitAfter(string(b), "\n") {
			if line != "" {
				w.ft.log.WriteString(w.tag + line)
			}
		}
	}
	if w.tag == "[gnss] " {
		s := string(b)
		switch {
		case strings.Contains(s, "remoteproc ONLINE"):
			w.ft.gnssPhase = "MODEM ON"
		case strings.Contains(s, "remoteproc boot:"):
			w.ft.gnssPhase = "MODEM FAIL"
		case strings.Contains(s, "not advertised"):
			w.ft.gnssPhase = "NO LOC SVC"
		case strings.Contains(s, "Starting live QMI_LOC"):
			w.ft.gnssPhase = "SEARCHING"
		}
	}
	return len(b), nil
}

func (ft *fieldTest) onUSF(sensor usfFitnessSensor, stamp uint64, values []float32) {
	now := time.Now()
	ft.mu.Lock()
	defer ft.mu.Unlock()
	switch {
	case sensor.feature == sensorFeatureHR && len(values) == 1:
		acc := stamp >> 60
		if acc == 1 || !(values[0] > 0 && values[0] < 260) {
			ft.hrRejected++
			return
		}
		ft.hrBPM, ft.hrAt, ft.hrAccuracy = values[0], now, acc
		ft.hrCount++
	case sensor.feature == sensorFeatureSteps && len(values) == 1:
		ft.steps, ft.hasSteps = uint32(values[0]), true
	case strings.EqualFold(sensor.name, "ppg sensor"):
		ft.ppg.add(now, values)
		if now.Sub(ft.ppgEstAt) >= time.Second {
			ft.ppgEstAt = now
			if bpm, q, ch, ok := ft.ppg.estimate(); ok {
				ft.ppgBPMs = append(ft.ppgBPMs, bpm)
				if len(ft.ppgBPMs) > 5 {
					ft.ppgBPMs = ft.ppgBPMs[1:]
				}
				sorted := append([]float64(nil), ft.ppgBPMs...)
				sort.Float64s(sorted)
				ft.ppgBPM, ft.ppgQ, ft.ppgCh = sorted[len(sorted)/2], q, ch
				fmt.Fprintf(&ft.log, "[ppg] est=%.1f median=%.1f q=%.2f ch=%d fs=%.1f\n", bpm, ft.ppgBPM, q, ch, ft.ppg.rate())
			} else {
				ft.ppgQ = q
				ft.ppgBPMs = nil
			}
		}
	case strings.Contains(strings.ToLower(sensor.name), "off body") && len(values) > 0:
		ft.obd, ft.hasOBD = values[0], true
	}
}

func (ft *fieldTest) onLoc(kind string, rep GNSSFixReport) {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	switch kind {
	case "pos":
		ft.posCount++
	case "sv":
		ft.svCount++
	case "nmea":
		ft.nmeaCount++
	}
	if rep.HasFix && !ft.gnss.HasFix && ft.firstFix == 0 {
		ft.firstFix = time.Since(ft.started)
	}
	ft.gnss = rep
}

func (ft *fieldTest) render(c *Canvas, battery int) {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	now := time.Now()
	c.Clear(colorBlack)
	c.DrawTextCentered(62, fmt.Sprintf("GATE D T+%ds", int(now.Sub(ft.started).Seconds())), 2, colorOrange)

	mcu, mcuCol := "--", colorMuted
	if ft.hrCount > 0 {
		mcu = fmt.Sprintf("%.0f", ft.hrBPM)
		mcuCol = colorGreen
		if now.Sub(ft.hrAt) > 30*time.Second {
			mcuCol = colorOrange
		}
	}
	c.DrawTextCentered(98, "MCU HR "+mcu, 3, mcuCol)
	ppg, ppgCol := "--", colorMuted
	if len(ft.ppgBPMs) > 0 {
		ppg, ppgCol = fmt.Sprintf("%.0f", ft.ppgBPM), colorGreen
	}
	c.DrawTextCentered(134, "PPG HR "+ppg, 3, ppgCol)
	obd := "-"
	if ft.hasOBD {
		obd = fmt.Sprintf("%.0f", ft.obd)
	}
	c.DrawTextCentered(170, fmt.Sprintf("Q%02d CH%d N%d R%d OB%s", int(ft.ppgQ*100), ft.ppgCh, ft.ppg.samples, ft.hrRejected, obd), 2, colorMuted)
	steps := "--"
	if ft.hasSteps {
		steps = strconv.Itoa(int(ft.steps))
	}
	c.DrawTextCentered(196, "STEPS "+steps, 2, colorWhite)

	fix, fixCol := "NO", colorRed
	if ft.gnss.HasFix {
		fix, fixCol = "YES", colorGreen
	}
	c.DrawTextCentered(232, fmt.Sprintf("SAT %d FIX %s", ft.gnss.Satellites, fix), 3, fixCol)
	c.DrawTextCentered(270, fmt.Sprintf("POS %d ST %d UNC %.0fM", ft.posCount, ft.gnss.SessionStatus, ft.gnss.HorUncM), 2, colorMuted)
	phase := ft.gnssPhase
	if phase == "" {
		phase = "STARTING"
	}
	if ft.firstFix > 0 {
		phase = fmt.Sprintf("TTFF %ds", int(ft.firstFix.Seconds()))
	}
	c.DrawTextCentered(296, fmt.Sprintf("%s SV%d NM%d", phase, ft.svCount, ft.nmeaCount), 2, colorWhite)
	if ft.gnss.HasFix {
		c.DrawTextCentered(322, fmt.Sprintf("%.4f %.4f", ft.gnss.Latitude, ft.gnss.Longitude), 2, colorGreen)
	}
	tail := fmt.Sprintf("BAT %d", battery)
	if ft.usfDone != "" {
		tail += " USF " + ft.usfDone
	}
	if ft.gnssDone != "" {
		tail += " GNSS " + ft.gnssDone
	}
	c.DrawTextCentered(352, truncateASCII(strings.ToUpper(tail), 26), 2, colorMuted)
	left := int(ft.until.Sub(now).Seconds())
	c.DrawTextCentered(380, fmt.Sprintf("LEFT %ds", max(left, 0)), 2, colorOrange)
}

// renderActiveFieldTest draws the field test panel when one is running.
// The caller holds the display lock.
func renderActiveFieldTest(c *Canvas, battery int) bool {
	ft := activeFieldTest.Load()
	if ft == nil {
		return false
	}
	ft.render(c, battery)
	return true
}

func shortErr(err error) string {
	if err == nil {
		return "DONE"
	}
	return "ERR"
}

func runDiagFieldTest(out io.Writer, args []string, rt *osRuntime) error {
	const usage = "usage: diag field-test start [--seconds 60-1800] [--utc-ms <unix-ms>] [--no-gnss] [--no-usf] | status [log-lines] | stop"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "status":
		ft := activeFieldTest.Load()
		if ft == nil {
			fmt.Fprintln(out, "no field test running")
			return nil
		}
		lines := 40
		if len(args) == 2 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return errors.New(usage)
			}
			lines = n
		}
		ft.mu.Lock()
		defer ft.mu.Unlock()
		fmt.Fprintf(out, "field test t+%s: hr=%.1f (n=%d rejected=%d acc=%d) ppg=%.1f q=%.2f ch=%d samples=%d fs=%.1f steps=%d obd=%v/%.0f\n",
			time.Since(ft.started).Truncate(time.Second), ft.hrBPM, ft.hrCount, ft.hrRejected, ft.hrAccuracy,
			ft.ppgBPM, ft.ppgQ, ft.ppgCh, ft.ppg.samples, ft.ppg.rate(), ft.steps, ft.hasOBD, ft.obd)
		fmt.Fprintf(out, "gnss phase=%s pos=%d sv=%d nmea=%d fix=%v sats=%d status=%d unc=%.0fm ttff=%s usf=%s gnss=%s\n",
			ft.gnssPhase, ft.posCount, ft.svCount, ft.nmeaCount, ft.gnss.HasFix, ft.gnss.Satellites,
			ft.gnss.SessionStatus, ft.gnss.HorUncM, ft.firstFix.Truncate(time.Second), ft.usfDone, ft.gnssDone)
		all := strings.Split(strings.TrimRight(ft.log.String(), "\n"), "\n")
		if len(all) > lines {
			all = all[len(all)-lines:]
		}
		for _, l := range all {
			fmt.Fprintln(out, l)
		}
		return nil
	case "stop":
		if activeFieldTest.Swap(nil) == nil {
			fmt.Fprintln(out, "no field test running")
			return nil
		}
		usfSampleObserver.Store(nil)
		qmiLocObserver.Store(nil)
		fmt.Fprintln(out, "field test display released (background sessions end at their deadline)")
		return nil
	case "start":
	default:
		return errors.New(usage)
	}

	seconds, withGNSS, withUSF := 900, true, true
	var utcMS int64
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--no-gnss":
			withGNSS = false
		case "--no-usf":
			withUSF = false
		case "--seconds", "--utc-ms":
			if i+1 >= len(args) {
				return errors.New(usage)
			}
			v, err := strconv.ParseInt(args[i+1], 10, 64)
			if err != nil {
				return errors.New(usage)
			}
			if args[i] == "--seconds" {
				if v < 60 || v > 1800 {
					return errors.New("--seconds must be 60-1800")
				}
				seconds = int(v)
			} else {
				if time.UnixMilli(v).Year() < 2025 {
					return errors.New("--utc-ms is not a plausible time")
				}
				utcMS = v
			}
			i++
		default:
			return errors.New(usage)
		}
	}
	if activeFieldTest.Load() != nil {
		return errors.New("a field test is already running")
	}
	if utcMS != 0 {
		gnssUTCHint.Store(&struct {
			base time.Time
			at   time.Time
		}{time.UnixMilli(utcMS), time.Now()})
	}
	now := time.Now()
	ft := &fieldTest{started: now, until: now.Add(time.Duration(seconds) * time.Second), ppgCh: -1}
	activeFieldTest.Store(ft)

	if withUSF {
		onUSF := ft.onUSF
		usfSampleObserver.Store(&onUSF)
		go func() {
			err := runDiagNanohubUSF(fieldTestWriter{ft, "[usf] "}, []string{"--init-registry", "--all-ppg", strconv.Itoa(seconds - 5)}, rt)
			if err != nil {
				fmt.Fprintf(fieldTestWriter{ft, "[usf] "}, "error: %v\n", err)
			}
			ft.mu.Lock()
			ft.usfDone = shortErr(err)
			ft.mu.Unlock()
		}()
	}
	if withGNSS {
		onLoc := ft.onLoc
		qmiLocObserver.Store(&onLoc)
		go func() {
			err := runDiagH6GNSS(fieldTestWriter{ft, "[gnss] "}, []string{strconv.Itoa(seconds - 30), "--force"}, rt)
			if err != nil {
				fmt.Fprintf(fieldTestWriter{ft, "[gnss] "}, "error: %v\n", err)
			}
			ft.mu.Lock()
			ft.gnssDone = shortErr(err)
			ft.mu.Unlock()
		}()
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for t := range tick.C {
			if activeFieldTest.Load() != ft {
				return
			}
			if rt != nil && rt.power != nil {
				// Keep the panel lit while the owner is outside.
				rt.power.NotifyActivity("field-test")
			}
			if rt != nil && rt.ui != nil {
				_ = rt.ui.Render()
			}
			if t.After(ft.until.Add(2 * time.Minute)) {
				return
			}
		}
	}()
	fmt.Fprintf(out, "field test started for %ds (usf=%v gnss=%v utc_hint=%v); unplug the cradle when ready, read with: diag field-test status\n",
		seconds, withUSF, withGNSS, utcMS != 0)
	return nil
}
