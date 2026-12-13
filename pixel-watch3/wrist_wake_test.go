//go:build linux

package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func wristBody(words ...uint32) []byte {
	var b []byte
	for _, w := range words {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

func TestWristEventWakes(t *testing.T) {
	for _, tc := range []struct {
		body []byte
		want bool
	}{
		{wristBody(1), true},
		{wristBody(0x3f800000), true}, // float 1.0
		{wristBody(2, 0), true},
		{wristBody(0), false}, // lowered
		{nil, true},           // an event with no value is the gesture
	} {
		if got := wristEventWakes(tc.body); got != tc.want {
			t.Errorf("wristEventWakes(%v) = %v, want %v", tc.body, got, tc.want)
		}
	}
}

func TestWristTrackerDebouncesAndCounts(t *testing.T) {
	w := &wristTracker{}
	t0 := time.Unix(1000, 0)
	if wake, raw := w.observe(t0, wristBody(1)); !wake || !raw {
		t.Fatalf("first event: wake=%v raw=%v", wake, raw)
	}
	if wake, _ := w.observe(t0.Add(200*time.Millisecond), wristBody(1)); wake {
		t.Fatal("a repeat within the debounce woke the screen")
	}
	if wake, _ := w.observe(t0.Add(time.Second), wristBody(0)); wake {
		t.Fatal("a lowered event woke the screen")
	}
	if wake, _ := w.observe(t0.Add(2*time.Second), wristBody(1)); !wake {
		t.Fatal("a later raise did not wake the screen")
	}
	w.setSubscribed(true, 2, nil)
	got := w.status()
	for _, want := range []string{"on (mode 2)", "events=4", "woke=2"} {
		if !strings.Contains(got, want) {
			t.Errorf("status %q lacks %q", got, want)
		}
	}
}

func TestWristTrackerStopsLoggingRawEvents(t *testing.T) {
	w := &wristTracker{}
	logged := 0
	now := time.Unix(1000, 0)
	for i := 0; i < wristRawLogLimit+50; i++ {
		now = now.Add(time.Second)
		if _, raw := w.observe(now, wristBody(1)); raw {
			logged++
		}
	}
	if logged != wristRawLogLimit {
		t.Fatalf("logged %d raw events, want %d", logged, wristRawLogLimit)
	}
}

func TestWristTrackerChatty(t *testing.T) {
	w := &wristTracker{}
	now := time.Unix(1000, 0)
	// One event a second is a gesture detector.
	for i := 0; i < 3*wristChattyEvents; i++ {
		now = now.Add(time.Second)
		w.observe(now, wristBody(1))
	}
	if w.chatty() {
		t.Fatal("one event a second is not chatty")
	}
	// Forty events a second are not.
	for i := 0; i < wristChattyEvents; i++ {
		now = now.Add(25 * time.Millisecond)
		w.observe(now, wristBody(1))
	}
	if !w.chatty() {
		t.Fatal("a stream of events was not seen as chatty")
	}
	w.setSubscribed(false, 0, nil)
	if w.chatty() {
		t.Fatal("chatty must reset with a new subscription")
	}
}

func TestSensorManagerWristRaisedHonoursTheIMUToggle(t *testing.T) {
	s := &SensorManager{enabled: sensorFeatureAll}
	s.WristRaised("test")
	if s.wristWakeCount != 1 {
		t.Fatalf("count = %d, want 1", s.wristWakeCount)
	}
	s.enabled &^= sensorFeatureIMU
	s.WristRaised("test")
	if s.wristWakeCount != 1 {
		t.Fatalf("count = %d with IMU off, want 1", s.wristWakeCount)
	}
}

func TestWristGateGazePolicyWaitsForTheGaze(t *testing.T) {
	g := &wristGate{}
	g.setGaze(true)
	now := time.Unix(1000, 0)
	if wake, hold := g.tilt(now); wake || !hold {
		t.Fatalf("tilt under the gaze policy: wake=%v hold=%v, want a hold only", wake, hold)
	}
	if !g.gaze(now.Add(time.Second)) {
		t.Fatal("a gaze report did not light the screen")
	}
}

func TestWristGateFallsBackToTheTilt(t *testing.T) {
	g := &wristGate{} // no gaze subscription
	if wake, hold := g.tilt(time.Unix(1000, 0)); !wake || hold {
		t.Fatalf("tilt without a gaze sensor: wake=%v hold=%v, want a wake", wake, hold)
	}
	g.setGaze(true)
	g.setPolicy(wristPolicyTilt)
	if wake, hold := g.tilt(time.Unix(1001, 0)); !wake || hold {
		t.Fatalf("tilt policy: wake=%v hold=%v, want a wake", wake, hold)
	}
	if g.gaze(time.Unix(1002, 0)) {
		t.Fatal("under the tilt policy a gaze report must not light the screen")
	}
}

func TestParseWristPolicy(t *testing.T) {
	for name, want := range map[string]wristPolicy{"gaze": wristPolicyGaze, "both": wristPolicyBoth, "tilt": wristPolicyTilt} {
		if got, ok := parseWristPolicy(name); !ok || got != want {
			t.Errorf("parseWristPolicy(%q) = %v, %v", name, got, ok)
		}
	}
	if _, ok := parseWristPolicy("always"); ok {
		t.Error("an unknown policy was accepted")
	}
	if wristPolicyTilt.String() != "tilt" || wristPolicyGaze.String() != "gaze" {
		t.Error("policy names")
	}
}

func TestWristGateBothNeedsATiltAndAGaze(t *testing.T) {
	g := &wristGate{}
	g.setGaze(true)
	now := time.Unix(1000, 0)
	if g.gaze(now) {
		t.Fatal("a gaze alone lit the screen under the both policy")
	}
	if wake, _ := g.tilt(now.Add(2 * time.Second)); !wake {
		t.Fatal("a tilt 2 s after a gaze did not light the screen")
	}
	// The pair is used up: a gaze right after needs a new tilt.
	if g.gaze(now.Add(3 * time.Second)) {
		t.Fatal("one tilt lit the screen twice")
	}
	if g.gaze(now.Add(20*time.Second)) || g.unpairedCount() != 3 {
		t.Fatalf("unpaired = %d, want 3", g.unpairedCount())
	}
	if wake, hold := g.tilt(now.Add(30 * time.Second)); wake || !hold {
		t.Fatalf("a tilt 10 s after the gaze: wake=%v hold=%v, want a hold", wake, hold)
	}
	if !g.gaze(now.Add(33 * time.Second)) {
		t.Fatal("a gaze 3 s after a tilt did not light the screen")
	}
}
