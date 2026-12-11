//go:build linux

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	workoutSchemaVersion = 1
	activeWorkoutFile    = "active_workout.json"
	workoutsDirName      = "workouts"
	healthMetricsFile    = "health_metrics.json"
	workoutOriginTag     = "spellboundos-pw3"
)

// WorkoutProfile enumerates supported native offline workout types (Section 24).
type WorkoutProfile string

const (
	WorkoutRunning       WorkoutProfile = "running"
	WorkoutWalking       WorkoutProfile = "walking"
	WorkoutHiking        WorkoutProfile = "hiking"
	WorkoutCycling       WorkoutProfile = "cycling"
	WorkoutIndoorRunning WorkoutProfile = "indoor_running"
	WorkoutIndoorCycling WorkoutProfile = "indoor_cycling"
	WorkoutStrength      WorkoutProfile = "strength"
	WorkoutGeneral       WorkoutProfile = "general"
	WorkoutCustom        WorkoutProfile = "custom"
)

func parseWorkoutProfile(s string) (WorkoutProfile, error) {
	switch WorkoutProfile(strings.ToLower(strings.TrimSpace(s))) {
	case WorkoutRunning, WorkoutWalking, WorkoutHiking, WorkoutCycling,
		WorkoutIndoorRunning, WorkoutIndoorCycling, WorkoutStrength,
		WorkoutGeneral, WorkoutCustom:
		return WorkoutProfile(strings.ToLower(strings.TrimSpace(s))), nil
	default:
		return "", fmt.Errorf("unknown workout profile %q", s)
	}
}

// WorkoutPoint captures one timestamped sensor/GNSS observation during a workout.
// Unmeasured sensors keep HasHR/HasGPS false — SpellboundOS never fabricates readings.
type WorkoutPoint struct {
	Timestamp    time.Time `json:"ts"`
	ElapsedSec   int64     `json:"elapsed_sec"`
	HasHR        bool      `json:"has_hr,omitempty"`
	HeartRateBPM uint16    `json:"hr_bpm,omitempty"`
	HRQuality    uint8     `json:"hr_quality,omitempty"` // 0..100 signal quality
	StepsDelta   uint32    `json:"steps_delta,omitempty"`
	HasGPS       bool      `json:"has_gps,omitempty"`
	Lat          float64   `json:"lat,omitempty"`
	Lon          float64   `json:"lon,omitempty"`
	AltitudeM    float64   `json:"alt_m,omitempty"`
	GPSAccuracyM float32   `json:"gps_acc_m,omitempty"`
	SpeedMPS     float64   `json:"speed_mps,omitempty"`
	DistanceCumM float64   `json:"distance_cum_m,omitempty"`
}

// WorkoutSplit records one distance split (e.g. every 1,000 m).
type WorkoutSplit struct {
	Index       int     `json:"index"`
	DistanceM   float64 `json:"distance_m"`
	DurationSec int64   `json:"duration_sec"`
	PaceSecKm   float64 `json:"pace_sec_km,omitempty"`
	AvgHR       uint16  `json:"avg_hr,omitempty"`
}

// WorkoutSession is a crash-safe, versioned local workout record with a stable UUID.
type WorkoutSession struct {
	SchemaVersion    int            `json:"schema_version"`
	UUID             string         `json:"uuid"`
	Origin           string         `json:"origin"`
	SensorProvenance string         `json:"sensor_provenance"`
	Profile          WorkoutProfile `json:"profile"`
	Title            string         `json:"title,omitempty"`
	State            string         `json:"state"` // active, paused, completed
	StartedAt        time.Time      `json:"started_at"`
	FinishedAt       time.Time      `json:"finished_at,omitempty"`
	TZOffsetMin      int16          `json:"tz_offset_min"`
	ElapsedSec       int64          `json:"elapsed_sec"`
	MovingSec        int64          `json:"moving_sec"`
	AutoPaused       bool           `json:"auto_paused,omitempty"`
	DistanceM        float64        `json:"distance_m"`
	ElevationGainM   float64        `json:"elevation_gain_m"`
	TotalSteps       uint32         `json:"total_steps"`
	AvgHR            uint16         `json:"avg_hr,omitempty"`
	MaxHR            uint16         `json:"max_hr,omitempty"`
	AvgCadenceSPM    uint16         `json:"avg_cadence_spm,omitempty"`
	AvgPaceSecKm     float64        `json:"avg_pace_sec_km,omitempty"`
	Splits           []WorkoutSplit `json:"splits,omitempty"`
	Points           []WorkoutPoint `json:"points,omitempty"`

	// Internal monotonic tracking (serialized for checkpoint recovery across restarts).
	LastResumeUTC time.Time `json:"last_resume_utc,omitempty"`
	BaseMovingSec int64     `json:"base_moving_sec,omitempty"`
	BaseElapsed   int64     `json:"base_elapsed_sec,omitempty"`
	startedMono   time.Time
	resumeMono    time.Time
}

