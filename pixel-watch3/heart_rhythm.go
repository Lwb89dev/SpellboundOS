//go:build linux

package main

import (
	"fmt"
	"math"
	"sort"
)

// Beat-to-beat rhythm analysis of one heart-rate window (a "tachogram", as
// the published watch features call it). See docs/HEART_ALERTS.md for the
// sources and the reasoning behind every number here.
//
// The raw PPG comes at 25 Hz. Each beat is placed at the steepest point of
// its upstroke, refined between samples by a parabola (at 20–25 Hz this is
// what keeps the beat-to-beat error to a few milliseconds, against the
// 100 ms and more by which beats differ in atrial fibrillation). A beat
// counts only if its shape matches the window's median beat, so a knock or
// a slipping strap gives a gap, not a fake irregular beat. Isolated extra
// beats (a premature beat and the pause after it) are recognised and taken
// out before the irregularity is measured: they are harmless and frequent,
// and the most common cause of false atrial-fibrillation alarms on the
// wrist. Only what is left is called irregular, and only when three
// independent measures agree.

const (
	// rhythmMinIBIs is the least number of usable beat-to-beat intervals a
	// window needs (45 s at 60 bpm gives about 44).
	rhythmMinIBIs = 30
	// rhythmMinCoverage is the share of the analysed time that must be
	// covered by usable intervals.
	rhythmMinCoverage = 0.70
	// rhythmMinGoodBeats is the share of detected beats whose shape matches
	// the window's median beat.
	rhythmMinGoodBeats = 0.80
	// rhythmBeatMatch is the least correlation of a beat with the median beat.
	rhythmBeatMatch = 0.80
	// rhythmMaxEctopy is the share of extra beats above which a window is
	// called "frequent extra beats" and not analysed for fibrillation.
	rhythmMaxEctopy = 0.15

	// The measures and their limits, all of which must agree for a window to
	// be irregular. nRMSSD and the entropy follow Dash et al. 2009. Their
	// third measure, the turning point ratio, is too noisy over 30–60 beats
	// (its spread is ±0.065 around 2/3): here it only rules out alternating
	// patterns, and the lag-1 correlation of the intervals separates
	// fibrillation (successive intervals unrelated, about 0) from a large but
	// smooth sinus arrhythmia (strongly positive).
	rhythmNRMSSD = 0.10 // RMSSD over the mean interval
	rhythmShE    = 0.60 // Shannon entropy of the intervals, 16 bins, normalised
	rhythmLag1   = 0.35 // lag-1 correlation of the intervals, at most
	rhythmTPRLow = 0.40 // turning point ratio of a random sequence is about 2/3
	rhythmTPRHi  = 0.85
)

type rhythmClass int

const (
	rhythmUnreadable rhythmClass = iota // too little clean signal: says nothing
	rhythmRegular
	rhythmIrregular
	rhythmEctopy // regular with frequent extra beats
)

func (c rhythmClass) String() string {
	return [...]string{"unreadable", "regular", "irregular", "frequent extra beats"}[c]
}

// rhythmResult is the analysis of one window.
type rhythmResult struct {
	Class     rhythmClass
	Reason    string  // why unreadable
	Beats     int     // beats detected
	GoodBeats int     // beats whose shape matched
	IBIs      int     // usable intervals
	Ectopic   int     // extra beats taken out
	MeanBPM   float64 // from the usable intervals
	NRMSSD    float64
	ShE       float64
	TPR       float64
	Lag1      float64 // correlation of each interval with the next
	Coverage  float64
	LongGaps  int // intervals over 1.7 times the median (a missed beat or a pause)
}

func (r rhythmResult) String() string {
	if r.Class == rhythmUnreadable {
		return fmt.Sprintf("rhythm unreadable: %s (beats=%d good=%d ibis=%d)", r.Reason, r.Beats, r.GoodBeats, r.IBIs)
	}
	return fmt.Sprintf("rhythm %s: %.0f bpm ibis=%d ectopic=%d nrmssd=%.3f she=%.2f tpr=%.2f lag1=%.2f cover=%.2f gaps=%d",
		r.Class, r.MeanBPM, r.IBIs, r.Ectopic, r.NRMSSD, r.ShE, r.TPR, r.Lag1, r.Coverage, r.LongGaps)
}

