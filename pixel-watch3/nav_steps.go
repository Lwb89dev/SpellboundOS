package main

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// navStepTracker tells a new instruction from the same one with a shorter
// distance. Navigation sends an update every few seconds; only a new
// instruction wakes the screen and vibrates.
type navStepTracker struct {
	mu       sync.Mutex
	key      string
	distance uint32
}

// navNumbers are the distances and times some apps write into the instruction.
var navNumbers = regexp.MustCompile(`(?i)\d+(?:[.,]\d+)?\s*(?:km|m|mi|ft|yd|min|h)\b`)

// The same words can be two instructions in a row ("turn right" twice on
// unnamed streets): the distance then starts over.
const (
	navStepReached  = 80  // metres: the previous instruction was being carried out
	navStepStartsAt = 100 // metres more than the last update
)

// next records an update and reports whether it is a new instruction.
func (n *navStepTracker) next(maneuver string, exit uint8, street string, distance uint32) bool {
	key := fmt.Sprintf("%s|%d|%s", strings.ToLower(maneuver), exit,
		strings.Join(strings.Fields(strings.ToLower(navNumbers.ReplaceAllString(street, ""))), " "))
	n.mu.Lock()
	defer n.mu.Unlock()
	again := n.distance <= navStepReached && distance > n.distance+navStepStartsAt
	fresh := key != n.key || again
	n.key, n.distance = key, distance
	return fresh
}

// reset forgets the last instruction: navigation ended.
func (n *navStepTracker) reset() {
	n.mu.Lock()
	n.key, n.distance = "", 0
	n.mu.Unlock()
}

// navStepIsNew reads the mark from a "nav" event; an event without it counts
// as new.
func navStepIsNew(ev OSEvent) bool {
	fresh, ok := ev.Payload["new_step"].(bool)
	return fresh || !ok
}

// quietUpdate says whether a "notification" event only refreshes one the watch
// already has.
func quietUpdate(ev OSEvent) bool {
	quiet, _ := ev.Payload["quiet"].(bool)
	return quiet
}

// maneuverText says a manoeuvre for which the phone sent no text.
func maneuverText(lang, maneuver string) string {
	return trOr(lang, "nav."+strings.ToLower(maneuver), strings.Title(maneuver))
}
