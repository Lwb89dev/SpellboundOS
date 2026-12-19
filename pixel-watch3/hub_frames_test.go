//go:build linux

package main

import "testing"

func TestHubFrameKind(t *testing.T) {
	cases := []struct {
		sampling uint32
		known    bool
		name     string
		want     int
	}{
		{5, true, "step counter", hubFrameSteps},
		{6, true, "tilttowake", hubFrameTilt},
		{7, true, "gazesensor", hubFrameGaze},
		{12, true, "Gravity Sensor", hubFrameGravity},
		{8, true, "PPG Sensor", hubFrameHR},
		{9, true, "Low latency off body detect", hubFrameHR},
		{10, true, "PPG Controller", hubFrameHR},
		{11, false, "", hubFrameOther},
		{0, false, "", hubFrameOther},
	}
	for _, c := range cases {
		if got := hubFrameKind(c.sampling, 5, 6, 7, 12, c.known, c.name); got != c.want {
			t.Errorf("hubFrameKind(%d, %q) = %d, want %d", c.sampling, c.name, got, c.want)
		}
	}
	// A subscription that is not running (ID 0) never claims a frame.
	if got := hubFrameKind(0, 0, 0, 0, 0, false, ""); got != hubFrameOther {
		t.Errorf("frame with no sampling ID = %d, want other", got)
	}
}

func TestHubFrameCountsString(t *testing.T) {
	var c hubFrameCounts
	for _, k := range []int{hubFrameSteps, hubFrameSteps, hubFrameTilt, hubFrameGaze, hubFrameGaze, hubFrameGaze, hubFrameGravity, hubFrameHR, hubFrameOther} {
		c.note(k)
	}
	if got, want := c.String(), "hub=steps:2,tilt:1,gaze:3,gravity:1,hr:1,other:1"; got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