// HealthSample records one locally measured health observation (never fabricated).
type HealthSample struct {
	Timestamp    time.Time `json:"ts"`
	HasHR        bool      `json:"has_hr,omitempty"`
	HeartRateBPM uint16    `json:"hr_bpm,omitempty"`
	HRQuality    uint8     `json:"hr_quality,omitempty"`
	Steps        uint32    `json:"steps,omitempty"`
	DistanceM    float64   `json:"distance_m,omitempty"`
	ActiveMin    uint32    `json:"active_min,omitempty"`
	SkinTempC    float64   `json:"skin_temp_c,omitempty"`
	HasSkinTemp  bool      `json:"has_skin_temp,omitempty"`
}

// HealthSummary aggregates local metrics across a requested time range.
type HealthSummary struct {
	Range         string    `json:"range"` // daily, weekly, monthly
	From          time.Time `json:"from"`
	To            time.Time `json:"to"`
	SampleCount   int       `json:"sample_count"`
	WorkoutCount  int       `json:"workout_count"`
	TotalSteps    uint64    `json:"total_steps"`
	TotalDistM    float64   `json:"total_distance_m"`
	ActiveMinutes uint64    `json:"active_minutes"`
	RestingHR     uint16    `json:"resting_hr,omitempty"`
	AvgHR         uint16    `json:"avg_hr,omitempty"`
	MaxHR         uint16    `json:"max_hr,omitempty"`
	HRZoneCounts  [5]int    `json:"hr_zone_counts,omitempty"`
}

// WorkoutManager handles crash-safe offline workouts and local health history.
type WorkoutManager struct {
	mu      sync.Mutex
	rt      *osRuntime
	active  *WorkoutSession
	history []WorkoutSession
	samples []HealthSample
	now     func() time.Time

	sensorSteps      uint32
	sensorStepsValid bool
}

func newWorkoutManager(rt *osRuntime) *WorkoutManager {
	w := &WorkoutManager{
		rt:  rt,
		now: time.Now,
	}
	w.loadFromDisk()
	return w
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0F) | 0x40
	b[8] = (b[8] & 0x3F) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func haversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const earthR = 6371000.0
	dLat := (lat2 - lat1) * math.Pi / 180.0
	dLon := (lon2 - lon1) * math.Pi / 180.0
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180.0)*math.Cos(lat2*math.Pi/180.0)*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	return earthR * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func (w *WorkoutManager) loadFromDisk() {
	if w.rt == nil || w.rt.store == nil {
		return
	}
	for _, dir := range w.rt.store.SearchDirs() {
		if raw, err := os.ReadFile(filepath.Join(dir, activeWorkoutFile)); err == nil {
			var sess WorkoutSession
			if json.Unmarshal(raw, &sess) == nil && sess.UUID != "" && sess.State != "completed" {
				w.active = &sess
				break
			}
		}
	}
	seen := make(map[string]bool)
	for _, dir := range w.rt.store.SearchDirs() {
		entries, err := os.ReadDir(filepath.Join(dir, workoutsDirName))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, workoutsDirName, e.Name()))
			if err != nil {
				continue
			}
			var sess WorkoutSession
			if json.Unmarshal(raw, &sess) == nil && sess.UUID != "" && !seen[sess.UUID] {
				seen[sess.UUID] = true
				w.history = append(w.history, sess)
			}
		}
	}
	slices.SortFunc(w.history, func(a, b WorkoutSession) int {
		if a.StartedAt.After(b.StartedAt) {
			return -1
		}
		if a.StartedAt.Before(b.StartedAt) {
			return 1
		}
		return strings.Compare(a.UUID, b.UUID)
	})
	for _, dir := range w.rt.store.SearchDirs() {
		if raw, err := os.ReadFile(filepath.Join(dir, healthMetricsFile)); err == nil {
			var samples []HealthSample
			if json.Unmarshal(raw, &samples) == nil {
				w.samples = samples
				break
			}
		}
	}
}

