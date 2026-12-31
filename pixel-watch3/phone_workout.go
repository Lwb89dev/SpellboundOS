//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"dev.spellboundfit/watch/watchapps"
)

// Live phone workout telemetry (Kratos / RUNSTR) carried over the encrypted
// SpellboundFit companion link. Only workout telemetry travels here (average
// speed, distance, calories, elapsed time, sport, pace, elevation) — never
// body-profile metrics (weight, height, age, sex, BMI) or GPS coordinates.
const (
	// Watch to phone: u8 1 = a watch app with "workout_link" is on screen, 0 = gone.
	msgWorkoutStatsWant = 0x34
	// Phone to watch: compact live workout telemetry struct.
	msgWorkoutStats = 0x35
	// Watch to phone: u8 command (1=pause, 2=resume, 3=lap, 4=stop).
	msgWorkoutCmd = 0x36

	workoutStatsHeaderLen = 24
	workoutLinkAskEvery   = 10 * time.Second
	workoutLinkStale      = 20 * time.Second
	workoutLinkConnected  = 45 * time.Second
)

const (
	wkFlagActive   = 1 << 0
	wkFlagPaused   = 1 << 1
	wkFlagImperial = 1 << 2
	wkFlagRunstr   = 1 << 3
	wkFlagHasHR    = 1 << 4
)

type phoneWorkoutTelemetry struct {
	Snapshot watchapps.WorkoutSnapshot
	Source   string
}

func decodePhoneWorkoutStats(p []byte) (phoneWorkoutTelemetry, error) {
	if len(p) < workoutStatsHeaderLen || p[0] != 1 {
		return phoneWorkoutTelemetry{}, errors.New("invalid workout stats payload")
	}
	le := binary.LittleEndian
	t := phoneWorkoutTelemetry{
		Snapshot: watchapps.WorkoutSnapshot{
			Flags:        uint32(p[1]),
			Sport:        uint32(p[2]),
			DurationSec:  le.Uint32(p[4:8]),
			DistanceM:    le.Uint32(p[8:12]),
			AvgSpeedX100: uint32(le.Uint16(p[12:14])),
			CurSpeedX100: uint32(le.Uint16(p[14:16])),
			CaloriesKcal: uint32(le.Uint16(p[16:18])),
			ElevGainM:    uint32(le.Uint16(p[18:20])),
			PaceSecKm:    uint32(le.Uint16(p[20:22])),
			HRBPM:        uint32(le.Uint16(p[22:24])),
		},
	}
	if len(p) > workoutStatsHeaderLen {
		n := int(p[workoutStatsHeaderLen])
		if workoutStatsHeaderLen+1+n > len(p) || n > 16 {
			return phoneWorkoutTelemetry{}, errors.New("invalid workout source label")
		}
		src := string(p[workoutStatsHeaderLen+1 : workoutStatsHeaderLen+1+n])
		if !utf8.ValidString(src) {
			return phoneWorkoutTelemetry{}, errors.New("non-utf8 workout source label")
		}
		t.Source = src
	}
	return t, nil
}

func encodePhoneWorkoutStats(t phoneWorkoutTelemetry) []byte {
	src := truncateUTF8(t.Source, 16)
	out := make([]byte, workoutStatsHeaderLen+1+len(src))
	le := binary.LittleEndian
	out[0] = 1
	out[1] = byte(t.Snapshot.Flags)
	out[2] = byte(t.Snapshot.Sport)
	out[3] = 0
	le.PutUint32(out[4:8], t.Snapshot.DurationSec)
	le.PutUint32(out[8:12], t.Snapshot.DistanceM)
	le.PutUint16(out[12:14], uint16(min(t.Snapshot.AvgSpeedX100, 0xFFFF)))
	le.PutUint16(out[14:16], uint16(min(t.Snapshot.CurSpeedX100, 0xFFFF)))
	le.PutUint16(out[16:18], uint16(min(t.Snapshot.CaloriesKcal, 0xFFFF)))
	le.PutUint16(out[18:20], uint16(min(t.Snapshot.ElevGainM, 0xFFFF)))
	le.PutUint16(out[20:22], uint16(min(t.Snapshot.PaceSecKm, 0xFFFF)))
	le.PutUint16(out[22:24], uint16(min(t.Snapshot.HRBPM, 0xFFFF)))
	out[workoutStatsHeaderLen] = byte(len(src))
	copy(out[workoutStatsHeaderLen+1:], src)
	return out
}