// detectBeats finds the beats in one PPG channel. t holds the sample times in
// seconds, x the samples. It returns the beat times (s), and for each beat
// whether its shape matches the median beat.
func detectBeats(t, x []float64) (times []float64, good []bool) {
	n := len(x)
	if n < 50 || len(t) != n {
		return nil, nil
	}
	fs := float64(n-1) / (t[n-1] - t[0])
	if fs < 10 || fs > 500 {
		return nil, nil
	}
	// Band-limit: take off the slow baseline (1.5 s centred mean), smooth a little.
	half := int(0.75 * fs)
	base := centredMean(x, half)
	hp := make([]float64, n)
	for i := range x {
		hp[i] = x[i] - base[i]
	}
	lp := centredMean(hp, max(1, int(fs/25)))
	d := make([]float64, n)
	for i := 1; i < n-1; i++ {
		d[i] = (lp[i+1] - lp[i-1]) / 2
	}
	// The upstroke of a pulse is steeper than its fall: whichever sign has
	// the larger extremes is the upstroke (the raw counts may run either way).
	sorted := append([]float64(nil), d...)
	sort.Float64s(sorted)
	hi, lo := sorted[n*98/100], -sorted[n*2/100]
	s := d
	if lo > hi {
		s = make([]float64, n)
		for i := range d {
			s[i] = -d[i]
		}
	}
	// Candidate peaks: local maxima of the slope, above 40 % of a typical
	// strong peak, at least 0.3 s apart (200 bpm).
	var peaks []int
	var heights []float64
	for i := 1; i < n-1; i++ {
		if s[i] > 0 && s[i] >= s[i-1] && s[i] > s[i+1] {
			peaks = append(peaks, i)
			heights = append(heights, s[i])
		}
	}
	if len(peaks) < 5 {
		return nil, nil
	}
	hs := append([]float64(nil), heights...)
	sort.Float64s(hs)
	ref := hs[len(hs)*80/100]
	refractory := 0.3
	var idx []int
	for k, i := range peaks {
		if heights[k] < 0.4*ref {
			continue
		}
		if m := len(idx); m > 0 && t[i]-t[idx[m-1]] < refractory {
			if s[i] > s[idx[m-1]] {
				idx[m-1] = i
			}
			continue
		}
		idx = append(idx, i)
	}
	// Times between samples: a parabola through the slope peak and its
	// neighbours.
	times = make([]float64, len(idx))
	for k, i := range idx {
		off := 0.0
		if den := s[i-1] - 2*s[i] + s[i+1]; den != 0 {
			off = 0.5 * (s[i-1] - s[i+1]) / den
		}
		off = math.Max(-0.5, math.Min(0.5, off))
		if off >= 0 {
			times[k] = t[i] + off*(t[i+1]-t[i])
		} else {
			times[k] = t[i] + off*(t[i]-t[i-1])
		}
	}
	// Shape check against the median beat.
	// Only the upstroke and the peak: the tail of a pulse overlaps the next one
	// when beats come close together, as they do in fibrillation.
	pre, post := int(0.15*fs), int(0.25*fs)
	segs := make([][]float64, len(idx))
	amps := make([]float64, len(idx))
	for k, i := range idx {
		if i-pre < 0 || i+post >= n {
			continue
		}
		seg := append([]float64(nil), lp[i-pre:i+post+1]...)
		mean, mn, mx := 0.0, math.Inf(1), math.Inf(-1)
		for _, v := range seg {
			mean += v
			mn, mx = math.Min(mn, v), math.Max(mx, v)
		}
		mean /= float64(len(seg))
		for j := range seg {
			seg[j] -= mean
		}
		segs[k], amps[k] = seg, mx-mn
	}
	tmpl := medianTemplate(segs)
	var ampList []float64
	for k := range segs {
		if segs[k] != nil {
			ampList = append(ampList, amps[k])
		}
	}
	medAmp := median(ampList)
	good = make([]bool, len(idx))
	for k, seg := range segs {
		if seg == nil || tmpl == nil || medAmp <= 0 {
			continue
		}
		good[k] = correlation(seg, tmpl) >= rhythmBeatMatch && amps[k] >= 0.3*medAmp && amps[k] <= 3*medAmp
	}
	return times, good
}

