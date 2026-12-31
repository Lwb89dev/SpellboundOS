//go:build linux

package main

import (
	"strings"
	"testing"
	"time"
)

func resetHRNow(t *testing.T) {
	t.Helper()
	takeHRRequest()
	hrNow.Lock()
	hrNow.phase, hrNow.outcome, hrNow.bpm, hrNow.seq = hrNowIdle, hrNowNone, 0, 0
	hrNow.Unlock()
	t.Cleanup(func() {
		takeHRRequest()
		hrNow.Lock()
		hrNow.phase, hrNow.outcome, hrNow.bpm, hrNow.seq = hrNowIdle, hrNowNone, 0, 0
		hrNow.Unlock()
	})
}

func TestMeasureNowFollowsTheWindow(t *testing.T) {
	resetHRNow(t)
	boot := time.Unix(5000, 0)
	if !hrNowAsk(boot) {
		t.Fatal("first request refused")
	}
	if hrNowAsk(boot) {
		t.Fatal("a second request was accepted while the first waits")
	}
	delay, bench, ok := takeHRRequest()
	if !ok || delay != 0 || bench != hrBenchNow {
		t.Fatalf("request = %v %v %v", delay, bench, ok)
	}
	if v := hrNowSnapshot(boot.Add(time.Second)); v.Phase != hrNowWaiting {
		t.Fatalf("phase = %v", v.Phase)
	}

	hrNowBegin(boot.Add(2*time.Second), hrWindowNow)
	if v := hrNowSnapshot(boot.Add(4 * time.Second)); v.Phase != hrNowSearching || v.Elapsed != 2*time.Second || v.Length != hrWindowNow {
		t.Fatalf("searching: %+v", v)
	}
	hrNowFound()
	if v := hrNowSnapshot(boot.Add(12 * time.Second)); v.Phase != hrNowMeasuring || v.Elapsed != 10*time.Second {
		t.Fatalf("measuring: %+v", v)
	}
	if !hrNowRunning() {
		t.Fatal("not running while measuring")
	}

	hrNowFinish(hrNowOK, 71.6)
	hrNowFinish(hrNowNoWrist, 0) // the second word does not change the first
	v := hrNowSnapshot(boot.Add(40 * time.Second))
	if v.Phase != hrNowDone || v.Outcome != hrNowOK || v.BPM != 71.6 || v.Seq != 1 {
		t.Fatalf("done: %+v", v)
	}
	if hrNowRunning() {
		t.Fatal("still running after the result")
	}
	if got := hrNowText("en", v); got != "72 bpm" {
		t.Fatalf("text = %q", got)
	}
	if !hrNowAsk(boot.Add(41 * time.Second)) {
		t.Fatal("a new request after a result was refused")
	}
}

// Nobody waiting: a finishing window leaves no result behind.
func TestMeasureNowIgnoresWindowsNobodyAskedFor(t *testing.T) {
	resetHRNow(t)
	hrNowBegin(time.Unix(1, 0), hrWindow)
	hrNowFound()
	hrNowFinish(hrNowOK, 70)
	if v := hrNowSnapshot(time.Unix(2, 0)); v.Phase != hrNowIdle || v.Seq != 0 {
		t.Fatalf("%+v", v)
	}
}

// A request whose window never starts (sensor off, session busy) ends as "busy"
// instead of waiting for ever.
func TestMeasureNowGivesUpWhenTheWindowNeverStarts(t *testing.T) {
	resetHRNow(t)
	boot := time.Unix(9000, 0)
	hrNowAsk(boot)
	if v := hrNowSnapshot(boot.Add(hrNowStartWait - time.Second)); v.Phase != hrNowWaiting {
		t.Fatalf("gave up early: %+v", v)
	}
	v := hrNowSnapshot(boot.Add(hrNowStartWait + time.Second))
	if v.Phase != hrNowDone || v.Outcome != hrNowBusy || v.Seq != 1 {
		t.Fatalf("%+v", v)
	}
}

func TestMeasureNowTellsTheVerdictOfTheWindow(t *testing.T) {
	for _, c := range []struct {
		ok, measured bool
		reason       string
		want         hrNowOutcome
	}{
		{true, true, "", hrNowOK},
		{false, true, "moving (14 steps)", hrNowStill},
		{false, true, "low quality (0.43)", hrNowWeak},
		{false, true, "estimates disagree (spread 40 bpm)", hrNowWeak},
		{false, false, "", hrNowWeak},
	} {
		if got := hrNowOutcomeFor(c.ok, c.measured, c.reason); got != c.want {
			t.Errorf("%q: got %v, want %v", c.reason, got, c.want)
		}
	}
}

// A finished window answers the wearer who is waiting for it, with the value
// the sensor manager now shows.
func TestFinishedWindowAnswersTheWaitingWearer(t *testing.T) {
	resetHRNow(t)
	hrNowAsk(time.Unix(100, 0))
	hrNowBegin(time.Unix(101, 0), hrWindowNow)
	w := &hrWindowState{}
	good := make([]float64, 25)
	for i := range good {
		good[i] = 68 + float64(i%5)
	}
	w.setEstimates(0.82, good)
	finishHRWindow(nil, w)
	v := hrNowSnapshot(time.Unix(130, 0))
	if v.Phase != hrNowDone || v.Outcome != hrNowOK || v.BPM < 68 || v.BPM > 72 {
		t.Fatalf("%+v", v)
	}

	hrNowAsk(time.Unix(200, 0))
	hrNowBegin(time.Unix(201, 0), hrWindowNow)
	weak := &hrWindowState{}
	bad := make([]float64, 20)
	for i := range bad {
		bad[i] = 60 + float64(i*7%90)
	}
	weak.setEstimates(0.3, bad)
	finishHRWindow(nil, weak)
	if v := hrNowSnapshot(time.Unix(230, 0)); v.Outcome != hrNowWeak {
		t.Fatalf("weak window told %+v", v)
	}
}

func TestMeasureNowShowsInTheStatusLine(t *testing.T) {
	resetHRNow(t)
	hrNowAsk(bootTime())
	hrNowBegin(bootTime(), hrWindowNow)
	if s := formatHRStatus(); !strings.Contains(s, "measure now: looking for the wrist") {
		t.Fatal(s)
	}
	hrNowFound()
	hrNowFinish(hrNowStill, 0)
	if s := formatHRStatus(); !strings.Contains(s, "measure now: done (keep still") {
		t.Fatal(s)
	}
}

// The X takes the heart off the screen at once and leaves no result behind.
func TestMeasurementCanBeCancelled(t *testing.T) {
	resetHRNow(t)
	defer hrCancel.Store(false)
	fx := newUIFixture(t, 456)
	_ = fx.rt.sensors.SetFeature(sensorFeatureHR, true)
	hrNowAsk(bootTime())
	hrNowBegin(bootTime(), hrWindowNow)
	hrLiveBegin()
	defer hrLiveEnd()
	fx.open("tile2")
	if _, _, ok := fx.find("tile-hr-now"); ok {
		t.Fatal("Measure now is offered while a measurement runs")
	}
	fx.tapItem("tile-hr-stop")
	if heartMeasuring() || !hrCancel.Load() {
		t.Fatal("still measuring after the X")
	}
	hrNowFinish(hrNowWeak, 0) // the sensor stops a moment later
	if v := hrNowSnapshot(bootTime()); v.Phase != hrNowIdle || v.Seq != 0 {
		t.Fatalf("a cancelled measurement left %+v", v)
	}
	if _, _, ok := fx.find("tile-hr-stop"); ok {
		t.Fatal("the X stays")
	}
}
