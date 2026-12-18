//go:build linux

package main

import "testing"

func TestWorkoutCatalogIsCompleteAndConsistent(t *testing.T) {
	seen := map[WorkoutProfile]bool{}
	groups := map[string]bool{}
	for _, g := range workoutGroups {
		groups[g] = true
	}
	for _, k := range workoutCatalog {
		if k.Profile == "" || k.Icon == IconNone {
			t.Errorf("incomplete entry %+v", k)
		}
		if seen[k.Profile] {
			t.Errorf("duplicate profile %q", k.Profile)
		}
		seen[k.Profile] = true
		if !groups[k.Group] {
			t.Errorf("%s: unknown group %q", k.Profile, k.Group)
		}
		if got, err := parseWorkoutProfile(string(k.Profile)); err != nil || got != k.Profile {
			t.Errorf("%s does not parse: %v", k.Profile, err)
		}
		for _, l := range uiLanguages {
			if name := workoutDisplayName(l.Code, k.Profile); name == string(k.Profile) || name == "" {
				t.Errorf("%s: no %s name", k.Profile, l.Code)
			}
		}
		if got := runstrExerciseType(k.Profile); got == "" {
			t.Errorf("%s: no RUNSTR type", k.Profile)
		}
	}
	// The nine original ids still mean what they did, so saved workouts open.
	for _, p := range []WorkoutProfile{WorkoutRunning, WorkoutWalking, WorkoutHiking, WorkoutCycling, WorkoutIndoorRunning,
		WorkoutIndoorCycling, WorkoutStrength, WorkoutGeneral, WorkoutCustom} {
		if !seen[p] {
			t.Errorf("original profile %q is gone", p)
		}
	}
	if len(workoutCatalog) < 35 {
		t.Errorf("only %d exercise types", len(workoutCatalog))
	}
	for _, g := range workoutGroups {
		if len(workoutExerciseGroup(g)) == 0 {
			t.Errorf("group %q is empty", g)
		}
		for _, lang := range []string{"en", "it"} {
			if title := workoutGroupTitle(lang, g); title == "" || title == "workout.group."+g {
				t.Errorf("group %q has no %s title", g, lang)
			}
		}
	}
	if _, err := parseWorkoutProfile("underwater_basket_weaving"); err == nil {
		t.Error("an unknown profile must still be refused")
	}
	if got := workoutDisplayName("en", "something_old"); got != "something_old" {
		t.Errorf("an unknown profile should show by id, got %q", got)
	}
}

// The crown opens the menu on the face; every exercise in it is reachable by
// scrolling and one tap starts exactly that exercise.
func TestWorkoutMenuStartsTheTappedExercise(t *testing.T) {
	for _, id := range []WorkoutProfile{WorkoutRunning, "yoga", "swimming_pool", "tennis", "skiing", WorkoutCustom} {
		t.Run(string(id), func(t *testing.T) {
			fx := newUIFixture(t, 456)
			fx.button("crown", true)
			if s := fx.snap(); s.Route != routeApps+"workout" || s.Screen != "workout" {
				t.Fatalf("a held crown should open the exercise menu, got %+v", s)
			}
			fx.tapItem("wk-" + string(id))
			act := fx.rt.workouts.Active()
			if act == nil || act.Profile != id {
				t.Fatalf("tapping %s started %+v", id, act)
			}
			// The same route now shows the live session, with pause and finish.
			if _, _, ok := fx.find("wk-toggle"); !ok {
				t.Fatal("no pause button on the live workout screen")
			}
			if _, _, ok := fx.find("wk-finish"); !ok {
				t.Fatal("no finish button on the live workout screen")
			}
		})
	}
}

func TestWorkoutMenuListsEveryExerciseAndTheAppsShortcut(t *testing.T) {
	fx := newUIFixture(t, 456)
	fx.open("workout")
	reached := map[string]bool{}
	for _, k := range workoutCatalog {
		id := "wk-" + string(k.Profile)
		fx.scrollToItem(id)
		if _, _, ok := fx.find(id); !ok {
			t.Errorf("%s cannot be reached in the menu", k.Profile)
			continue
		}
		reached[id] = true
	}
	if len(reached) != len(workoutCatalog) {
		t.Fatalf("reached %d of %d exercises", len(reached), len(workoutCatalog))
	}
	fx.open("workout")
	fx.tapItem("wk-apps")
	if s := fx.snap(); s.Route != routeLauncher {
		t.Fatalf("the apps row should open the launcher, got %+v", s)
	}
	for _, lang := range []string{"en", "it"} {
		for _, key := range []string{"workout.all_apps", "workout.group.outdoor", "workout.group.other"} {
			if tr(lang, key) == key {
				t.Errorf("%s is missing in %s", key, lang)
			}
		}
	}
}
