//go:build linux

package main

import "fmt"

// The exercise types the watch can record, in the order the Workouts menu
// lists them. Every entry has a stable id (stored in the session file and
// exported to RUNSTR), an English and an Italian name, and a group. The nine
// original ids keep their meaning so saved workouts still open.
type workoutKind struct {
	Profile WorkoutProfile
	Group   string // key under workout.group.*
	Icon    IconID
	EN, IT  string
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
	{WorkoutWalking, groupOutdoor, IconSteps, "Walking", "Camminata"},
	{WorkoutRunning, groupOutdoor, IconSteps, "Running", "Corsa"},
	{"trail_running", groupOutdoor, IconSteps, "Trail running", "Trail running"},
	{WorkoutHiking, groupOutdoor, IconMapPin, "Hiking", "Escursione"},
	{"nordic_walking", groupOutdoor, IconSteps, "Nordic walking", "Nordic walking"},
	{WorkoutCycling, groupOutdoor, IconNavigation, "Cycling", "Ciclismo"},
	{"mountain_biking", groupOutdoor, IconNavigation, "Mountain biking", "Mountain bike"},
	{"inline_skating", groupOutdoor, IconNavigation, "Inline skating", "Pattinaggio"},
	{"climbing", groupOutdoor, IconMapPin, "Climbing", "Arrampicata"},

	// Indoors, on a machine.
	{WorkoutIndoorRunning, groupIndoor, IconSteps, "Treadmill", "Tapis roulant"},
	{WorkoutIndoorCycling, groupIndoor, IconNavigation, "Indoor cycling", "Cyclette"},
	{"elliptical", groupIndoor, IconWorkout, "Elliptical", "Ellittica"},
	{"rowing_machine", groupIndoor, IconWorkout, "Rowing machine", "Vogatore"},
	{"stair_climbing", groupIndoor, IconWorkout, "Stair climbing", "Stepper"},
	{"jump_rope", groupIndoor, IconTimer, "Jump rope", "Corda"},

	// Gym and studio.
	{WorkoutStrength, groupStudio, IconWorkout, "Strength", "Forza"},
	{"hiit", groupStudio, IconTimer, "HIIT", "HIIT"},
	{"functional", groupStudio, IconWorkout, "Functional training", "Allenamento funzionale"},
	{"core", groupStudio, IconWorkout, "Core", "Core"},
	{"yoga", groupStudio, IconHeart, "Yoga", "Yoga"},
	{"pilates", groupStudio, IconHeart, "Pilates", "Pilates"},
	{"stretching", groupStudio, IconHeart, "Stretching", "Stretching"},
	{"dance", groupStudio, IconMusic, "Dance", "Danza"},
	{"boxing", groupStudio, IconWorkout, "Boxing", "Boxe"},
	{"martial_arts", groupStudio, IconWorkout, "Martial arts", "Arti marziali"},

	// On the water.
	{"swimming_pool", groupWater, IconWorkout, "Pool swimming", "Nuoto in piscina"},
	{"open_water", groupWater, IconWorkout, "Open-water swimming", "Nuoto in acque libere"},
	{"rowing", groupWater, IconNavigation, "Rowing", "Canottaggio"},
	{"kayaking", groupWater, IconNavigation, "Kayaking", "Kayak"},
	{"paddleboarding", groupWater, IconNavigation, "Paddleboarding", "Stand-up paddle"},
	{"surfing", groupWater, IconNavigation, "Surfing", "Surf"},

	// Snow and ice.
	{"skiing", groupSnow, IconNavigation, "Skiing", "Sci alpino"},
	{"cross_country_skiing", groupSnow, IconNavigation, "Cross-country skiing", "Sci di fondo"},
	{"snowboarding", groupSnow, IconNavigation, "Snowboarding", "Snowboard"},
	{"ice_skating", groupSnow, IconNavigation, "Ice skating", "Pattinaggio su ghiaccio"},

	// Ball and racket sports.
	{"football", groupSport, IconWorkout, "Football", "Calcio"},
	{"basketball", groupSport, IconWorkout, "Basketball", "Basket"},
	{"volleyball", groupSport, IconWorkout, "Volleyball", "Pallavolo"},
	{"tennis", groupSport, IconWorkout, "Tennis", "Tennis"},
	{"padel", groupSport, IconWorkout, "Padel", "Padel"},
	{"badminton", groupSport, IconWorkout, "Badminton", "Badminton"},
	{"table_tennis", groupSport, IconWorkout, "Table tennis", "Ping pong"},
	{"golf", groupSport, IconMapPin, "Golf", "Golf"},
	{"rugby", groupSport, IconWorkout, "Rugby", "Rugby"},
	{"baseball", groupSport, IconWorkout, "Baseball", "Baseball"},

	// Anything else.
	{WorkoutGeneral, groupOther, IconWorkout, "General", "Generico"},
	{WorkoutCustom, groupOther, IconWorkout, "Custom", "Personalizzato"},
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
	k, ok := workoutKindOf(p)
	if !ok {
		return string(p)
	}
	if lang == "it" {
		return k.IT
	}
	return k.EN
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
