//go:build linux

package main

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// Synthetic wrist PPG: pulses at the given beat times, sampled at 25 Hz like
// the watch's raw PPG, on a drifting baseline with sensor noise. Polarity
// flips with invert (the raw counts of a channel may fall with each pulse).
func synthWristPPG(rng *rand.Rand, beats []float64, span, noise float64, invert bool) (t, x []float64) {
	const fs = 25.0
	n := int(span * fs)
	t = make([]float64, n)
	x = make([]float64, n)
	sign := 1.0
	if invert {
		sign = -1
	}
	k := 0
	for i := 0; i < n; i++ {
		ti := float64(i) / fs
		t[i] = ti
		v := 50000 + 300*math.Sin(2*math.Pi*ti/11) // breathing and drift
		for k < len(beats) && beats[k] < ti-2 {
			k++
		}
		for j := k; j < len(beats) && beats[j] <= ti; j++ {
			tau := ti - beats[j]
			amp := 100.0
			v += sign * amp * (1 - math.Exp(-tau/0.05)) * math.Exp(-tau/0.30)
			v += sign * 15 * math.Exp(-math.Pow((tau-0.42)/0.05, 2)) // dicrotic wave
		}
		x[i] = v + noise*rng.NormFloat64()
	}
	return t, x
}

// beatTimes accumulates intervals from 0.5 s on until span.
func beatTimes(span float64, next func(k int, at float64) float64) []float64 {
	var out []float64
	at := 0.5
	for k := 0; at < span; k++ {
		out = append(out, at)
		at += next(k, at)
	}
	return out
}

func classify(t, x []float64) rhythmResult {
	times, good := detectBeats(t, x)
	return analyzeRhythm(times, good, t[len(t)-1]-t[0])
}

const rhythmSpan = 45.0

func TestRhythmSinusIsRegular(t *testing.T) {
	for seed := int64(0); seed < 60; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := 60 / (55 + 30*rng.Float64())
		beats := beatTimes(rhythmSpan, func(int, float64) float64 { return base + 0.03*rng.NormFloat64() })
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, seed%2 == 1)
		r := classify(tt, xx)
		if r.Class == rhythmIrregular {
			t.Fatalf("seed %d: sinus rhythm called irregular: %s", seed, r)
		}
		if r.Class == rhythmUnreadable {
			t.Fatalf("seed %d: clean sinus rhythm unreadable: %s", seed, r)
		}
		if want := 60 / base; math.Abs(r.MeanBPM-want) > 3 {
			t.Fatalf("seed %d: mean %.1f bpm, want %.1f", seed, r.MeanBPM, want)
		}
	}
}

// Respiratory sinus arrhythmia (young, fit people at rest) swings the rate
// with each breath: about ±6 % at a normal 12–17 breaths a minute, up to ±15 %
// with slow deep breathing (5–7 a minute). Smooth, so not fibrillation.
func TestRhythmRespiratorySinusArrhythmiaIsRegular(t *testing.T) {
	for seed := int64(0); seed < 60; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := 60 / (50 + 20*rng.Float64())
		period, swing := 3.5+2*rng.Float64(), 0.06
		if seed%2 == 1 {
			period, swing = 8.5+3.5*rng.Float64(), 0.15
		}
		beats := beatTimes(rhythmSpan, func(_ int, at float64) float64 {
			return base * (1 + swing*math.Sin(2*math.Pi*at/period) + 0.01*rng.NormFloat64())
		})
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, false)
		if r := classify(tt, xx); r.Class == rhythmIrregular {
			t.Fatalf("seed %d (breath %.1f s, ±%.0f%%): sinus arrhythmia called irregular: %s", seed, period, 100*swing, r)
		}
	}
}

func TestRhythmAtrialFibrillationIsIrregular(t *testing.T) {
	irregular, n := 0, 60
	for seed := int64(0); seed < int64(n); seed++ {
		rng := rand.New(rand.NewSource(seed))
		beats := beatTimes(rhythmSpan, func(int, float64) float64 { return 0.42 + 0.7*rng.Float64() })
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, seed%2 == 0)
		r := classify(tt, xx)
		if r.Class == rhythmIrregular {
			irregular++
		} else {
			t.Logf("seed %d: %s", seed, r)
		}
	}
	if irregular < n*85/100 {
		t.Fatalf("only %d of %d fibrillation windows called irregular", irregular, n)
	}
}

