//go:build linux

package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rhythmWindow(at time.Time, class rhythmClass) heartWindow {
	r := &rhythmResult{Class: class, MeanBPM: 80}
	return heartWindow{At: at, Wrist: true, RateOK: class != rhythmIrregular, BPM: 80, Still: true, Rhythm: r}
}

func TestHeartAlertOneIrregularWindowOnlyAsksForMore(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig()
	t0 := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	alerts, next := h.observe(rhythmWindow(t0, rhythmIrregular), cfg, "it")
	if len(alerts) != 0 || next != rhythmConfirmEvery {
		t.Fatalf("one irregular window: alerts=%v next=%s", alerts, next)
	}
	// Two regular windows end the confirmation without an alert.
	h.observe(rhythmWindow(t0.Add(8*time.Minute), rhythmRegular), cfg, "it")
	alerts, next = h.observe(rhythmWindow(t0.Add(16*time.Minute), rhythmRegular), cfg, "it")
	if len(alerts) != 0 || next != 0 || !h.st.SeqStart.IsZero() {
		t.Fatalf("regular windows should end it: alerts=%v next=%s seq=%v", alerts, next, h.st.SeqStart)
	}
}

func TestHeartAlertFiveOfSixOverHalfAnHour(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig()
	t0 := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	classes := []rhythmClass{rhythmIrregular, rhythmIrregular, rhythmUnreadable, rhythmRegular, rhythmIrregular, rhythmIrregular, rhythmIrregular}
	var got []heartAlert
	for i, c := range classes {
		a, _ := h.observe(rhythmWindow(t0.Add(time.Duration(i)*rhythmConfirmEvery), c), cfg, "it")
		got = append(got, a...)
		if len(a) > 0 && i != len(classes)-1 {
			t.Fatalf("alert too early, at window %d", i)
		}
	}
	if len(got) != 1 || got[0].Kind != "rhythm" || !strings.Contains(got[0].Body, "112") || !strings.Contains(got[0].Body, "Non è una diagnosi") {
		t.Fatalf("want one rhythm alert with the safety text, got %+v", got)
	}
	// Confirmed again the same night: no second alert within 24 h.
	t1 := t0.Add(2 * time.Hour)
	for i := 0; i < 6; i++ {
		if a, _ := h.observe(rhythmWindow(t1.Add(time.Duration(i)*rhythmConfirmEvery), rhythmIrregular), cfg, "it"); len(a) > 0 {
			t.Fatal("a second rhythm alert within 24 hours")
		}
	}
}

// Five irregular windows in a quick burst (less than 30 minutes from the first
// to the last) are not enough: a burst of motion could do that.
func TestHeartAlertNeedsHalfAnHour(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig()
	t0 := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if a, _ := h.observe(rhythmWindow(t0.Add(time.Duration(i)*5*time.Minute), rhythmIrregular), cfg, "en"); len(a) > 0 {
			t.Fatalf("alert after %d irregular windows over %s", i+1, time.Duration(i)*5*time.Minute)
		}
	}
}

func TestHeartAlertRhythmOff(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig()
	cfg.HeartRhythmOff = true
	t0 := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	for i := 0; i < 8; i++ {
		if a, next := h.observe(rhythmWindow(t0.Add(time.Duration(i)*10*time.Minute), rhythmIrregular), cfg, "en"); len(a) > 0 || next > 0 {
			t.Fatal("rhythm alerts are off")
		}
	}
}

func rateWindow(at time.Time, bpm float64, still bool, steps uint32) heartWindow {
	return heartWindow{At: at, Wrist: true, RateOK: true, BPM: bpm, Still: still, Steps: steps, HaveSteps: true}
}

func TestHeartAlertHighRateAtRest(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig() // 120 bpm
	t0 := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	if a, next := h.observe(rateWindow(t0, 131, true, 1000), cfg, "it"); len(a) > 0 || next != rateConfirmEvery {
		t.Fatalf("first high window: %v %s", a, next)
	}
	// A window that says nothing does not end it.
	h.observe(heartWindow{At: t0.Add(5 * time.Minute), Wrist: true, BPM: 0}, cfg, "it")
	h.observe(rateWindow(t0.Add(6*time.Minute), 128, true, 1010), cfg, "it")
	a, _ := h.observe(rateWindow(t0.Add(11*time.Minute), 135, true, 1020), cfg, "it")
	if len(a) != 1 || a[0].Kind != "high" || !strings.Contains(a[0].Body, "120") {
		t.Fatalf("want a high heart rate alert, got %+v", a)
	}
}