func (w *WorkoutManager) checkpointActiveLocked() error {
	if w.rt == nil || w.rt.store == nil {
		return nil
	}
	dir, err := w.rt.store.StateDir()
	if err != nil {
		return err
	}
	p := filepath.Join(dir, activeWorkoutFile)
	if w.active == nil {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.MarshalIndent(w.active, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(p, raw, 0o600)
}

func (w *WorkoutManager) saveCompletedLocked(sess WorkoutSession) error {
	if w.rt == nil || w.rt.store == nil {
		return nil
	}
	dir, err := w.rt.store.StateDir()
	if err != nil {
		return err
	}
	wDir := filepath.Join(dir, workoutsDirName)
	if err := os.MkdirAll(wDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(wDir, sess.UUID+".json"), raw, 0o600)
}

func (w *WorkoutManager) saveHealthLocked() error {
	if w.rt == nil || w.rt.store == nil {
		return nil
	}
	dir, err := w.rt.store.StateDir()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(w.samples, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, healthMetricsFile), raw, 0o600)
}

// Start begins a new crash-safe offline workout and checkpoints immediately.
func (w *WorkoutManager) Start(profile WorkoutProfile, title string) (WorkoutSession, error) {
	if _, err := parseWorkoutProfile(string(profile)); err != nil {
		return WorkoutSession{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active != nil {
		return WorkoutSession{}, errors.New("a workout is already in progress; finish it first")
	}
	now := w.now()
	nowUTC := now.UTC()
	var tzMin int16
	if w.rt != nil && w.rt.clock != nil {
		tzMin = w.rt.clock.Status().TZOffsetMin
	}
	if strings.TrimSpace(title) == "" {
		title = strings.ToUpper(string(profile))
	}
	sess := &WorkoutSession{
		SchemaVersion:    workoutSchemaVersion,
		UUID:             newUUIDv4(),
		Origin:           workoutOriginTag,
		SensorProvenance: "watch-local",
		Profile:          profile,
		Title:            strings.TrimSpace(title),
		State:            "active",
		StartedAt:        nowUTC,
		TZOffsetMin:      tzMin,
		LastResumeUTC:    nowUTC,
		startedMono:      now,
		resumeMono:       now,
	}
	w.active = sess
	w.sensorStepsValid = false
	if err := w.checkpointActiveLocked(); err != nil {
		w.active = nil
		return WorkoutSession{}, err
	}
	return *sess, nil
}

func (w *WorkoutManager) updateDurationsLocked(now time.Time) {
	if w.active == nil {
		return
	}
	startRef := w.active.StartedAt
	if !w.active.startedMono.IsZero() {
		startRef = w.active.startedMono
	}
	elapsed := int64(now.Sub(startRef).Seconds())
	if elapsed < w.active.BaseElapsed {
		elapsed = w.active.BaseElapsed
	}
	w.active.ElapsedSec = elapsed
	if w.active.State == "active" && !w.active.AutoPaused {
		resumeRef := w.active.LastResumeUTC
		if !w.active.resumeMono.IsZero() {
			resumeRef = w.active.resumeMono
		}
		delta := int64(now.Sub(resumeRef).Seconds())
		if delta < 0 {
			delta = 0
		}
		w.active.MovingSec = w.active.BaseMovingSec + delta
	} else {
		w.active.MovingSec = w.active.BaseMovingSec
	}
}

func (w *WorkoutManager) Pause() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return errors.New("no active workout")
	}
	if w.active.State == "paused" {
		return nil
	}
	now := w.now()
	w.updateDurationsLocked(now)
	w.active.BaseMovingSec = w.active.MovingSec
	w.active.BaseElapsed = w.active.ElapsedSec
	w.active.State = "paused"
	w.active.AutoPaused = false
	w.sensorStepsValid = false
	return w.checkpointActiveLocked()
}

func (w *WorkoutManager) Resume() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return errors.New("no active workout")
	}
	if w.active.State == "active" && !w.active.AutoPaused {
		return nil
	}
	now := w.now()
	w.active.State = "active"
	w.active.AutoPaused = false
	w.active.LastResumeUTC = now.UTC()
	w.active.resumeMono = now
	w.sensorStepsValid = false
	return w.checkpointActiveLocked()
}

