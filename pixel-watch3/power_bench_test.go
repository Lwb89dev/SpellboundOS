//go:build linux

package main

import (
	"strings"
	"testing"
	"time"
)

type fakeBenchSensors struct{ on map[byte]bool }

func (f *fakeBenchSensors) IsFeatureEnabled(b byte) bool { return f.on[b] }
func (f *fakeBenchSensors) SetFeature(b byte, on bool) error {
	f.on[b] = on
	return nil
}

func resetBench(t *testing.T) {
	t.Helper()
	benchStop()
	t.Cleanup(func() { benchStop() })
}

func TestBenchWalksTheVariantsAndRestoresTheSensors(t *testing.T) {
	resetBench(t)
	s := &fakeBenchSensors{on: map[byte]bool{sensorFeatureIMU: true, sensorFeatureSteps: true, sensorFeatureHR: true}}
	per := 10 * time.Minute
	if err := benchStart(s, 0, per, 1); err != nil {
		t.Fatal(err)
	}
	if err := benchStart(s, 0, per, 1); err == nil {
		t.Fatal("a second bench was accepted")
	}
	all := func(imu, steps, hr bool) bool {
		return s.on[sensorFeatureIMU] == imu && s.on[sensorFeatureSteps] == steps && s.on[sensorFeatureHR] == hr
	}
	if !all(true, true, true) {
		t.Fatal("base must leave every sensor on")
	}
	if got := benchTick(5 * time.Minute); got != "bench=base#0" {
		t.Fatalf("label = %q", got)
	}
	if got := benchTick(10 * time.Minute); got != "bench=no-gesture#1" || !all(false, true, true) {
		t.Fatalf("label = %q, sensors = %v", got, s.on)
	}
	if got := benchTick(20 * time.Minute); got != "bench=no-hub#2" || !all(false, false, false) {
		t.Fatalf("label = %q, sensors = %v", got, s.on)
	}
	if !strings.Contains(benchStatus(25*time.Minute), "no-hub (3 of 3)") {
		t.Fatal(benchStatus(25 * time.Minute))
	}
	if got := benchTick(30 * time.Minute); got != "bench=done" || !all(true, true, true) {
		t.Fatalf("label = %q, sensors = %v", got, s.on)
	}
	if got := benchTick(35 * time.Minute); got != "" {
		t.Fatalf("a finished bench still labels lines: %q", got)
	}
}

// A sensor that was off before the bench stays off after it: the bench puts
// back what it took, not more.
func TestBenchLeavesWhatWasAlreadyOff(t *testing.T) {
	resetBench(t)
	s := &fakeBenchSensors{on: map[byte]bool{sensorFeatureIMU: true, sensorFeatureSteps: true, sensorFeatureHR: false}}
	if err := benchStart(s, 0, 10*time.Minute, 1); err != nil {
		t.Fatal(err)
	}
	benchTick(10 * time.Minute)
	benchTick(20 * time.Minute)
	if !benchStop() {
		t.Fatal("stop found no bench")
	}
	if !s.on[sensorFeatureIMU] || !s.on[sensorFeatureSteps] || s.on[sensorFeatureHR] {
		t.Fatalf("sensors after stop: %v", s.on)
	}
	if benchStop() {
		t.Fatal("stop found a bench twice")
	}
}