// analyzeRhythm classifies one window from its beats.
func analyzeRhythm(times []float64, good []bool, span float64) rhythmResult {
	r := rhythmResult{Beats: len(times)}
	for _, g := range good {
		if g {
			r.GoodBeats++
		}
	}
	if len(times) < rhythmMinIBIs/2 {
		r.Reason = "too few beats"
		return r
	}
	// Usable intervals: both ends are good beats. runs[i] numbers the stretch
	// of consecutive intervals interval i belongs to, so that differences are
	// only taken between neighbours.
	var ibi []float64
	var runs []int
	run := 0
	for k := 1; k < len(times); k++ {
		v := times[k] - times[k-1]
		if !good[k] || !good[k-1] || v < 0.3 || v > 2.0 {
			run++
			continue
		}
		ibi = append(ibi, v)
		runs = append(runs, run)
	}
	if len(ibi) > 0 {
		// A gap far longer than the typical beat is a missed beat (or a
		// pause): it breaks the run and is not an interval.
		med := median(ibi)
		var keep []float64
		var keepRuns []int
		cur := 0
		for i, v := range ibi {
			if i > 0 && runs[i] != runs[i-1] {
				cur++
			}
			if v > 1.7*med {
				r.LongGaps++
				cur++
				continue
			}
			keep = append(keep, v)
			keepRuns = append(keepRuns, cur)
		}
		ibi, runs = keep, keepRuns
	}
	r.IBIs = len(ibi)
	sum := 0.0
	for _, v := range ibi {
		sum += v
	}
	if span > 0 {
		r.Coverage = sum / span
	}
	switch {
	case float64(r.GoodBeats) < rhythmMinGoodBeats*float64(r.Beats):
		r.Reason = fmt.Sprintf("beats of uneven shape (%d of %d match)", r.GoodBeats, r.Beats)
		return r
	case r.IBIs < rhythmMinIBIs:
		r.Reason = fmt.Sprintf("too few clean intervals (%d)", r.IBIs)
		return r
	case r.Coverage < rhythmMinCoverage:
		r.Reason = fmt.Sprintf("gaps (%.0f%% covered)", 100*r.Coverage)
		return r
	}
	// Extra beats: a short interval followed by a long one, against the
	// median of the intervals around them.
	drop := make([]bool, len(ibi))
	for i := 0; i+1 < len(ibi); i++ {
		if runs[i] != runs[i+1] || drop[i] {
			continue
		}
		ref := median(ibi[max(0, i-4):min(len(ibi), i+5)])
		if ibi[i] < 0.8*ref && ibi[i+1] > 1.1*ref {
			drop[i], drop[i+1] = true, true
			r.Ectopic++
		}
	}
	var clean []float64
	var cleanRuns []int
	cur := 0
	for i, v := range ibi {
		if i > 0 && runs[i] != runs[i-1] {
			cur++
		}
		if drop[i] {
			cur++ // a removed pair splits the run
			continue
		}
		clean = append(clean, v)
		cleanRuns = append(cleanRuns, cur)
	}
	if len(clean) < rhythmMinIBIs*5/6 {
		r.Reason = fmt.Sprintf("too few intervals after taking out extra beats (%d)", len(clean))
		return r
	}
	r.MeanBPM = 60 / mean(clean)
	r.NRMSSD, r.ShE, r.TPR, r.Lag1 = irregularityMeasures(clean, cleanRuns)
	switch {
	case r.MeanBPM >= 40 && r.MeanBPM <= 180 && r.NRMSSD >= rhythmNRMSSD && r.ShE >= rhythmShE &&
		r.Lag1 <= rhythmLag1 && r.TPR >= rhythmTPRLow && r.TPR <= rhythmTPRHi:
		// Irregular even with the extra beats taken out.
		r.Class = rhythmIrregular
	case float64(r.Ectopic) > rhythmMaxEctopy*float64(r.Beats):
		r.Class = rhythmEctopy
	default:
		r.Class = rhythmRegular
	}
	return r
}