// RecordSample appends a verified local sensor/GNSS observation and checkpoints.
func (w *WorkoutManager) RecordSample(pt WorkoutPoint) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return errors.New("no active workout")
	}
	return w.recordSampleLocked(pt)
}

func (w *WorkoutManager) recordSensorSnapshot(snapshot SensorSnapshot) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil || w.active.State != "active" {
		return nil
	}
	point := WorkoutPoint{
		HasHR: snapshot.HasHeartRate, HeartRateBPM: snapshot.HeartRateBPM,
		HasGPS: snapshot.HasGNSSFix, Lat: snapshot.GNSSLat, Lon: snapshot.GNSSLon,
	}
	if snapshot.HasSteps && w.sensorStepsValid && snapshot.Steps >= w.sensorSteps {
		point.StepsDelta = snapshot.Steps - w.sensorSteps
	}
	w.sensorSteps, w.sensorStepsValid = snapshot.Steps, snapshot.HasSteps
	if !point.HasHR && !point.HasGPS && point.StepsDelta == 0 {
		return nil
	}
	return w.recordSampleLocked(point)
}

func (w *WorkoutManager) recordSampleLocked(pt WorkoutPoint) error {
	now := pt.Timestamp
	if now.IsZero() {
		now = w.now()
		pt.Timestamp = now.UTC()
	}
	w.updateDurationsLocked(now)
	pt.ElapsedSec = w.active.ElapsedSec

	if w.active.State == "active" {
		if pt.HasGPS && len(w.active.Points) > 0 {
			for i := len(w.active.Points) - 1; i >= 0; i-- {
				prev := w.active.Points[i]
				if !prev.HasGPS {
					continue
				}
				seg := haversineMeters(prev.Lat, prev.Lon, pt.Lat, pt.Lon)
				if seg > 0 && seg < 2000 { // reject GPS glitch spikes
					w.active.DistanceM += seg
				}
				if pt.AltitudeM > prev.AltitudeM+0.5 {
					w.active.ElevationGainM += pt.AltitudeM - prev.AltitudeM
				}
				break
			}
		} else if !pt.HasGPS && pt.StepsDelta > 0 {
			// Conservative step-length estimate only when GNSS absent (0.75 m/step).
			w.active.DistanceM += float64(pt.StepsDelta) * 0.75
		}
		w.active.TotalSteps += pt.StepsDelta
		pt.DistanceCumM = w.active.DistanceM
		w.active.Points = append(w.active.Points, pt)

		// Recompute HR aggregates & 1 km splits cleanly.
		var hrSum uint64
		var hrCnt uint64
		var maxHR uint16
		for _, p := range w.active.Points {
			if p.HasHR && p.HeartRateBPM > 0 {
				hrSum += uint64(p.HeartRateBPM)
				hrCnt++
				if p.HeartRateBPM > maxHR {
					maxHR = p.HeartRateBPM
				}
			}
		}
		if hrCnt > 0 {
			w.active.AvgHR = uint16(hrSum / hrCnt)
			w.active.MaxHR = maxHR
		}
		if w.active.MovingSec > 0 && w.active.TotalSteps > 0 {
			w.active.AvgCadenceSPM = uint16(float64(w.active.TotalSteps) * 60.0 / float64(w.active.MovingSec))
		}
		if w.active.DistanceM >= 10 && w.active.MovingSec > 0 {
			w.active.AvgPaceSecKm = float64(w.active.MovingSec) / (w.active.DistanceM / 1000.0)
		}
		nextSplitKm := len(w.active.Splits) + 1
		if w.active.DistanceM >= float64(nextSplitKm)*1000.0 {
			prevDur := int64(0)
			for _, sp := range w.active.Splits {
				prevDur += sp.DurationSec
			}
			splitDur := max(int64(1), w.active.MovingSec-prevDur)
			w.active.Splits = append(w.active.Splits, WorkoutSplit{
				Index:       nextSplitKm,
				DistanceM:   1000.0,
				DurationSec: splitDur,
				PaceSecKm:   float64(splitDur),
				AvgHR:       w.active.AvgHR,
			})
		}
	}
	return w.checkpointActiveLocked()
}