// Isolated extra beats (a premature beat and its compensatory pause) are
// taken out: the rhythm under them is regular.
func TestRhythmIsolatedExtraBeatsAreNotFibrillation(t *testing.T) {
	for seed := int64(0); seed < 40; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := 60 / (60 + 20*rng.Float64())
		every := 6 + rng.Intn(5)
		beats := beatTimes(rhythmSpan, func(k int, _ float64) float64 {
			switch k % every {
			case every - 2:
				return base * 0.65
			case every - 1:
				return base * 1.35
			}
			return base + 0.02*rng.NormFloat64()
		})
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, false)
		r := classify(tt, xx)
		if r.Class == rhythmIrregular {
			t.Fatalf("seed %d: extra beats every %d called irregular: %s", seed, every, r)
		}
		if r.Class == rhythmRegular && r.Ectopic == 0 {
			t.Fatalf("seed %d: extra beats not recognised: %s", seed, r)
		}
	}
}

func TestRhythmBigeminyIsNotFibrillation(t *testing.T) {
	for seed := int64(0); seed < 30; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := 60 / (60 + 15*rng.Float64())
		beats := beatTimes(rhythmSpan, func(k int, _ float64) float64 {
			if k%2 == 0 {
				return base * 0.7
			}
			return base * 1.3
		})
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, false)
		if r := classify(tt, xx); r.Class == rhythmIrregular {
			t.Fatalf("seed %d: bigeminy called irregular: %s", seed, r)
		}
	}
}

// Knocks on a regular pulse (spikes of five times its size) must not make it
// irregular: the beats they hit fail the shape check and leave gaps.
func TestRhythmArtifactsDoNotMakeFibrillation(t *testing.T) {
	for seed := int64(0); seed < 40; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := 60 / (60 + 20*rng.Float64())
		beats := beatTimes(rhythmSpan, func(int, float64) float64 { return base + 0.02*rng.NormFloat64() })
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, false)
		for k := 0; k < 6; k++ {
			at := rng.Intn(len(xx) - 20)
			for j := 0; j < 8; j++ {
				xx[at+j] += 500 * math.Sin(float64(j)) * rng.NormFloat64()
			}
		}
		if r := classify(tt, xx); r.Class == rhythmIrregular {
			t.Fatalf("seed %d: knocks made a regular pulse irregular: %s", seed, r)
		}
	}
}

// Noise with no pulse (a watch on a desk) says nothing.
func TestRhythmNoiseIsNeverIrregular(t *testing.T) {
	for seed := int64(0); seed < 40; seed++ {
		rng := rand.New(rand.NewSource(seed))
		tt, xx := synthWristPPG(rng, nil, rhythmSpan, 40, false)
		if r := classify(tt, xx); r.Class == rhythmIrregular {
			t.Fatalf("seed %d: noise called irregular: %s", seed, r)
		}
	}
}

// A weak, noisy pulse is unreadable rather than irregular.
func TestRhythmWeakSignalIsNotIrregular(t *testing.T) {
	for seed := int64(0); seed < 40; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := 60 / (60 + 20*rng.Float64())
		beats := beatTimes(rhythmSpan, func(int, float64) float64 { return base + 0.02*rng.NormFloat64() })
		tt, xx := synthWristPPG(rng, beats, rhythmSpan, 60, false)
		if r := classify(tt, xx); r.Class == rhythmIrregular {
			t.Fatalf("seed %d: weak sinus pulse called irregular: %s", seed, r)
		}
	}
}

// The window state keeps the whole window and the analysis runs on the
// channel the estimator chose.
func TestWindowRhythmUsesChosenChannel(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	beats := beatTimes(rhythmSpan, func(int, float64) float64 { return 0.42 + 0.7*rng.Float64() })
	tt, xx := synthWristPPG(rng, beats, rhythmSpan, 6, false)
	w := &hrWindowState{}
	start := time.Unix(1000, 0)
	for i := range tt {
		vals := make([]float32, 8)
		vals[0] = float32(1000 * rng.NormFloat64()) // ambient
		vals[6] = float32(xx[i])
		w.addAt(start.Add(time.Duration(tt[i]*float64(time.Second))), vals)
	}
	r := windowRhythm(w.rhythmT, w.rhythmX, []int{6, 6, 0, 6})
	if r == nil || r.Class != rhythmIrregular {
		t.Fatalf("want irregular from channel 6, got %+v", r)
	}
	if rhythmChannel([]int{0, 4, 0}) != -1 {
		t.Fatal("ambient channels must never be analysed")
	}
}
