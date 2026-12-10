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
		got, q := pulseFromSeries(raw[len(raw)-200:], 25)
		if math.Abs(got-bpm) > 3 || q < ppgMinQuality {
			t.Errorf("bpm=%v: got %.1f q=%.2f", bpm, got, q)
		}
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