// Finish completes the active workout, persists it under workouts/<uuid>.json, and clears checkpoint.
func (w *WorkoutManager) Finish() (WorkoutSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return WorkoutSession{}, errors.New("no active workout")
	}
	now := w.now()
	w.updateDurationsLocked(now)
	w.active.BaseMovingSec = w.active.MovingSec
	w.active.BaseElapsed = w.active.ElapsedSec
	w.active.State = "completed"
	w.active.FinishedAt = now.UTC()
	completed := *w.active
	if err := w.saveCompletedLocked(completed); err != nil {
		return WorkoutSession{}, err
	}
	w.history = append([]WorkoutSession{completed}, w.history...)
	w.active = nil
	if err := w.checkpointActiveLocked(); err != nil {
		return WorkoutSession{}, err
	}
	return completed, nil
}

func (w *WorkoutManager) Active() *WorkoutSession {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return nil
	}
	w.updateDurationsLocked(w.now())
	cp := *w.active
	cp.Points = append([]WorkoutPoint(nil), w.active.Points...)
	cp.Splits = append([]WorkoutSplit(nil), w.active.Splits...)
	return &cp
}

func (w *WorkoutManager) activeSummary() *WorkoutSession {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return nil
	}
	w.updateDurationsLocked(w.now())
	a := w.active
	return &WorkoutSession{
		UUID: a.UUID, Profile: a.Profile, State: a.State, StartedAt: a.StartedAt,
		ElapsedSec: a.ElapsedSec, MovingSec: a.MovingSec, AutoPaused: a.AutoPaused,
		DistanceM: a.DistanceM, ElevationGainM: a.ElevationGainM, TotalSteps: a.TotalSteps,
		AvgHR: a.AvgHR, MaxHR: a.MaxHR,
	}
}

func (w *WorkoutManager) List() []WorkoutSession {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]WorkoutSession, len(w.history))
	copy(out, w.history)
	return out
}

func (w *WorkoutManager) Find(uuid string) (*WorkoutSession, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.history {
		if w.history[i].UUID == uuid {
			cp := w.history[i]
			return &cp, true
		}
	}
	return nil, false
}

func (w *WorkoutManager) DeleteWorkout(uuid string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if uuid == "all" {
		w.history = nil
		if w.rt != nil && w.rt.store != nil {
			for _, dir := range w.rt.store.SearchDirs() {
				_ = os.RemoveAll(filepath.Join(dir, workoutsDirName))
			}
		}
		return nil
	}
	idx := -1
	for i, s := range w.history {
		if s.UUID == uuid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("workout %q not found", uuid)
	}
	w.history = append(w.history[:idx], w.history[idx+1:]...)
	if w.rt != nil && w.rt.store != nil {
		for _, dir := range w.rt.store.SearchDirs() {
			_ = os.Remove(filepath.Join(dir, workoutsDirName, uuid+".json"))
		}
	}
	return nil
}

// RecordHealthSample persists one genuine local health observation.
func (w *WorkoutManager) RecordHealthSample(s HealthSample) error {
	if s.Timestamp.IsZero() {
		s.Timestamp = w.now().UTC()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.samples = append(w.samples, s)
	if len(w.samples) > 4096 {
		w.samples = w.samples[len(w.samples)-4096:]
	}
	return w.saveHealthLocked()
}

// DeleteAllHealth removes all stored local health samples.
func (w *WorkoutManager) DeleteAllHealth() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.samples = nil
	if w.rt != nil && w.rt.store != nil {
		for _, dir := range w.rt.store.SearchDirs() {
			_ = os.Remove(filepath.Join(dir, healthMetricsFile))
		}
	}
	return nil
}