// irregularityMeasures computes the normalised RMSSD, the Shannon entropy, the
// turning point ratio and the lag-1 correlation of the intervals. Differences,
// turning points and pairs are taken only between intervals of the same run;
// the two shortest and two longest intervals are left out of RMSSD, entropy
// and correlation (outliers).
func irregularityMeasures(ibi []float64, runs []int) (nrmssd, she, tpr, lag1 float64) {
	sorted := append([]float64(nil), ibi...)
	sort.Float64s(sorted)
	lo, hi := sorted[2], sorted[len(sorted)-3]
	in := func(v float64) bool { return v >= lo && v <= hi }
	trimmed := sorted[2 : len(sorted)-2]
	mu := mean(trimmed)
	var sq, sxy, sxx, syy float64
	var nd int
	for i := 1; i < len(ibi); i++ {
		if runs[i] == runs[i-1] && in(ibi[i]) && in(ibi[i-1]) {
			d := ibi[i] - ibi[i-1]
			sq += d * d
			nd++
			a, b := ibi[i-1]-mu, ibi[i]-mu
			sxy += a * b
			sxx += a * a
			syy += b * b
		}
	}
	if nd > 0 {
		nrmssd = math.Sqrt(sq/float64(nd)) / mu
	}
	if sxx > 0 && syy > 0 {
		lag1 = sxy / math.Sqrt(sxx*syy)
	}
	const bins = 16
	if span := trimmed[len(trimmed)-1] - trimmed[0]; span > 0 {
		var count [bins]int
		for _, v := range trimmed {
			b := int(float64(bins) * (v - trimmed[0]) / span)
			count[min(b, bins-1)]++
		}
		for _, c := range count {
			if c > 0 {
				p := float64(c) / float64(len(trimmed))
				she -= p * math.Log(p)
			}
		}
		she /= math.Log(bins)
	}
	var turns, trip int
	for i := 1; i+1 < len(ibi); i++ {
		if runs[i-1] != runs[i] || runs[i] != runs[i+1] {
			continue
		}
		trip++
		a, b, c := ibi[i-1], ibi[i], ibi[i+1]
		if (b > a && b > c) || (b < a && b < c) {
			turns++
		}
	}
	if trip > 0 {
		tpr = float64(turns) / float64(trip)
	}
	return nrmssd, she, tpr, lag1
}

func centredMean(x []float64, half int) []float64 {
	n := len(x)
	pre := make([]float64, n+1)
	for i, v := range x {
		pre[i+1] = pre[i] + v
	}
	out := make([]float64, n)
	for i := range x {
		a, b := max(0, i-half), min(n, i+half+1)
		out[i] = (pre[b] - pre[a]) / float64(b-a)
	}
	return out
}

func medianTemplate(segs [][]float64) []float64 {
	var ok [][]float64
	for _, s := range segs {
		if s != nil {
			ok = append(ok, s)
		}
	}
	if len(ok) < 5 {
		return nil
	}
	tmpl := make([]float64, len(ok[0]))
	col := make([]float64, len(ok))
	for j := range tmpl {
		for k, s := range ok {
			col[k] = s[j]
		}
		tmpl[j] = median(col)
	}
	return tmpl
}

func correlation(a, b []float64) float64 {
	var sab, saa, sbb float64
	for i := range a {
		sab += a[i] * b[i]
		saa += a[i] * a[i]
		sbb += b[i] * b[i]
	}
	if saa == 0 || sbb == 0 {
		return 0
	}
	return sab / math.Sqrt(saa*sbb)
}

func median(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := append([]float64(nil), x...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func mean(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}
