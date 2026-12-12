//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const runstrBundleSchema = "spellbound.runstr.workout.v1"

// RunstrConsentDefaults guarantees that watch-originated workout exports NEVER
// auto-publish to Nostr, upload GPS routes, join competitions, or trigger payments.
type RunstrConsentDefaults struct {
	LocalImportOnly  bool `json:"local_import_only"`
	PublishToNostr   bool `json:"publish_to_nostr"`
	UploadGPSRoute   bool `json:"upload_gps_route"`
	JoinCompetition  bool `json:"join_competition"`
}

// RunstrExportBundle is the versioned, self-contained local-first interoperability payload
// transferred from SpellboundOS -> SpellboundFit -> user-approved local RUNSTR import.
type RunstrExportBundle struct {
	Schema           string                `json:"schema"`
	WorkoutUUID      string                `json:"workout_uuid"`
	Origin           string                `json:"origin"`
	SensorProvenance string                `json:"sensor_provenance"`
	ExerciseType     string                `json:"exercise_type"`
	Title            string                `json:"title"`
	StartedAt        time.Time             `json:"started_at"`
	FinishedAt       time.Time             `json:"finished_at"`
	TZOffsetMin      int16                 `json:"tz_offset_min"`
	ElapsedSec       int64                 `json:"elapsed_sec"`
	MovingSec        int64                 `json:"moving_sec"`
	DistanceM        float64               `json:"distance_m"`
	ElevationGainM   float64               `json:"elevation_gain_m"`
	TotalSteps       uint32                `json:"total_steps"`
	AvgHR            uint16                `json:"avg_hr,omitempty"`
	MaxHR            uint16                `json:"max_hr,omitempty"`
	AvgCadenceSPM    uint16                `json:"avg_cadence_spm,omitempty"`
	Splits           []WorkoutSplit        `json:"splits,omitempty"`
	HasGPSRoute      bool                  `json:"has_gps_route"`
	GPX              string                `json:"gpx,omitempty"`
	Consent          RunstrConsentDefaults `json:"consent"`
	ContentSHA256    string                `json:"content_sha256"`
}

func runstrExerciseType(profile WorkoutProfile) string {
	switch profile {
	case WorkoutRunning, WorkoutIndoorRunning, "trail_running":
		return "running"
	case WorkoutWalking, "nordic_walking":
		return "walking"
	case WorkoutHiking:
		return "hiking"
	case WorkoutCycling, WorkoutIndoorCycling, "mountain_biking":
		return "cycling"
	case WorkoutStrength:
		return "strength"
	default:
		return "other"
	}
}

// BuildRunstrExportBundle packages a completed offline watch workout into a checksummed
// local-first RUNSTR interoperability bundle. Zero network calls are ever made.
func BuildRunstrExportBundle(sess WorkoutSession) (RunstrExportBundle, []byte, error) {
	if strings.TrimSpace(sess.UUID) == "" {
		return RunstrExportBundle{}, nil, errors.New("workout missing stable UUID")
	}
	if sess.State != "completed" {
		return RunstrExportBundle{}, nil, errors.New("only completed workouts can be exported for RUNSTR")
	}
	hasGPS := false
	for _, p := range sess.Points {
		if p.HasGPS {
			hasGPS = true
			break
		}
	}
	var gpxStr string
	if hasGPS {
		gpxBytes, err := ExportWorkout(sess, "gpx")
		if err != nil {
			return RunstrExportBundle{}, nil, err
		}
		gpxStr = string(gpxBytes)
	}
	bundle := RunstrExportBundle{
		Schema:           runstrBundleSchema,
		WorkoutUUID:      sess.UUID,
		Origin:           nonEmpty(sess.Origin, workoutOriginTag),
		SensorProvenance: nonEmpty(sess.SensorProvenance, "watch-local"),
		ExerciseType:     runstrExerciseType(sess.Profile),
		Title:            nonEmpty(sess.Title, string(sess.Profile)),
		StartedAt:        sess.StartedAt.UTC(),
		FinishedAt:       sess.FinishedAt.UTC(),
		TZOffsetMin:      sess.TZOffsetMin,
		ElapsedSec:       sess.ElapsedSec,
		MovingSec:        sess.MovingSec,
		DistanceM:        sess.DistanceM,
		ElevationGainM:   sess.ElevationGainM,
		TotalSteps:       sess.TotalSteps,
		AvgHR:            sess.AvgHR,
		MaxHR:            sess.MaxHR,
		AvgCadenceSPM:    sess.AvgCadenceSPM,
		Splits:           append([]WorkoutSplit(nil), sess.Splits...),
		HasGPSRoute:      hasGPS,
		GPX:              gpxStr,
		Consent: RunstrConsentDefaults{
			LocalImportOnly: true,
			PublishToNostr:  false,
			UploadGPSRoute:  false,
			JoinCompetition: false,
		},
	}
	canonical := fmt.Sprintf("%s|%s|%s|%d|%d|%.2f|%d",
		bundle.Schema, bundle.WorkoutUUID, bundle.ExerciseType,
		bundle.StartedAt.Unix(), bundle.MovingSec, bundle.DistanceM, bundle.TotalSteps)
	sum := sha256.Sum256([]byte(canonical))
	bundle.ContentSHA256 = hex.EncodeToString(sum[:])

	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return RunstrExportBundle{}, nil, err
	}
	return bundle, raw, nil
}