// SummarizeHealth aggregates real stored samples and workouts for daily/weekly/monthly views.
func (w *WorkoutManager) SummarizeHealth(rangeName string) HealthSummary {
	w.mu.Lock()
	defer w.mu.Unlock()
	to := w.now().UTC()
	var from time.Time
	switch strings.ToLower(rangeName) {
	case "weekly":
		rangeName = "weekly"
		from = to.Add(-7 * 24 * time.Hour)
	case "monthly":
		rangeName = "monthly"
		from = to.Add(-30 * 24 * time.Hour)
	default:
		rangeName = "daily"
		from = to.Add(-24 * time.Hour)
	}
	sum := HealthSummary{Range: rangeName, From: from, To: to}
	var hrSum uint64
	var hrCnt uint64
	var minHR uint16 = math.MaxUint16
	for _, s := range w.samples {
		if s.Timestamp.Before(from) || s.Timestamp.After(to) {
			continue
		}
		sum.SampleCount++
		sum.TotalSteps += uint64(s.Steps)
		sum.TotalDistM += s.DistanceM
		sum.ActiveMinutes += uint64(s.ActiveMin)
		if s.HasHR && s.HeartRateBPM > 0 {
			hrSum += uint64(s.HeartRateBPM)
			hrCnt++
			if s.HeartRateBPM < minHR {
				minHR = s.HeartRateBPM
			}
			if s.HeartRateBPM > sum.MaxHR {
				sum.MaxHR = s.HeartRateBPM
			}
			// 5 HR zones relative to standard 190 bpm reference.
			switch {
			case s.HeartRateBPM < 114:
				sum.HRZoneCounts[0]++
			case s.HeartRateBPM < 133:
				sum.HRZoneCounts[1]++
			case s.HeartRateBPM < 152:
				sum.HRZoneCounts[2]++
			case s.HeartRateBPM < 171:
				sum.HRZoneCounts[3]++
			default:
				sum.HRZoneCounts[4]++
			}
		}
	}
	if hrCnt > 0 {
		sum.AvgHR = uint16(hrSum / hrCnt)
		sum.RestingHR = minHR
	}
	for _, wk := range w.history {
		if !wk.StartedAt.Before(from) && !wk.StartedAt.After(to) {
			sum.WorkoutCount++
		}
	}
	return sum
}

