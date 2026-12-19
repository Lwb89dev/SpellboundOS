//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// Screen-facing check for the wrist raise. On the 2026-12-19 wrist test the
// tilt + gaze pair lit the screen about 27 times an hour, mostly while the
// wearer was not looking (53 of 70 went dark untouched). A raise to look at
// the watch ends with the screen facing up, toward the face; an arm swinging
// at the side or reaching for something leaves it facing sideways. So before
// lighting the screen the watch reads one vector of the hub's gravity sensor
// (Android axes: z leaves the screen, +9.8 m/s² lying face up) and lights the
// screen only when z says the screen faces up.
//
// The check fails open: no gravity sensor, a refused subscription or no
// answer within wristFaceWait light the screen as before.
const (
	gravitySensorName = "gravity sensor"
	// wristFaceMinZ is the least z (m/s²) for a screen facing up: about 70°
	// from level. Looking at a watch tilts it 20–60° toward the face
	// (z ≈ 4.9–9.2); an arm hanging at the side gives z ≈ 0.
	wristFaceMinZ = 3.0
	// wristFacePeriod is the gravity sampling period asked of the hub.
	wristFacePeriod = 20 * time.Millisecond
	// wristFaceWait is how long a raise waits for the vector.
	wristFaceWait = 600 * time.Millisecond
	// Decisions written to the battery log per boot.
	wristFaceLogLimit = 150
)

// wristFacesUp reports whether a gravity vector says the screen faces up.
func wristFacesUp(x, y, z float32) bool {
	return z >= wristFaceMinZ
}

// gravityVector reads x, y, z from one gravity sample.
func gravityVector(body []byte) (x, y, z float32, ok bool) {
	if len(body) < 12 {
		return 0, 0, 0, false
	}
	f := func(i int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(body[i*4:])) }
	x, y, z = f(0), f(1), f(2)
	for _, v := range []float32{x, y, z} {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || math.Abs(float64(v)) > 30 {
			return 0, 0, 0, false
		}
	}
	return x, y, z, true
}

// wristFaceGate holds the raise waiting for a gravity vector, and counts.
type wristFaceGate struct {
	mu      sync.Mutex
	pending bool
	kind    string // the sensor that lit it: "tilt", "gaze" or "probe"
	probe   bool   // a console probe: record the vector, light nothing
	began   time.Time
	until   time.Time // boot time

	lit, rejected, timeouts, failed int
	haveLast                        bool
	lastX, lastY, lastZ             float32
	lastTook                        time.Duration
	lastErr                         string
	logged                          int
}

var wristFace = &wristFaceGate{}

// wristFaceProbe asks the fitness session for one vector (sensors gravity).
var wristFaceProbe atomic.Bool

// begin starts waiting; a raise while one waits joins it (false).
func (g *wristFaceGate) begin(boot time.Time, kind string, probe bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending {
		if !probe {
			g.probe = false // a real raise turns a waiting probe into a raise
			g.kind = kind
		}
		return false
	}
	g.pending, g.kind, g.probe, g.began, g.until = true, kind, probe, boot, boot.Add(wristFaceWait)
	return true
}

func (g *wristFaceGate) waiting() (until time.Time, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.until, g.pending
}

func (g *wristFaceGate) expired(boot time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pending && !boot.Before(g.until)
}

// answer ends the wait with a vector and says whether to light the screen.
func (g *wristFaceGate) answer(boot time.Time, x, y, z float32) (light bool, kind string, logLine string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pending {
		return false, "", ""
	}
	g.pending = false
	g.haveLast, g.lastX, g.lastY, g.lastZ, g.lastTook = true, x, y, z, boot.Sub(g.began)
	up := wristFacesUp(x, y, z)
	switch {
	case g.probe:
	case up:
		g.lit++
		light = true
	default:
		g.rejected++
	}
	if g.logged < wristFaceLogLimit {
		g.logged++
		logLine = fmt.Sprintf("wrist face: %s gravity=(%.1f %.1f %.1f) after %s up=%v lit=%v",
			g.kind, x, y, z, g.lastTook.Truncate(time.Millisecond), up, light)
	}
	return light, g.kind, logLine
}

// timeout ends the wait without a vector: a raise lights the screen.
func (g *wristFaceGate) timeout() (light bool, kind string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pending {
		return false, ""
	}
	g.pending = false
	g.timeouts++
	return !g.probe, g.kind
}

// fail records a gravity subscription that could not start.
func (g *wristFaceGate) fail(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failed++
	g.lastErr = err.Error()
}

func (g *wristFaceGate) status() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := fmt.Sprintf("screen-facing check: lit=%d rejected=%d timeouts=%d failed=%d", g.lit, g.rejected, g.timeouts, g.failed)
	if g.haveLast {
		s += fmt.Sprintf("; last gravity (%.1f %.1f %.1f) after %s", g.lastX, g.lastY, g.lastZ, g.lastTook.Truncate(time.Millisecond))
	}
	if g.lastErr != "" {
		s += "; last error: " + g.lastErr
	}
	return s
}
