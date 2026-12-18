//go:build linux

package main

import "fmt"

// The exercise types the watch can record, in the order the Workouts menu
// lists them. Every entry has a stable id (stored in the session file and
// exported to RUNSTR), a name in the text tables ("sport.<id>") and a group. The nine
// original ids keep their meaning so saved workouts still open.
type workoutKind struct {
	Profile WorkoutProfile
	Group   string // key under workout.group.*
	Icon    IconID
}

const (
	groupOutdoor = "outdoor"
	groupIndoor  = "indoor"
	groupStudio  = "studio"
	groupWater   = "water"
	groupSnow    = "snow"
	groupSport   = "sport"
	groupOther   = "other"
)

// workoutGroups is the order of the sections in the menu.
var workoutGroups = [...]string{groupOutdoor, groupIndoor, groupStudio, groupWater, groupSnow, groupSport, groupOther}

var workoutCatalog = [...]workoutKind{
	// Outdoors, on foot or on wheels.
	{WorkoutWalking, groupOutdoor, IconSteps},
	{WorkoutRunning, groupOutdoor, IconSteps},
	{"trail_running", groupOutdoor, IconSteps},
	{WorkoutHiking, groupOutdoor, IconMapPin},
	{"nordic_walking", groupOutdoor, IconSteps},
	{WorkoutCycling, groupOutdoor, IconNavigation},
	{"mountain_biking", groupOutdoor, IconNavigation},
	{"inline_skating", groupOutdoor, IconNavigation},
	{"climbing", groupOutdoor, IconMapPin},

	// Indoors, on a machine.
	{WorkoutIndoorRunning, groupIndoor, IconSteps},
	{WorkoutIndoorCycling, groupIndoor, IconNavigation},
	{"elliptical", groupIndoor, IconWorkout},
	{"rowing_machine", groupIndoor, IconWorkout},
	{"stair_climbing", groupIndoor, IconWorkout},
	{"jump_rope", groupIndoor, IconTimer},

	// Gym and studio.
	{WorkoutStrength, groupStudio, IconWorkout},
	{"hiit", groupStudio, IconTimer},
	{"functional", groupStudio, IconWorkout},
	{"core", groupStudio, IconWorkout},
	{"yoga", groupStudio, IconHeart},
	{"pilates", groupStudio, IconHeart},
	{"stretching", groupStudio, IconHeart},
	{"dance", groupStudio, IconMusic},
	{"boxing", groupStudio, IconWorkout},
	{"martial_arts", groupStudio, IconWorkout},

	// On the water.
	{"swimming_pool", groupWater, IconWorkout},
	{"open_water", groupWater, IconWorkout},
	{"rowing", groupWater, IconNavigation},
	{"kayaking", groupWater, IconNavigation},
	{"paddleboarding", groupWater, IconNavigation},
	{"surfing", groupWater, IconNavigation},

	// Snow and ice.
	{"skiing", groupSnow, IconNavigation},
	{"cross_country_skiing", groupSnow, IconNavigation},
	{"snowboarding", groupSnow, IconNavigation},
	{"ice_skating", groupSnow, IconNavigation},

	// Ball and racket sports.
	{"football", groupSport, IconWorkout},
	{"basketball", groupSport, IconWorkout},
	{"volleyball", groupSport, IconWorkout},
	{"tennis", groupSport, IconWorkout},
	{"padel", groupSport, IconWorkout},
	{"badminton", groupSport, IconWorkout},
	{"table_tennis", groupSport, IconWorkout},
	{"golf", groupSport, IconMapPin},
	{"rugby", groupSport, IconWorkout},
	{"baseball", groupSport, IconWorkout},

	// Anything else.
	{WorkoutGeneral, groupOther, IconWorkout},
	{WorkoutCustom, groupOther, IconWorkout},
}

// workoutKindOf finds a profile in the catalogue.
func workoutKindOf(p WorkoutProfile) (workoutKind, bool) {
	for _, k := range workoutCatalog {
		if k.Profile == p {
			return k, true
		}
	}
	return workoutKind{}, false
}

// workoutDisplayName is the name of a profile in the UI language; a profile
// the catalogue does not know (an old or foreign session file) is shown by id.
func workoutDisplayName(lang string, p WorkoutProfile) string {
	return trOr(lang, "sport."+string(p), string(p))
}

// workoutExerciseGroup returns the catalogue entries of one group in order.
func workoutExerciseGroup(group string) []workoutKind {
	var out []workoutKind
	for _, k := range workoutCatalog {
		if k.Group == group {
			out = append(out, k)
		}
	}
	return out
}

// workoutGroupTitle is the section header text.
func workoutGroupTitle(lang, group string) string {
	return tr(lang, fmt.Sprintf("workout.group.%s", group))
}