func encodeWorkoutStatsWant(on bool) []byte {
	if on {
		return []byte{1}
	}
	return []byte{0}
}

// phoneWorkoutState belongs to WatchUIShell.mu.
type phoneWorkoutState struct {
	data   phoneWorkoutTelemetry
	have   bool
	seenAt uiTime
	on     bool   // phone was told a workout_link watch app is visible
	asked  uiTime // last time msgWorkoutStatsWant(1) was sent
}

// syncWorkoutLinkLocked mirrors syncNavMapLocked: tells the phone when a watch
// app with "workout_link" permission is open and visible, repeating every 10 s
// so the phone stops automatically if the watch sleeps or disconnects.
func (u *WatchUIShell) syncWorkoutLinkLocked() {
	s, now := &u.phoneWorkout, u.clk()
	want := !u.appDark && u.app != nil && !u.app.closing && !u.app.paused &&
		u.app.app != nil && u.app.app.Manifest != nil &&
		u.app.app.Manifest.Has(watchapps.PermWorkoutLink)
	if want == s.on && (!want || now-s.asked < workoutLinkAskEvery) {
		return
	}
	s.on, s.asked = want, now
	send := phoneSender(u.rt)
	if send != nil {
		payload := encodeWorkoutStatsWant(want)
		go func() { _ = send(msgWorkoutStatsWant, payload) }()
	}
}

// phoneWorkoutSeen is the boot time (ns) of the last report of a running
// workout, 0 when it was paused or over. Reports come at least every 8 s, and
// only while a watch app shows them.
var phoneWorkoutSeen atomic.Int64

// phoneWorkoutLive reports whether a workout on the phone runs and is on screen.
func phoneWorkoutLive(boot time.Time) bool {
	at := phoneWorkoutSeen.Load()
	return at != 0 && boot.Sub(time.Unix(0, at)) <= workoutLinkStale
}

// hrPeriod is the time from one automatic heart-rate window to the next.
func hrPeriod(boot time.Time) time.Duration {
	if phoneWorkoutLive(boot) {
		return hrWorkoutInterval
	}
	return hrInterval
}

type watchWorkoutSink interface {
	updatePhoneWorkout(t phoneWorkoutTelemetry) error
}

func (b *osWatchBridge) updatePhoneWorkout(t phoneWorkoutTelemetry) error {
	if b.rt == nil || b.rt.ui == nil {
		return errors.New("workout screen unavailable")
	}
	b.rt.touchLink()
	seen := int64(0)
	if f := t.Snapshot.Flags; f&wkFlagActive != 0 && f&wkFlagPaused == 0 {
		seen = bootTime().UnixNano()
	}
	phoneWorkoutSeen.Store(seen)
	u := b.rt.ui
	u.mu.Lock()
	u.phoneWorkout.data = t
	u.phoneWorkout.have = true
	u.phoneWorkout.seenAt = u.clk()
	var notify *watchapps.App
	if u.app != nil && !u.app.closing && !u.app.paused && u.app.app != nil &&
		u.app.app.Manifest != nil && u.app.app.Manifest.Has(watchapps.PermWorkoutLink) {
		notify = u.app.app
	}
	u.mu.Unlock()
	if notify != nil {
		notify.Send(watchapps.Event{Kind: watchapps.EvWorkoutUpdate})
	}
	return nil
}

func (u *WatchUIShell) phoneWorkoutSnapshot() (watchapps.WorkoutSnapshot, int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.clk()
	s := &u.phoneWorkout
	connected := phoneSender(u.rt) != nil
	if s.have && now-s.seenAt <= workoutLinkStale {
		if s.data.Snapshot.Flags&wkFlagActive != 0 {
			return s.data.Snapshot, 1
		}
		return s.data.Snapshot, 0
	}
	if connected {
		return watchapps.WorkoutSnapshot{}, 0
	}
	return watchapps.WorkoutSnapshot{}, -1
}

func (u *WatchUIShell) sendPhoneWorkoutCmd(cmd int) bool {
	if cmd < 1 || cmd > 4 {
		return false
	}
	send := phoneSender(u.rt)
	if send == nil {
		return false
	}
	go func() { _ = send(msgWorkoutCmd, []byte{byte(cmd)}) }()
	return true
}
