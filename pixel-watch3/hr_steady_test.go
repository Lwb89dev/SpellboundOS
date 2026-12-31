//go:build linux

package main

import (
	"testing"
	"time"
)

// setEstimates fills a window with estimates of one quality, a second apart.
func (w *hrWindowState) setEstimates(quality float64, estimates []float64) {
	w.estimates, w.qualities, w.estimateAt, w.channels = nil, nil, nil, nil
	w.addEstimates(quality, estimates)
}

func (w *hrWindowState) addEstimates(quality float64, estimates []float64) {
	at := time.Unix(1_800_000_000, 0)
	if n := len(w.estimateAt); n > 0 {
		at = w.estimateAt[n-1].Add(time.Second)
	}
	for i, bpm := range estimates {
		w.estimates = append(w.estimates, bpm)
		w.qualities = append(w.qualities, quality)
		w.estimateAt = append(w.estimateAt, at.Add(time.Duration(i)*time.Second))
		w.channels = append(w.channels, 2)
	}
}

// One bad second at the end used to throw a good window away.
func TestTheQualityIsThatOfTheWholeWindow(t *testing.T) {
	w := &hrWindowState{}
	w.setEstimates(0.85, steadyEstimates(28, 67))
	w.addEstimates(0.41, []float64{68})
	if bpm, q, run, ok, why := w.verdictLocked(0); !ok || bpm != 67 || q != 0.85 || run != 0 {
		t.Fatalf("bpm=%v q=%v run=%d ok=%v %q", bpm, q, run, ok, why)
	}
	w.setEstimates(0.45, steadyEstimates(28, 67))
	w.addEstimates(0.9, []float64{68})
	if _, _, _, ok, why := w.verdictLocked(0); ok || why != "low quality (0.45)" {
		t.Fatalf("one good second saved a bad window: %q", why)
	}
}

// A shaken window with a still part gives the pulse of the still part.
func TestASteadyStretchIsEnough(t *testing.T) {
	shaken := []float64{61, 104, 71, 206, 44, 150, 88, 53, 190, 47}
	w := &hrWindowState{}
	w.setEstimates(0.45, shaken)
	w.addEstimates(0.75, steadyEstimates(14, 121))
	w.addEstimates(0.45, shaken)
	if bpm, _, run, ok, why := w.verdictLocked(0); !ok || bpm != 121 || run != 14 {
		t.Fatalf("bpm=%v run=%d ok=%v %q", bpm, run, ok, why)
	}
	if !w.settled() {
		t.Fatal("the window has a value but asks for more time")
	}
	if _, _, _, ok, _ := w.verdictLocked(hrMovingSteps); ok {
		t.Fatal("a stretch counted while walking (it may be the cadence)")
	}

	// Too short, too weak, or with a pause in the middle: nothing.
	for name, fill := range map[string]func(){
		"short": func() { w.addEstimates(0.75, steadyEstimates(hrGoodEstimates-1, 121)) },
		"weak":  func() { w.addEstimates(0.5, steadyEstimates(20, 121)) },
		"broken": func() {
			w.addEstimates(0.75, steadyEstimates(8, 121))
			w.estimateAt[len(w.estimateAt)-1] = w.estimateAt[len(w.estimateAt)-1].Add(4 * time.Second)
			w.addEstimates(0.75, steadyEstimates(7, 121))
		},
	} {
		w.setEstimates(0.45, shaken)
		fill()
		w.addEstimates(0.45, shaken)
		if bpm, _, run, ok, _ := w.verdictLocked(0); ok {
			t.Errorf("%s: gave %v from %d", name, bpm, run)
		}
	}
}

func TestMeasureNowGoesOnWhileThereIsNoValue(t *testing.T) {
	resetHRNow(t)
	hrNowAsk(time.Unix(100, 0))
	hrNowBegin(time.Unix(101, 0), hrWindowNow)
	hrNowExtend(hrWindowNowMax) // still looking for the wrist: not yet
	if v := hrNowSnapshot(time.Unix(105, 0)); v.Length != hrWindowNow {
		t.Fatalf("extended before a wrist was found: %+v", v)
	}
	hrNowFound()
	hrNowExtend(hrWindowNowMax)
	if v := hrNowSnapshot(time.Unix(131, 0)); v.Length != hrWindowNowMax || v.Phase != hrNowMeasuring {
		t.Fatalf("%+v", v)
	}
}