func TestHeartAlertHighRateNotWhileMoving(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig()
	t0 := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	h.observe(rateWindow(t0, 131, true, 1000), cfg, "en")
	h.observe(rateWindow(t0.Add(5*time.Minute), 128, true, 1100), cfg, "en")
	// 200 steps since the first window: a walk, not rest.
	if a, _ := h.observe(rateWindow(t0.Add(11*time.Minute), 135, true, 1200), cfg, "en"); len(a) > 0 {
		t.Fatal("alert while walking")
	}
	// A moving window ends the confirmation.
	h.observe(rateWindow(t0.Add(20*time.Minute), 140, true, 2000), cfg, "en")
	h.observe(rateWindow(t0.Add(25*time.Minute), 140, false, 2050), cfg, "en")
	if h.st.High.active() {
		t.Fatal("a window while moving must end the high rate confirmation")
	}
	// During a workout nothing counts.
	w := rateWindow(t0.Add(40*time.Minute), 150, true, 3000)
	w.Workout = true
	if _, next := h.observe(w, cfg, "en"); next != 0 || h.st.High.active() {
		t.Fatal("a workout window must not start a confirmation")
	}
}

func TestHeartAlertLowRateAndOff(t *testing.T) {
	h := &heartMonitor{}
	cfg := defaultOSConfig() // 40 bpm
	t0 := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	var got []heartAlert
	for i, bpm := range []float64{38, 37, 36} {
		a, _ := h.observe(rateWindow(t0.Add(time.Duration(i)*5*time.Minute), bpm, true, 500), cfg, "en")
		got = append(got, a...)
	}
	if len(got) != 1 || got[0].Kind != "low" {
		t.Fatalf("want one low heart rate alert, got %+v", got)
	}
	cfg.HeartLowBPM = -1
	h2 := &heartMonitor{}
	for i := 0; i < 5; i++ {
		if a, next := h2.observe(rateWindow(t0.Add(time.Duration(i)*5*time.Minute), 30, true, 500), cfg, "en"); len(a) > 0 || next > 0 {
			t.Fatal("low heart rate alert is off")
		}
	}
	// A clean window back inside the limit ends a confirmation.
	h3 := &heartMonitor{}
	h3.observe(rateWindow(t0, 38, true, 0), defaultOSConfig(), "en")
	h3.observe(rateWindow(t0.Add(5*time.Minute), 55, true, 0), defaultOSConfig(), "en")
	if h3.st.Low.active() {
		t.Fatal("a normal reading must end the low rate confirmation")
	}
}

func TestHeartAlertStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fitness", heartAlertStateFile)
	h := &heartMonitor{}
	h.setPath(path)
	t0 := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	h.observe(rhythmWindow(t0, rhythmIrregular), defaultOSConfig(), "en")
	h2 := &heartMonitor{}
	h2.setPath(path)
	if h2.st.SeqStart.IsZero() || len(h2.st.Tachos) != 1 {
		t.Fatalf("state not restored: %+v", h2.st)
	}
	if !strings.Contains(formatHeartAlertStatus(), "Heart alerts") {
		t.Fatal("status text")
	}
}

func TestHeartLimitsDefaults(t *testing.T) {
	var c OSConfig
	if c.heartHighLimit() != 120 || c.heartLowLimit() != 40 {
		t.Fatal("defaults")
	}
	c.HeartHighBPM, c.HeartLowBPM = -1, 45
	if c.heartHighLimit() != 0 || c.heartLowLimit() != 45 {
		t.Fatal("off and custom")
	}
	if nextHeartStep(heartHighSteps, -1) != 100 || nextHeartStep(heartHighSteps, 150) != -1 {
		t.Fatal("cycle")
	}
}
