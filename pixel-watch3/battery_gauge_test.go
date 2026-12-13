//go:build linux

package main

import (
	"testing"
	"time"
)

func TestOCVPercent(t *testing.T) {
	cases := map[float64]float64{3300: 0, 3700: 10, 3885: 50, 4400: 100, 4500: 100, 3742.5: 17.5}
	for mv, want := range cases {
		if got := ocvPercent(mv); got < want-0.01 || got > want+0.01 {
			t.Errorf("ocvPercent(%v) = %v, want %v", mv, got, want)
		}
	}
}

func TestVoltageEstimateCorrectsForTheLoad(t *testing.T) {
	// 50 mA of discharge drops the terminal voltage by 10 mV.
	if got, want := voltageEstimate(3875, -50), ocvPercent(3885); got != want {
		t.Fatalf("estimate = %v, want %v", got, want)
	}
}

func TestSmoothEstimateFollowsTheCurrent(t *testing.T) {
	if got := smoothEstimate(-1, 42, false, time.Minute); got != 42 {
		t.Fatalf("first estimate = %v", got)
	}
	if got := smoothEstimate(40, 50, false, time.Minute); got != 40 {
		t.Fatalf("a discharging estimate rose to %v", got)
	}
	if got := smoothEstimate(40, 30, true, time.Minute); got != 40 {
		t.Fatalf("a charging estimate fell to %v", got)
	}
	got := smoothEstimate(40, 30, false, 5*time.Minute)
	if got >= 40 || got <= 30 {
		t.Fatalf("estimate after 5 min = %v, want between 30 and 40", got)
	}
}

func TestGaugeFallbackLeavesOtherDevicesAlone(t *testing.T) {
	if _, ok := gaugeUpdateAge(); ok {
		t.Skip("this machine has a QBG gauge")
	}
	in := BatteryInfo{Present: true, Capacity: 85, VoltageMV: 3700}
	if got := applyGaugeFallback(in); got.Capacity != 85 {
		t.Fatalf("capacity changed to %d without a gauge file", got.Capacity)
	}
}
