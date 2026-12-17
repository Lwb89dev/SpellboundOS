//go:build linux

package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// chreKeep are the stock nanoapps left in the hub: the gaze detector behind
// the wrist raise, and BlackBox, which only listens.
var chreKeep = map[uint64]string{
	0x476f6f676c001062: "GazeApp",
	0x476f6f676c001025: "BlackBoxApp",
}

const (
	// hubCheckDelay lets the hub wind a sensor down by itself first.
	hubCheckDelay = 5 * time.Second
	// hrAlgoAccelLatency marks the accelerometer sampling of the hub's own
	// heart-rate algorithm, which nothing else in the firmware shares.
	hrAlgoAccelLatency = 400 * time.Millisecond
)

// usfOrphan tells a sampling nobody needs outside a heart-rate window: once
// its nanoapps are gone, the hub's heart-rate algorithm still keeps the
// optical and the skin sensor on, with their LEDs and current.
func usfOrphan(x usfSampling) bool {
	if x.passive {
		return false
	}
	switch strings.ToLower(x.sensor) {
	case "ppg sensor", "ppg controller", "galvanic skin response", "continuous eda", "heartrate":
		return true
	case "accelerometer":
		return x.latency == hrAlgoAccelLatency
	}
	return false
}

// unloadStockNanoapps empties CHRE of the Wear OS nanoapps. It is in the
// hub's RAM only: they are back, and unloaded again, after a hub restart.
func unloadStockNanoapps(sess *fitnessSession, logf func(string, string, ...any)) {
	c, err := newChreClient(sess.u)
	if err != nil {
		logf("warn", "nanoapps: %v", err)
		return
	}
	defer c.close()
	apps, err := c.list()
	if err != nil {
		logf("warn", "nanoapps: list: %v", err)
		return
	}
	done, failed := 0, 0
	// One id is in the firmware twice; only the first of the two can go.
	seen := map[uint64]bool{}
	for _, a := range apps {
		if chreKeep[a.id] != "" || seen[a.id] {
			continue
		}
		seen[a.id] = true
		if err := c.unload(a.id); err != nil {
			failed++
			logf("warn", "nanoapp %016x not unloaded: %v", a.id, err)
			continue
		}
		done++
	}
	if done+failed > 0 {
		logf("info", "nanoapps: %d of %d unloaded, %d refused", done, len(apps), failed)
	}
}

// stopOrphanSamplings stops what usfOrphan picks and returns what is left
// on, sorted, for the log. Call it only with no heart-rate window open.
func stopOrphanSamplings(sess *fitnessSession, logf func(string, string, ...any)) (string, error) {
	handle, err := sess.u.getServer(usfStatUUID)
	if err != nil {
		return "", err
	}
	list, err := usfStatClient{u: sess.u, handle: handle}.samplings()
	if err != nil {
		return "", err
	}
	var on []string
	for _, x := range list {
		_, ours := sess.active[x.id]
		if !ours && usfOrphan(x) {
			if err := sess.stopSampling(x); err != nil {
				logf("warn", "hub: stop of orphan %s (%d): %v", x.sensor, x.id, err)
			} else {
				logf("info", "hub: stopped orphan %s (%d)", x.sensor, x.id)
				continue
			}
		}
		if !x.passive {
			on = append(on, fmt.Sprintf("%s %s/%s", x.sensor, x.period, x.latency))
		}
	}
	sort.Strings(on)
	return strings.Join(on, ", "), nil
}
