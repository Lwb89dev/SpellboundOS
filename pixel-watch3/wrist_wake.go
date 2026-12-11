//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"
)

// Wrist-raise wake. The sensor hub runs the stock "TiltToWake" detector on
// the accelerometer inside the Cortex-M33, at a power cost the stock stack
// already pays all day. Subscribing to it through the fitness USF session
// lets the hub wake the suspended SoC (autobahn-irq) when the wrist is
// raised, so the SoC does not have to read the accelerometer itself.
//
// The tilt detector alone fires on a small movement (v49 on the wrist). The
// hub firmware has a second stage: a model on the gyroscope behind the
// "GazeSensor" (strings "[TTW]: Gaze ON Threshold", "Ambient Gaze ON" in
// mcu_*.bin). The watch therefore keeps the SoC awake for a moment after a
// tilt and lights the screen only when the gaze sensor confirms it.
//
// The event payload is a float: 1.0 on a raise, 0.0 when the wrist goes back.
// The first events are written to the battery log as raw words.
const (
	wristSensorName = "tilttowake"
	gazeSensorName  = "gazesensor"
	// wristDebounce drops repeated reports of one gesture.
	wristDebounce = 700 * time.Millisecond
	// wristGazeWait is how long a tilt keeps the SoC awake for the gaze
	// sensor to confirm it.
	wristGazeWait = 3 * time.Second
	// A detector that reports faster than this is not a gesture detector
	// (it would keep the SoC awake): wristChattyEvents within wristChattyWindow
	// stops the subscription for wristRetry.
	wristChattyEvents = 20
	wristChattyWindow = 10 * time.Second
	wristRetry        = 10 * time.Minute
	// Raw events written to the battery log per boot, for each sensor.
	wristRawLogLimit = 100
)

// wristModes are the USF reporting modes tried in turn (2 is on-change, as
// for the step counter). Continuous mode (1) is left out on purpose.
var wristModes = []uint32{2, 3}

// wristTracker counts the hub's tilt events and decides which wake the screen.
type wristTracker struct {
	name       string // "tilt" or "gaze", for the status line
	mu         sync.Mutex
	subscribed bool
	mode       uint32
	events     int
	woke       int
	last       time.Time
	lastWake   time.Time
	lastWords  string
	lastErr    string
	recent     []time.Time
	rawLogged  int
}

// wristWatch and gazeWatch are the trackers of the fitness session.
var (
	wristWatch = &wristTracker{name: "tilt"}
	gazeWatch  = &wristTracker{name: "gaze"}
)

// wristWords renders the sample body as hex words, for the log.
func wristWords(body []byte) string {
	s := ""
	for i := 0; i+4 <= len(body); i += 4 {
		if s != "" {
			s += " "
		}
		s += fmt.Sprintf("%#x", binary.LittleEndian.Uint32(body[i:]))
	}
	return s
}

// wristEventWakes reports whether a sample is a raise: anything but a first
// word of zero.
func wristEventWakes(body []byte) bool {
	return len(body) < 4 || binary.LittleEndian.Uint32(body) != 0
}

// observe records one event and reports whether it should wake the screen.
// logRaw is true while raw events still go to the log.
func (w *wristTracker) observe(now time.Time, body []byte) (wake, logRaw bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events++
	w.last = now
	w.lastWords = wristWords(body)
	w.recent = append(w.recent, now)
	if len(w.recent) > wristChattyEvents {
		w.recent = w.recent[1:]
	}
	if w.rawLogged < wristRawLogLimit {
		w.rawLogged++
		logRaw = true
	}
	if !wristEventWakes(body) || now.Sub(w.lastWake) < wristDebounce {
		return false, logRaw
	}
	w.lastWake = now
	w.woke++
	return true, logRaw
}

// chatty reports whether the detector reports too fast to be left on.
func (w *wristTracker) chatty() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.recent) >= wristChattyEvents && w.last.Sub(w.recent[0]) < wristChattyWindow
}

func (w *wristTracker) setSubscribed(on bool, mode uint32, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.subscribed, w.mode = on, mode
	w.recent = nil
	if err != nil {
		w.lastErr = err.Error()
	} else if on {
		w.lastErr = ""
	}
}

func (w *wristTracker) status() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := fmt.Sprintf("%s sensor %s", w.name, map[bool]string{true: fmt.Sprintf("on (mode %d)", w.mode), false: "off"}[w.subscribed])
	s += fmt.Sprintf("; events=%d woke=%d", w.events, w.woke)
	if !w.last.IsZero() {
		s += fmt.Sprintf("; last %s ago, words [%s]", time.Since(w.last).Truncate(time.Second), w.lastWords)
	}
	if w.lastErr != "" {
		s += "; last error: " + w.lastErr
	}
	return s
}

// startWristSensor subscribes to one of the hub's gesture sensors.
func startWristSensor(sess *fitnessSession, name string) (id, mode uint32, err error) {
	for _, mode = range wristModes {
		if id, err = sess.start(name, mode); err == nil {
			return id, mode, nil
		}
	}
	return 0, 0, err
}

// wristPolicy says which sensor lights the screen.
type wristPolicy int32

const (
	// wristPolicyGaze lights the screen when the gaze sensor confirms; a tilt
	// alone only keeps the SoC awake for wristGazeWait. Without a gaze
	// subscription it behaves as wristPolicyTilt.
	wristPolicyGaze wristPolicy = iota
	// wristPolicyTilt lights the screen on every tilt event (v49).
	wristPolicyTilt
)

func parseWristPolicy(name string) (wristPolicy, bool) {
	switch name {
	case "gaze", "both":
		return wristPolicyGaze, true
	case "tilt":
		return wristPolicyTilt, true
	}
	return 0, false
}

func (p wristPolicy) String() string {
	if p == wristPolicyTilt {
		return "tilt"
	}
	return "gaze"
}

// wristGate combines the two sensors.
type wristGate struct {
	mu          sync.Mutex
	policy      wristPolicy
	gazeOn      bool // a gaze subscription is running
	tiltPending time.Time
}

var wristDecider = &wristGate{}

func (g *wristGate) setGaze(on bool) {
	g.mu.Lock()
	g.gazeOn = on
	g.mu.Unlock()
}

func (g *wristGate) setPolicy(p wristPolicy) {
	g.mu.Lock()
	g.policy = p
	g.mu.Unlock()
}

func (g *wristGate) current() wristPolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.policy
}

// tilt handles a raise reported by the tilt detector: wake lights the screen
// now, hold keeps the SoC awake for wristGazeWait until the gaze sensor speaks.
func (g *wristGate) tilt(now time.Time) (wake, hold bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.policy == wristPolicyTilt || !g.gazeOn {
		return true, false
	}
	g.tiltPending = now
	return false, true
}

// gaze handles a gaze-on report. It lights the screen under the gaze policy,
// whether or not a tilt came first (the gaze sensor can be the one that wakes
// the SoC).
func (g *wristGate) gaze(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tiltPending = time.Time{}
	return g.policy == wristPolicyGaze
}
