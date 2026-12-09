//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func TestWorkoutSensorSnapshotsRespectPauseAndCounterReset(t *testing.T) {
	w := newWorkoutManager(nil)
	if _, err := w.Start(WorkoutWalking, ""); err != nil {
		t.Fatal(err)
	}
	record := func(steps uint32, heart uint16) {
		t.Helper()
		if err := w.recordSensorSnapshot(SensorSnapshot{
			HasSteps: true, Steps: steps, HasHeartRate: heart != 0, HeartRateBPM: heart,
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(100, 0)
	record(105, 80)
	if err := w.Pause(); err != nil {
		t.Fatal(err)
	}
	record(130, 120)
	if err := w.Resume(); err != nil {
		t.Fatal(err)
	}
	record(132, 0)
	record(5, 0)
	record(8, 90)
	got := w.Active()
	if got.TotalSteps != 8 || got.AvgHR != 85 || len(got.Points) != 2 {
		t.Fatalf("unexpected workout samples: steps=%d average HR=%d points=%d", got.TotalSteps, got.AvgHR, len(got.Points))
	}
}

func TestWorkoutCrashRecoverySplitsAndExporters(t *testing.T) {
	storeDir := t.TempDir()
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(storeDir, "", rt.logs)
	rt.workouts = newWorkoutManager(rt)

	now := time.Date(2026, 12, 9, 7, 30, 0, 0, time.UTC)
	rt.workouts.now = func() time.Time { return now }

	sess, err := rt.workouts.Start(WorkoutRunning, "Morning 1K")
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.UUID) != 36 || sess.Origin != workoutOriginTag {
		t.Fatalf("unexpected workout metadata: %+v", sess)
	}

	// Record real GPS + HR points covering ~1.11 km northward (~0.01 deg latitude).
	for i := 0; i <= 10; i++ {
		now = now.Add(30 * time.Second)
		if err := rt.workouts.RecordSample(WorkoutPoint{
			Timestamp:    now,
			HasHR:        true,
			HeartRateBPM: uint16(145 + i),
			HRQuality:    92,
			StepsDelta:   85,
			HasGPS:       true,
			Lat:          44.4949 + float64(i)*0.001,
			Lon:          11.3426,
			AltitudeM:    50.0 + float64(i)*1.5,
			GPSAccuracyM: 4.5,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Pause for 60s, then simulate an abrupt process restart (reload WorkoutManager from disk!).
	if err := rt.workouts.Pause(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(60 * time.Second)

	reloaded := newWorkoutManager(rt)
	reloaded.now = func() time.Time { return now }
	act := reloaded.Active()
	if act == nil || act.UUID != sess.UUID || act.State != "paused" || len(act.Points) != 11 {
		t.Fatalf("active workout failed crash recovery: %+v", act)
	}
	if err := reloaded.Resume(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Second)
	done, err := reloaded.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if done.State != "completed" || done.DistanceM < 1050 || done.DistanceM > 1200 {
		t.Fatalf("unexpected finished workout: dist=%.1f state=%s", done.DistanceM, done.State)
	}
	if len(done.Splits) < 1 || done.AvgHR < 145 || done.MaxHR != 155 || done.ElevationGainM < 14 {
		t.Fatalf("unexpected workout aggregates: splits=%d avgHR=%d maxHR=%d elev=%.1f",
			len(done.Splits), done.AvgHR, done.MaxHR, done.ElevationGainM)
	}
	if done.MovingSec >= done.ElapsedSec {
		t.Fatalf("expected moving time (%ds) < elapsed time (%ds) due to pause", done.MovingSec, done.ElapsedSec)
	}

	// Verify all 4 export formats: GPX 1.1, TCX, CSV, Versioned JSON.
	for _, format := range []string{"gpx", "tcx", "csv", "json"} {
		raw, err := ExportWorkout(done, format)
		if err != nil || len(raw) < 60 {
			t.Fatalf("export %s failed: err=%v len=%d", format, err, len(raw))
		}
		switch format {
		case "gpx", "tcx":
			var doc any
			if err := xml.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("invalid XML for %s: %v\n%s", format, err, string(raw))
			}
			if !strings.Contains(string(raw), done.UUID) {
				t.Fatalf("%s export missing stable workout UUID", format)
			}
		case "json":
			var parsed WorkoutSession
			if err := json.Unmarshal(raw, &parsed); err != nil || parsed.UUID != done.UUID || parsed.SchemaVersion != workoutSchemaVersion {
				t.Fatalf("invalid JSON export: err=%v parsed=%+v", err, parsed)
			}
		case "csv":
			if !strings.Contains(string(raw), "timestamp,elapsed_sec,lat,lon") || !strings.Contains(string(raw), "44.494900") {
				t.Fatalf("unexpected CSV export:\n%s", string(raw))
			}
		}
	}

	// Verify health summary (real samples only; zero fabricated metrics) + delete-all.
	if err := reloaded.RecordHealthSample(HealthSample{Timestamp: now, HasHR: true, HeartRateBPM: 58, HRQuality: 95, Steps: 4200, DistanceM: 3150, ActiveMin: 35}); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.RecordHealthSample(HealthSample{Timestamp: now.Add(-10 * time.Minute), HasHR: true, HeartRateBPM: 158, HRQuality: 90, Steps: 1000}); err != nil {
		t.Fatal(err)
	}
	sum := reloaded.SummarizeHealth("daily")
	if sum.SampleCount != 2 || sum.WorkoutCount != 1 || sum.TotalSteps != 5200 || sum.RestingHR != 58 || sum.MaxHR != 158 {
		t.Fatalf("unexpected daily health summary: %+v", sum)
	}
	var out bytes.Buffer
	rt.workouts = reloaded
	if err := runWithRuntime(&out, []string{"health", "delete-all"}, rt); err != nil {
		t.Fatal(err)
	}
	if s2 := reloaded.SummarizeHealth("daily"); s2.SampleCount != 0 || s2.RestingHR != 0 {
		t.Fatalf("delete-all failed to purge health samples: %+v", s2)
	}
}
