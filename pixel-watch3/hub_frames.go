//go:build linux

package main

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// hubFrameCounts counts the sample frames the sensor hub delivered since
// boot, by sensor. Each frame that arrives while the watch sleeps is a wake
// (autobahn-irq), so the counts in the battery log say which sensor woke it.
// The 2026-12-19 wrist test could not tell the step counter from the
// wrist-raise sensors: 1,350 hub wakes in eight hours, no attribution.
type hubFrameCounts struct {
	steps, tilt, gaze, gravity, hr, other atomic.Int64
}

var hubFrames hubFrameCounts

// btFrameCounts counts what the Bluetooth controller handed over since boot,
// for the same reason: BLE data (le), data of the hands-free link (acl), the
// phone's indicator reports on it (ciev) and controller events (evt).
type btFrameCounts struct{ le, acl, ciev, evt atomic.Int64 }

var btFrames btFrameCounts

// String is the battery-log field.
func (c *btFrameCounts) String() string {
	return fmt.Sprintf("bt=le:%d,acl:%d,ciev:%d,evt:%d", c.le.Load(), c.acl.Load(), c.ciev.Load(), c.evt.Load())
}

// Kinds of hub frame, for hubFrameCounts.note.
const (
	hubFrameSteps = iota
	hubFrameTilt
	hubFrameGaze
	hubFrameGravity
	hubFrameHR
	hubFrameOther
)

// hubFrameKind sorts one frame by the subscription it belongs to; zero IDs
// are subscriptions that are not running. Frames of the heart-rate window
// (PPG, its controller, off-body) count as hr.
func hubFrameKind(sampling, stepID, tiltID, gazeID, gravityID uint32, known bool, name string) int {
	switch {
	case sampling == 0:
		return hubFrameOther
	case sampling == stepID:
		return hubFrameSteps
	case sampling == tiltID:
		return hubFrameTilt
	case sampling == gazeID:
		return hubFrameGaze
	case sampling == gravityID:
		return hubFrameGravity
	}
	if known {
		for _, s := range hrWindowSensors {
			if strings.EqualFold(s.name, name) {
				return hubFrameHR
			}
		}
	}
	return hubFrameOther
}

func (c *hubFrameCounts) note(kind int) {
	switch kind {
	case hubFrameSteps:
		c.steps.Add(1)
	case hubFrameTilt:
		c.tilt.Add(1)
	case hubFrameGaze:
		c.gaze.Add(1)
	case hubFrameGravity:
		c.gravity.Add(1)
	case hubFrameHR:
		c.hr.Add(1)
	default:
		c.other.Add(1)
	}
}

// String is the battery-log field.
func (c *hubFrameCounts) String() string {
	return fmt.Sprintf("hub=steps:%d,tilt:%d,gaze:%d,gravity:%d,hr:%d,other:%d",
		c.steps.Load(), c.tilt.Load(), c.gaze.Load(), c.gravity.Load(), c.hr.Load(), c.other.Load())
}
