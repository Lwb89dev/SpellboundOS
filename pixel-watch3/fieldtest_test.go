//go:build linux

package main

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func synthPPG(bpm, fs float64, seconds int, noise float64, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed))
	n := int(fs * float64(seconds))
	out := make([]float64, n)
	for i := range out {
		t := float64(i) / fs
		phase := 2 * math.Pi * bpm / 60 * t
		// Pulse with a harmonic, slow respiration baseline and a DC offset.
		out[i] = 1800 + 30*math.Sin(phase) + 10*math.Sin(2*phase+0.7) +
			80*math.Sin(2*math.Pi*0.25*t) + 4*t + noise*rng.NormFloat64()
	}
	return out
}

func TestPulseFromSeries(t *testing.T) {
	for _, bpm := range []float64{48, 62, 75, 98, 130, 170} {
		raw := synthPPG(bpm, 25, 10, 6, int64(bpm)+1)
		got, q := pulseFromSeries(raw[len(raw)-200:], 25, 0)
		if math.Abs(got-bpm) > 3 || q < ppgMinQuality {
			t.Errorf("bpm=%v: got %.1f q=%.2f", bpm, got, q)
		}
	}
}

// lampPPG is a 12-channel window near a lamp: the flicker folded down to
// 58.5 bpm fills the ambient channels 0 and 4 and leaks into channel 5; the
// LED channels carry a pulse of the given rate and size (0: no wrist).
func lampPPG(pulse, size float64, seed int64) [][]float64 {
	rng := rand.New(rand.NewSource(seed))
	const fs, n = 25.0, 250
	chans := make([][]float64, 12)
	for c := range chans {
		chans[c] = make([]float64, n)
		for i := range chans[c] {
			tt := float64(i) / fs
			lamp := math.Sin(2*math.Pi*58.5/60*tt + 0.4)
			beat := math.Sin(2*math.Pi*pulse/60*tt) + 0.3*math.Sin(4*math.Pi*pulse/60*tt+0.7)
			v := 1000 + 6*rng.NormFloat64()
			switch c {
			case 0, 4:
				v += 400 * lamp
			case 5:
				v += 120*lamp + 0.6*size*beat
			case 6, 7:
				v += size * beat
			}
			chans[c][i] = v
		}
	}
	return chans
}

// The room light is never taken for a pulse: on 2026-12-20 the owner's
// 75-78 bpm read as 58-59 from the ambient channel 4 and channel 5.
func TestPulseIgnoresTheRoomLight(t *testing.T) {
	bpm, q, ch, ok := estimatePulse(lampPPG(76, 40, 1), 25)
	if !ok || math.Abs(bpm-76) > 3 || ch == 0 || ch == 4 {
		t.Fatalf("pulse near a lamp: %.1f bpm q=%.2f ch=%d ok=%v", bpm, q, ch, ok)
	}
	bpm, q, ch, ok = estimatePulse(lampPPG(0, 0, 2), 25)
	if ok && math.Abs(bpm-58.5) < ppgFlickerMargin {
		t.Fatalf("the lamp alone read as %.1f bpm q=%.2f ch=%d", bpm, q, ch)
	}
}

func TestEstimatePulsePicksBestChannel(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	flat := make([]float64, 250)
	for i := range flat {
		flat[i] = 500 + 20*rng.NormFloat64()
	}
	chans := [][]float64{flat, synthPPG(72, 25, 10, 4, 3), flat}
	bpm, q, ch, ok := estimatePulse(chans, 25)
	if !ok || ch != 1 || math.Abs(bpm-72) > 3 {
		t.Fatalf("got bpm=%.1f q=%.2f ch=%d ok=%v", bpm, q, ch, ok)
	}
	if _, _, _, ok := estimatePulse([][]float64{flat}, 25); ok {
		t.Fatal("noise-only channel produced a pulse estimate")
	}
}

func TestFieldTestEstimatorRateAndRender(t *testing.T) {
	ft := &fieldTest{started: time.Now(), until: time.Now().Add(time.Minute), ppgCh: -1}
	raw := synthPPG(66, 25, 12, 3, 11)
	base := time.Now()
	for i, v := range raw {
		ft.onUSF(usfFitnessSensor{name: "PPG Sensor", kind: 37}, 0, []float32{float32(v)})
		ft.ppg.last = base.Add(time.Duration(i) * 40 * time.Millisecond)
		if i == 0 {
			ft.ppg.first = base
		}
	}
	if fs := ft.ppg.rate(); math.Abs(fs-25) > 0.5 {
		t.Fatalf("rate=%.2f", fs)
	}
	bpm, _, _, ok := ft.ppg.estimate()
	if !ok || math.Abs(bpm-66) > 3 {
		t.Fatalf("estimate=%.1f ok=%v", bpm, ok)
	}
	ft.onUSF(usfFitnessSensor{feature: sensorFeatureHR, name: "HeartRate"}, 3<<60, []float32{71})
	ft.onUSF(usfFitnessSensor{feature: sensorFeatureHR, name: "HeartRate"}, 1<<60, []float32{0})
	ft.onLoc("pos", GNSSFixReport{HasFix: true, Latitude: 45.1, Longitude: 9.2, Satellites: 8})
	if ft.hrCount != 1 || ft.hrRejected != 1 || ft.firstFix == 0 || ft.posCount != 1 {
		t.Fatalf("state hr=%d rej=%d ttff=%s pos=%d", ft.hrCount, ft.hrRejected, ft.firstFix, ft.posCount)
	}
	c := newCanvas(456, 456)
	ft.render(c, 80)
	lit := 0
	for y := 0; y < c.Height; y++ {
		for x := 0; x < c.Width; x++ {
			if c.PixelAt(x, y) != colorBlack {
				lit++
			}
		}
	}
	if lit < 1000 {
		t.Fatalf("field test panel drew only %d pixels", lit)
	}
}

func TestDiagFieldTestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"start", "--seconds", "5"}, {"start", "--utc-ms", "1000"}, {"bogus"}} {
		if err := runDiagFieldTest(new(discardWriter), args, nil); err == nil {
			t.Errorf("%v: expected error", args)
		}
	}
}

type discardWriter struct{}

func (*discardWriter) Write(b []byte) (int, error) { return len(b), nil }
