//go:build linux

package main

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// A bench for the current the watch draws while it sleeps. On 2026-12-14 the
// log of a night on a desk (asleep 99.2%, 14 suspends an hour) showed 16 mA,
// three quarters of everything the watch used in a day, and nothing the
// operating system does explains it by itself. The bench walks through
// variants of what the sensor hub is asked to do, one after the other, while
// the watch lies still off the charger. Every battery log line carries the
// variant and the charge counter, so the mean current of each variant is read
// from the log afterwards (`power log all`).
//
// The variants only switch sensor features in memory, as `sensors set` does:
// a reboot ends the bench and brings the stored settings back.

type benchVariant struct {
	name string
	off  []byte // features switched off while the variant runs
}

// benchVariants is one cycle. "base" is the watch as it is worn; the next two
// take the hub's gesture sensors, then every subscription, away.
var benchVariants = []benchVariant{
	{"base", nil},
	{"no-gesture", []byte{sensorFeatureIMU}},
	{"no-hub", []byte{sensorFeatureIMU, sensorFeatureSteps, sensorFeatureHR}},
}

const (
	benchDefaultMinutes = 45
	benchDefaultCycles  = 2
)

// benchSensors is what the bench needs of the sensor manager.
type benchSensors interface {
	IsFeatureEnabled(feature byte) bool
	SetFeature(feature byte, on bool) error
}

var bench struct {
	sync.Mutex
	sensors benchSensors
	active  bool
	per     time.Duration
	total   int           // variants to run: cycles x len(benchVariants)
	step    int           // index of the running variant
	since   time.Duration // boot time at which it began
	saved   map[byte]bool // features that were on before the bench
}

var benchFeatures = []byte{sensorFeatureIMU, sensorFeatureSteps, sensorFeatureHR}

// benchStart begins a run: every variant lasts per, the whole cycle repeats
// cycles times.
func benchStart(s benchSensors, boot time.Duration, per time.Duration, cycles int) error {
	bench.Lock()
	defer bench.Unlock()
	if bench.active {
		return errors.New("a bench is already running: power bench stop")
	}
	if s == nil {
		return errors.New("no sensor manager")
	}
	bench.sensors, bench.per, bench.total = s, per, cycles*len(benchVariants)
	bench.saved = map[byte]bool{}
	for _, f := range benchFeatures {
		bench.saved[f] = s.IsFeatureEnabled(f)
	}
	bench.active, bench.step, bench.since = true, 0, boot
	benchApplyLocked()
	return nil
}

// benchRestoreLocked puts the features back as they were before the bench.
func benchRestoreLocked() {
	for f, on := range bench.saved {
		if on {
			_ = bench.sensors.SetFeature(f, true)
		}
	}
}

func benchApplyLocked() {
	benchRestoreLocked()
	for _, f := range benchVariants[bench.step%len(benchVariants)].off {
		_ = bench.sensors.SetFeature(f, false)
	}
}

// benchStop ends the run and restores the sensors.
func benchStop() bool {
	bench.Lock()
	defer bench.Unlock()
	if !bench.active {
		return false
	}
	benchRestoreLocked()
	bench.active = false
	return true
}

// benchTick is called with every battery log line: it moves on to the next
// variant when the time is up and returns the label for the line ("" when no
// bench runs).
func benchTick(boot time.Duration) string {
	bench.Lock()
	defer bench.Unlock()
	if !bench.active {
		return ""
	}
	if boot-bench.since >= bench.per {
		bench.step++
		bench.since = boot
		if bench.step >= bench.total {
			benchRestoreLocked()
			bench.active = false
			return "bench=done"
		}
		benchApplyLocked()
	}
	return fmt.Sprintf("bench=%s#%d", benchVariants[bench.step%len(benchVariants)].name, bench.step)
}

func benchStatus(boot time.Duration) string {
	bench.Lock()
	defer bench.Unlock()
	if !bench.active {
		return "bench: not running"
	}
	left := bench.per - (boot - bench.since)
	return fmt.Sprintf("bench: variant %s (%d of %d), %s left in it, %s in all",
		benchVariants[bench.step%len(benchVariants)].name, bench.step+1, bench.total,
		max(left, 0).Truncate(time.Second),
		(time.Duration(bench.total-bench.step-1)*bench.per + max(left, 0)).Truncate(time.Second))
}
