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

func TestBTFrameCountsLinkParameters(t *testing.T) {
	var c btFrameCounts
	legacy := make([]byte, 19)
	legacy[0], legacy[12], legacy[14] = hciLESubConnComplete, 36, 0 // 45 ms
	enhanced := make([]byte, 31)
	enhanced[0], enhanced[24], enhanced[26] = hciLESubEnhConnComp, 24, 1   // 30 ms
	update := []byte{hciLESubConnUpdate, 0, 0x40, 0, 80, 0, 2, 0, 0xF4, 1} // 100 ms
	for _, step := range []struct {
		event []byte
		want  string
	}{
		{legacy, "bt=le:0,acl:0,ciev:0,evt:0,int_us:45000,lat:0"},
		{enhanced, "bt=le:0,acl:0,ciev:0,evt:0,int_us:30000,lat:1"},
		{update, "bt=le:0,acl:0,ciev:0,evt:0,int_us:100000,lat:2"},
	} {
		if !c.noteLEParams(step.event) || c.String() != step.want {
			t.Errorf("%x: %s, want %s", step.event, c.String(), step.want)
		}
	}
	failed := append([]byte(nil), update...)
	failed[1], failed[4] = 0x3B, 6
	for _, event := range [][]byte{nil, failed, update[:6], legacy[:13], {hciLESubRemoteConnParamRq, 0, 1, 2, 3, 4, 5, 6, 7, 8}} {
		if c.noteLEParams(event) || c.interval.Load() != 80 {
			t.Errorf("%x changed the parameters", event)
		}
	}
}
