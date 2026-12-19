//go:build linux

package main

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"
	"time"
)

func gravityBody(x, y, z float32) []byte {
	b := make([]byte, 12)
	for i, v := range []float32{x, y, z} {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
	}
	return b
}

func TestGravityVector(t *testing.T) {
	if x, y, z, ok := gravityVector(gravityBody(0.5, -1, 9.6)); !ok || x != 0.5 || y != -1 || z != 9.6 {
		t.Fatalf("gravityVector = %v %v %v %v", x, y, z, ok)
	}
	for _, body := range [][]byte{nil, make([]byte, 8), gravityBody(float32(math.NaN()), 0, 9), gravityBody(0, 0, 1e6)} {
		if _, _, _, ok := gravityVector(body); ok {
			t.Errorf("gravityVector(%x) accepted", body)
		}
	}
}

func TestWristFacesUp(t *testing.T) {
	cases := []struct {
		name    string
		x, y, z float32
		want    bool
	}{
		{"flat, face up", 0, 0, 9.8, true},
		{"tilted 45° toward the face", 0, 6.9, 6.9, true},
		{"arm hanging at the side", 9.7, 0.5, 0.3, false},
		{"face down", 0, 0, -9.8, false},
		{"almost vertical", 0, 9.4, 2.5, false},
	}
	for _, c := range cases {
		if got := wristFacesUp(c.x, c.y, c.z); got != c.want {
			t.Errorf("%s: wristFacesUp = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestWristFaceGateDecides(t *testing.T) {
	g := &wristFaceGate{}
	t0 := time.Unix(1000, 0)
	if !g.begin(t0, "tilt", false) {
		t.Fatal("first begin did not start a wait")
	}
	if g.begin(t0.Add(100*time.Millisecond), "gaze", false) {
		t.Fatal("a second raise started a second wait")
	}
	if g.expired(t0.Add(wristFaceWait - time.Millisecond)) {
		t.Fatal("expired too early")
	}
	light, kind, line := g.answer(t0.Add(80*time.Millisecond), 9.7, 0, 0.2)
	if light || kind != "gaze" || !strings.Contains(line, "up=false") {
		t.Fatalf("sideways answer = %v %q %q, want dark", light, kind, line)
	}
	g.begin(t0.Add(time.Second), "tilt", false)
	if light, _, _ := g.answer(t0.Add(time.Second+50*time.Millisecond), 0, 4, 8.5); !light {
		t.Fatal("face-up answer left the screen dark")
	}
	// No answer in time: fail open.
	g.begin(t0.Add(2*time.Second), "tilt", false)
	if !g.expired(t0.Add(2*time.Second + wristFaceWait)) {
		t.Fatal("not expired after the wait")
	}
	if light, kind := g.timeout(); !light || kind != "tilt" {
		t.Fatalf("timeout = %v %q, want light by tilt", light, kind)
	}
	// A late answer after the timeout does nothing.
	if light, _, _ := g.answer(t0.Add(3*time.Second), 0, 0, 9.8); light {
		t.Fatal("late answer lit the screen")
	}
	// A probe records the vector and lights nothing, even face up.
	g.begin(t0.Add(4*time.Second), "probe", true)
	if light, _, _ := g.answer(t0.Add(4*time.Second+30*time.Millisecond), 0, 0, 9.8); light {
		t.Fatal("probe lit the screen")
	}
	// A raise during a probe turns it into a raise.
	g.begin(t0.Add(5*time.Second), "probe", true)
	g.begin(t0.Add(5*time.Second), "tilt", false)
	if light, kind, _ := g.answer(t0.Add(5*time.Second+30*time.Millisecond), 0, 0, 9.8); !light || kind != "tilt" {
		t.Fatalf("raise during probe = %v %q", light, kind)
	}
	st := g.status()
	for _, want := range []string{"lit=2", "rejected=1", "timeouts=1", "last gravity (0.0 0.0 9.8)"} {
		if !strings.Contains(st, want) {
			t.Errorf("status %q lacks %q", st, want)
		}
	}
}

func TestUSFStartSamplingPayloadPeriod(t *testing.T) {
	data := usfStartSamplingPayloadPeriod(1, 20*time.Millisecond, 0x53424653, -1, 0)
	if got := binary.LittleEndian.Uint64(data[48+8:]); got != uint64(20*time.Millisecond) {
		t.Fatalf("period = %d, want 20 ms", got)
	}
	if string(usfStartSamplingPayloadExtra(1, 7, 2, 5)) != string(usfStartSamplingPayloadPeriod(1, time.Second, 7, 2, 5)) {
		t.Fatal("the stock request changed")
	}
}
