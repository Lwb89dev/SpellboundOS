//go:build linux

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRunstrLocalFirstExportBundle(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.workouts = newWorkoutManager(rt)

	now := time.Date(2026, 12, 9, 8, 15, 0, 0, time.UTC)
	rt.workouts.now = func() time.Time { return now }

	sess, err := rt.workouts.Start(WorkoutCycling, "Hill Loop")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := BuildRunstrExportBundle(sess); err == nil {
		t.Fatal("in-progress workout must not be exported as completed RUNSTR bundle")
	}

	now = now.Add(60 * time.Second)
	_ = rt.workouts.RecordSample(WorkoutPoint{
		Timestamp: now, HasHR: true, HeartRateBPM: 142, HasGPS: true, Lat: 44.50, Lon: 11.34, AltitudeM: 60,
	})
	now = now.Add(60 * time.Second)
	_ = rt.workouts.RecordSample(WorkoutPoint{
		Timestamp: now, HasHR: true, HeartRateBPM: 150, HasGPS: true, Lat: 44.505, Lon: 11.34, AltitudeM: 72,
	})
	done, err := rt.workouts.Finish()
	if err != nil {
		t.Fatal(err)
	}

	bundle, raw, err := BuildRunstrExportBundle(done)
	if err != nil {
		t.Fatalf("BuildRunstrExportBundle failed: %v", err)
	}
	if bundle.Schema != runstrBundleSchema || bundle.WorkoutUUID != done.UUID || bundle.ExerciseType != "cycling" {
		t.Fatalf("unexpected RUNSTR bundle header: %+v", bundle)
	}
	if !bundle.HasGPSRoute || !strings.Contains(bundle.GPX, "<gpx") {
		t.Fatalf("expected embedded GPX route in RUNSTR bundle")
	}
	if !bundle.Consent.LocalImportOnly || bundle.Consent.PublishToNostr || bundle.Consent.UploadGPSRoute || bundle.Consent.JoinCompetition {
		t.Fatalf("RUNSTR bundle must default to local-import-only with all networked flags false: %+v", bundle.Consent)
	}
	var roundTrip RunstrExportBundle
	if err := json.Unmarshal(raw, &roundTrip); err != nil || roundTrip.ContentSHA256 != bundle.ContentSHA256 {
		t.Fatalf("RUNSTR bundle JSON round-trip mismatch: err=%v", err)
	}
}