// ExportWorkout serializes a workout into GPX 1.1, TCX, CSV, or versioned JSON.
func ExportWorkout(s WorkoutSession, format string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return json.MarshalIndent(s, "", "  ")
	case "csv":
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"timestamp", "elapsed_sec", "lat", "lon", "alt_m", "hr_bpm", "hr_quality", "steps_delta", "distance_m"})
		for _, p := range s.Points {
			lat, lon, alt, hr, hrq := "", "", "", "", ""
			if p.HasGPS {
				lat = strconv.FormatFloat(p.Lat, 'f', 6, 64)
				lon = strconv.FormatFloat(p.Lon, 'f', 6, 64)
				alt = strconv.FormatFloat(p.AltitudeM, 'f', 1, 64)
			}
			if p.HasHR {
				hr = strconv.Itoa(int(p.HeartRateBPM))
				hrq = strconv.Itoa(int(p.HRQuality))
			}
			_ = cw.Write([]string{
				p.Timestamp.UTC().Format(time.RFC3339),
				strconv.FormatInt(p.ElapsedSec, 10),
				lat, lon, alt, hr, hrq,
				strconv.FormatUint(uint64(p.StepsDelta), 10),
				strconv.FormatFloat(p.DistanceCumM, 'f', 2, 64),
			})
		}
		cw.Flush()
		return buf.Bytes(), cw.Error()
	case "gpx":
		var buf bytes.Buffer
		buf.WriteString(xml.Header)
		fmt.Fprintf(&buf, `<gpx version="1.1" creator="%s" xmlns="http://www.topografix.com/GPX/1/1" xmlns:gpxtpx="http://www.garmin.com/xmlschemas/TrackPointExtension/v1">`, s.Origin)
		buf.WriteString("\n  <metadata><name>")
		_ = xml.EscapeText(&buf, []byte(nonEmpty(s.Title, string(s.Profile))))
		fmt.Fprintf(&buf, "</name><time>%s</time><desc>uuid=%s</desc></metadata>\n  <trk><name>",
			s.StartedAt.UTC().Format(time.RFC3339), s.UUID)
		_ = xml.EscapeText(&buf, []byte(nonEmpty(s.Title, string(s.Profile))))
		fmt.Fprintf(&buf, "</name><type>%s</type><trkseg>\n", s.Profile)
		for _, p := range s.Points {
			if !p.HasGPS {
				continue
			}
			fmt.Fprintf(&buf, `    <trkpt lat="%.6f" lon="%.6f"><ele>%.1f</ele><time>%s</time>`,
				p.Lat, p.Lon, p.AltitudeM, p.Timestamp.UTC().Format(time.RFC3339))
			if p.HasHR {
				fmt.Fprintf(&buf, `<extensions><gpxtpx:TrackPointExtension><gpxtpx:hr>%d</gpxtpx:hr></gpxtpx:TrackPointExtension></extensions>`, p.HeartRateBPM)
			}
			buf.WriteString("</trkpt>\n")
		}
		buf.WriteString("  </trkseg></trk>\n</gpx>\n")
		return buf.Bytes(), nil
	case "tcx":
		sport := "Other"
		switch s.Profile {
		case WorkoutRunning, WorkoutIndoorRunning:
			sport = "Running"
		case WorkoutCycling, WorkoutIndoorCycling:
			sport = "Biking"
		}
		var buf bytes.Buffer
		buf.WriteString(xml.Header)
		buf.WriteString(`<TrainingCenterDatabase xmlns="http://www.garmin.com/xmlschemas/TrainingCenterDatabase/v2">`)
		fmt.Fprintf(&buf, "\n  <Activities><Activity Sport=\"%s\">\n    <Id>%s</Id>\n",
			sport, s.StartedAt.UTC().Format(time.RFC3339))
		fmt.Fprintf(&buf, "    <Lap StartTime=\"%s\">\n      <TotalTimeSeconds>%d</TotalTimeSeconds>\n      <DistanceMeters>%.2f</DistanceMeters>\n",
			s.StartedAt.UTC().Format(time.RFC3339), s.MovingSec, s.DistanceM)
		if s.AvgHR > 0 {
			fmt.Fprintf(&buf, "      <AverageHeartRateBpm><Value>%d</Value></AverageHeartRateBpm>\n", s.AvgHR)
		}
		buf.WriteString("      <Track>\n")
		for _, p := range s.Points {
			fmt.Fprintf(&buf, "        <Trackpoint><Time>%s</Time>", p.Timestamp.UTC().Format(time.RFC3339))
			if p.HasGPS {
				fmt.Fprintf(&buf, "<Position><LatitudeDegrees>%.6f</LatitudeDegrees><LongitudeDegrees>%.6f</LongitudeDegrees></Position><AltitudeMeters>%.1f</AltitudeMeters>",
					p.Lat, p.Lon, p.AltitudeM)
			}
			fmt.Fprintf(&buf, "<DistanceMeters>%.2f</DistanceMeters>", p.DistanceCumM)
			if p.HasHR {
				fmt.Fprintf(&buf, "<HeartRateBpm><Value>%d</Value></HeartRateBpm>", p.HeartRateBPM)
			}
			buf.WriteString("</Trackpoint>\n")
		}
		buf.WriteString("      </Track>\n    </Lap>\n    <Notes>uuid=")
		_ = xml.EscapeText(&buf, []byte(s.UUID))
		buf.WriteString("</Notes>\n  </Activity></Activities>\n</TrainingCenterDatabase>\n")
		return buf.Bytes(), nil
	default:
		return nil, fmt.Errorf("unsupported export format %q (use gpx|tcx|csv|json)", format)
	}
}

func runWorkoutCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.workouts == nil {
		return errors.New("workout manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		act := rt.workouts.Active()
		if act == nil {
			fmt.Fprintf(out, "Workout: idle (completed=%d)\n", len(rt.workouts.List()))
			return nil
		}
		fmt.Fprintf(out, "Workout: uuid=%s profile=%s state=%s elapsed=%ds moving=%ds dist=%.1fm hr=%d\n",
			act.UUID, act.Profile, act.State, act.ElapsedSec, act.MovingSec, act.DistanceM, act.AvgHR)
		return nil
	}
	switch args[0] {
	case "start":
		if len(args) < 2 {
			return errors.New("usage: workout start <running|walking|hiking|cycling|indoor_running|indoor_cycling|strength|general|custom> [title]")
		}
		prof, err := parseWorkoutProfile(args[1])
		if err != nil {
			return err
		}
		title := ""
		if len(args) > 2 {
			title = strings.Join(args[2:], " ")
		}
		s, err := rt.workouts.Start(prof, title)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Started workout %s (%s)\n", s.UUID, s.Profile)
		return nil
	case "pause":
		return rt.workouts.Pause()
	case "resume":
		return rt.workouts.Resume()
	case "finish":
		s, err := rt.workouts.Finish()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Finished workout %s (%s, %.1fm, %ds)\n", s.UUID, s.Profile, s.DistanceM, s.MovingSec)
		return nil
	case "list":
		items := rt.workouts.List()
		if len(items) == 0 {
			fmt.Fprintln(out, "No saved workouts.")
			return nil
		}
		for _, s := range items {
			fmt.Fprintf(out, "%s  %-14s  %s  %.1fm  %ds  avgHR=%d\n",
				s.UUID, s.Profile, s.StartedAt.Format(time.RFC3339), s.DistanceM, s.MovingSec, s.AvgHR)
		}
		return nil
	case "export":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("usage: workout export <uuid> <gpx|tcx|csv|json> [path]")
		}
		sess, ok := rt.workouts.Find(args[1])
		if !ok {
			return fmt.Errorf("workout %q not found", args[1])
		}
		raw, err := ExportWorkout(*sess, args[2])
		if err != nil {
			return err
		}
		if len(args) == 4 {
			if err := atomicWriteFile(args[3], raw, 0o600); err != nil {
				return err
			}
			fmt.Fprintf(out, "Exported %s (%s, %d bytes) to %s\n", sess.UUID, args[2], len(raw), args[3])
			return nil
		}
		_, err = out.Write(raw)
		return err
	case "runstr":
		if len(args) < 2 || len(args) > 3 {
			return errors.New("usage: workout runstr <uuid> [output.json]")
		}
		sess, ok := rt.workouts.Find(args[1])
		if !ok {
			return fmt.Errorf("workout %q not found", args[1])
		}
		_, raw, err := BuildRunstrExportBundle(*sess)
		if err != nil {
			return err
		}
		if len(args) == 3 {
			if err := atomicWriteFile(args[2], raw, 0o600); err != nil {
				return err
			}
			fmt.Fprintf(out, "Exported RUNSTR local bundle (%d bytes) to %s\n", len(raw), args[2])
			return nil
		}
		_, err = out.Write(raw)
		return err
	case "delete":
		if len(args) != 2 {
			return errors.New("usage: workout delete <uuid|all>")
		}
		return rt.workouts.DeleteWorkout(args[1])
	default:
		return errors.New("usage: workout status | start | pause | resume | finish | list | export | delete")
	}
}

func runHealthCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.workouts == nil {
		return errors.New("health store unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		sum := rt.workouts.SummarizeHealth("daily")
		fmt.Fprintf(out, "Health (daily): samples=%d workouts=%d steps=%d dist=%.1fm avgHR=%d restingHR=%d\n",
			sum.SampleCount, sum.WorkoutCount, sum.TotalSteps, sum.TotalDistM, sum.AvgHR, sum.RestingHR)
		return nil
	}
	switch args[0] {
	case "summary":
		rng := "daily"
		if len(args) >= 2 {
			rng = args[1]
		}
		sum := rt.workouts.SummarizeHealth(rng)
		raw, err := json.MarshalIndent(sum, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(raw))
		return nil
	case "delete-all":
		if err := rt.workouts.DeleteAllHealth(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Deleted all local health samples.")
		return nil
	default:
		return errors.New("usage: health status | health summary [daily|weekly|monthly] | health delete-all")
	}
}
