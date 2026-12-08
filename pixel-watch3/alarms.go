//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	alarmsFileName  = "alarms.json"
	maxSavedAlarms  = 16
	maxStopwatchLap = 32
)

// WatchAlarm represents an offline recurring/daily watch alarm persisted locally.
type WatchAlarm struct {
	ID          string `json:"id"`
	Hour        int    `json:"hour"`
	Minute      int    `json:"minute"`
	Label       string `json:"label,omitempty"`
	Enabled     bool   `json:"enabled"`
	LastFiredOn string `json:"last_fired_on,omitempty"` // YYYY-MM-DD HH:MM to prevent duplicate triggers
}

// CountdownTimer represents a standalone offline countdown timer.
type CountdownTimer struct {
	Active    bool          `json:"active"`
	Label     string        `json:"label,omitempty"`
	Duration  time.Duration `json:"duration"`
	EndsAt    time.Time     `json:"ends_at,omitempty"`
	Remaining time.Duration `json:"remaining"`
}

// StopwatchState tracks offline elapsed time and split laps.
type StopwatchState struct {
	Running bool            `json:"running"`
	Elapsed time.Duration   `json:"elapsed"`
	Laps    []time.Duration `json:"laps,omitempty"`
}

// AlarmManager runs standalone offline alarms, countdown timer, and stopwatch
// with zero phone or Internet dependency.
type AlarmManager struct {
	mu           sync.Mutex
	rt           *osRuntime
	now          func() time.Time
	alarms       []WatchAlarm
	nextID       int
	timerActive  bool
	timerLabel   string
	timerDur     time.Duration
	timerEndsAt  time.Time
	swRunning    bool
	swStartedAt  time.Time
	swAccum      time.Duration
	swLaps       []time.Duration
}

func newAlarmManager(rt *osRuntime) *AlarmManager {
	m := &AlarmManager{
		rt:  rt,
		now: func() time.Time { return time.Now().UTC() },
	}
	m.load()
	return m
}

func (m *AlarmManager) currentLocalTime() time.Time {
	now := m.now()
	if m.rt != nil && m.rt.clock != nil {
		return m.rt.clock.LocalTime(now)
	}
	return now
}

func (m *AlarmManager) load() {
	if m.rt == nil || m.rt.store == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, dir := range m.rt.store.SearchDirs() {
		if dir == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, alarmsFileName))
		if err != nil {
			continue
		}
		var list []WatchAlarm
		if json.Unmarshal(raw, &list) == nil {
			if len(list) > maxSavedAlarms {
				list = list[:maxSavedAlarms]
			}
			m.alarms = list
			m.nextID = len(list)
			return
		}
	}
}

func (m *AlarmManager) saveLocked() error {
	if m.rt == nil || m.rt.store == nil {
		return nil
	}
	dir, err := m.rt.store.StateDir()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.alarms, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, alarmsFileName), append(raw, '\n'), 0o600)
}

func parseHHMM(spec string) (int, int, error) {
	hStr, mStr, ok := strings.Cut(strings.TrimSpace(spec), ":")
	if !ok {
		return 0, 0, errors.New("time must be HH:MM")
	}
	h, err1 := strconv.Atoi(hStr)
	min, err2 := strconv.Atoi(mStr)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || min < 0 || min > 59 {
		return 0, 0, errors.New("invalid HH:MM (00:00..23:59)")
	}
	return h, min, nil
}

func (m *AlarmManager) AddAlarm(spec, label string) (WatchAlarm, error) {
	h, min, err := parseHHMM(spec)
	if err != nil {
		return WatchAlarm{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.alarms) >= maxSavedAlarms {
		return WatchAlarm{}, fmt.Errorf("maximum of %d alarms reached", maxSavedAlarms)
	}
	m.nextID++
	alarm := WatchAlarm{
		ID:      fmt.Sprintf("alm-%d", m.nextID),
		Hour:    h,
		Minute:  min,
		Label:   strings.TrimSpace(label),
		Enabled: true,
	}
	m.alarms = append(m.alarms, alarm)
	if err := m.saveLocked(); err != nil {
		return WatchAlarm{}, err
	}
	return alarm, nil
}

func (m *AlarmManager) ListAlarms() []WatchAlarm {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]WatchAlarm, len(m.alarms))
	copy(out, m.alarms)
	return out
}

func (m *AlarmManager) RemoveAlarm(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, a := range m.alarms {
		if a.ID == id {
			m.alarms = append(m.alarms[:i], m.alarms[i+1:]...)
			return m.saveLocked()
		}
	}
	return fmt.Errorf("alarm %q not found", id)
}

func (m *AlarmManager) ToggleAlarm(id string) (WatchAlarm, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.alarms {
		if m.alarms[i].ID == id {
			m.alarms[i].Enabled = !m.alarms[i].Enabled
			if err := m.saveLocked(); err != nil {
				return WatchAlarm{}, err
			}
			return m.alarms[i], nil
		}
	}
	return WatchAlarm{}, fmt.Errorf("alarm %q not found", id)
}

func (m *AlarmManager) StartTimer(d time.Duration, label string) (CountdownTimer, error) {
	if d <= 0 || d > 24*time.Hour {
		return CountdownTimer{}, errors.New("timer duration must be between 1s and 24h")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.timerActive = true
	m.timerLabel = strings.TrimSpace(label)
	m.timerDur = d
	m.timerEndsAt = now.Add(d)
	return CountdownTimer{
		Active:    true,
		Label:     m.timerLabel,
		Duration:  d,
		EndsAt:    m.timerEndsAt,
		Remaining: d,
	}, nil
}

func (m *AlarmManager) StopTimer() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.timerActive = false
	m.timerEndsAt = time.Time{}
}

func (m *AlarmManager) TimerStatus() CountdownTimer {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.timerActive {
		return CountdownTimer{}
	}
	rem := m.timerEndsAt.Sub(m.now())
	if rem < 0 {
		rem = 0
	}
	return CountdownTimer{
		Active:    true,
		Label:     m.timerLabel,
		Duration:  m.timerDur,
		EndsAt:    m.timerEndsAt,
		Remaining: rem,
	}
}

func (m *AlarmManager) StopwatchStart() StopwatchState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.swRunning {
		m.swRunning = true
		m.swStartedAt = m.now()
	}
	return m.stopwatchLocked()
}

func (m *AlarmManager) StopwatchStop() StopwatchState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.swRunning {
		m.swAccum += m.now().Sub(m.swStartedAt)
		m.swRunning = false
	}
	return m.stopwatchLocked()
}

func (m *AlarmManager) StopwatchLap() StopwatchState {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stopwatchLocked()
	if len(m.swLaps) < maxStopwatchLap {
		m.swLaps = append(m.swLaps, st.Elapsed)
	}
	return m.stopwatchLocked()
}

func (m *AlarmManager) StopwatchReset() StopwatchState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.swRunning = false
	m.swAccum = 0
	m.swLaps = nil
	return m.stopwatchLocked()
}

func (m *AlarmManager) StopwatchStatus() StopwatchState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopwatchLocked()
}

func (m *AlarmManager) stopwatchLocked() StopwatchState {
	elapsed := m.swAccum
	if m.swRunning {
		elapsed += m.now().Sub(m.swStartedAt)
	}
	laps := make([]time.Duration, len(m.swLaps))
	copy(laps, m.swLaps)
	return StopwatchState{
		Running: m.swRunning,
		Elapsed: elapsed,
		Laps:    laps,
	}
}

// Tick evaluates due alarms and countdown timer completion.
func (m *AlarmManager) Tick() (fired []OSEvent) {
	nowUTC := m.now()
	local := m.currentLocalTime()
	stamp := local.Format("2006-01-02 15:04")

	m.mu.Lock()
	changed := false
	for i := range m.alarms {
		a := &m.alarms[i]
		if !a.Enabled || a.LastFiredOn == stamp {
			continue
		}
		if local.Hour() == a.Hour && local.Minute() == a.Minute {
			a.LastFiredOn = stamp
			changed = true
			label := a.Label
			if label == "" {
				label = fmt.Sprintf("Alarm %02d:%02d", a.Hour, a.Minute)
			}
			fired = append(fired, OSEvent{
				Topic:  "clock",
				Type:   "alarm",
				Source: "alarm-mgr",
				Payload: map[string]any{
					"id":    a.ID,
					"time":  fmt.Sprintf("%02d:%02d", a.Hour, a.Minute),
					"label": label,
				},
			})
		}
	}
	if changed {
		_ = m.saveLocked()
	}
	if m.timerActive && !nowUTC.Before(m.timerEndsAt) {
		label := m.timerLabel
		if label == "" {
			label = "Timer done"
		}
		dur := m.timerDur
		m.timerActive = false
		m.timerEndsAt = time.Time{}
		fired = append(fired, OSEvent{
			Topic:  "clock",
			Type:   "timer",
			Source: "alarm-mgr",
			Payload: map[string]any{
				"label":       label,
				"duration_ms": dur.Milliseconds(),
			},
		})
	}
	m.mu.Unlock()

	for _, ev := range fired {
		if m.rt != nil && m.rt.power != nil {
			m.rt.power.NotifyActivity("clock:" + ev.Type)
		}
		if m.rt != nil && m.rt.bus != nil {
			m.rt.bus.Publish(ev)
		}
	}
	return fired
}

func (m *AlarmManager) Run(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.Tick()
		}
	}
}

func runAlarmCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.alarms == nil {
		return errors.New("alarm manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "list") {
		list := rt.alarms.ListAlarms()
		if len(list) == 0 {
			fmt.Fprintln(out, "Alarms: none")
			return nil
		}
		for _, a := range list {
			state := "off"
			if a.Enabled {
				state = "on"
			}
			fmt.Fprintf(out, "  %-8s %02d:%02d  %-3s  %s\n", a.ID, a.Hour, a.Minute, state, a.Label)
		}
		return nil
	}
	switch args[0] {
	case "add":
		if len(args) < 2 {
			return errors.New("usage: alarm add HH:MM [label]")
		}
		label := ""
		if len(args) > 2 {
			label = strings.Join(args[2:], " ")
		}
		a, err := rt.alarms.AddAlarm(args[1], label)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Added alarm %s at %02d:%02d (%s)\n", a.ID, a.Hour, a.Minute, a.Label)
		return nil
	case "remove":
		if len(args) != 2 {
			return errors.New("usage: alarm remove <id>")
		}
		if err := rt.alarms.RemoveAlarm(args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "Removed alarm %s\n", args[1])
		return nil
	case "toggle":
		if len(args) != 2 {
			return errors.New("usage: alarm toggle <id>")
		}
		a, err := rt.alarms.ToggleAlarm(args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Alarm %s enabled=%v\n", a.ID, a.Enabled)
		return nil
	default:
		return errors.New("usage: alarm list | add HH:MM [label] | remove <id> | toggle <id>")
	}
}

func runTimerCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.alarms == nil {
		return errors.New("alarm manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		t := rt.alarms.TimerStatus()
		if !t.Active {
			fmt.Fprintln(out, "Timer: idle")
			return nil
		}
		fmt.Fprintf(out, "Timer: active remaining=%s total=%s label=%q\n",
			t.Remaining.Truncate(100*time.Millisecond), t.Duration, t.Label)
		return nil
	}
	switch args[0] {
	case "start":
		if len(args) < 2 {
			return errors.New("usage: timer start <seconds|duration> [label]")
		}
		var d time.Duration
		if secs, err := strconv.Atoi(args[1]); err == nil {
			d = time.Duration(secs) * time.Second
		} else {
			var parseErr error
			d, parseErr = time.ParseDuration(args[1])
			if parseErr != nil {
				return errors.New("invalid timer duration (use seconds or e.g. 2m30s)")
			}
		}
		label := ""
		if len(args) > 2 {
			label = strings.Join(args[2:], " ")
		}
		t, err := rt.alarms.StartTimer(d, label)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Timer started: %s (%s)\n", t.Duration, t.Label)
		return nil
	case "stop":
		rt.alarms.StopTimer()
		fmt.Fprintln(out, "Timer stopped")
		return nil
	default:
		return errors.New("usage: timer status | start <seconds|duration> [label] | stop")
	}
}

func runStopwatchCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.alarms == nil {
		return errors.New("alarm manager unavailable")
	}
	var st StopwatchState
	if len(args) == 0 || args[0] == "status" {
		st = rt.alarms.StopwatchStatus()
	} else {
		switch args[0] {
		case "start":
			st = rt.alarms.StopwatchStart()
		case "stop":
			st = rt.alarms.StopwatchStop()
		case "lap":
			st = rt.alarms.StopwatchLap()
		case "reset":
			st = rt.alarms.StopwatchReset()
		default:
			return errors.New("usage: stopwatch status | start | stop | lap | reset")
		}
	}
	fmt.Fprintf(out, "Stopwatch: running=%v elapsed=%s laps=%d\n",
		st.Running, st.Elapsed.Truncate(10*time.Millisecond), len(st.Laps))
	for i, l := range st.Laps {
		fmt.Fprintf(out, "  lap %d: %s\n", i+1, l.Truncate(10*time.Millisecond))
	}
	return nil
}
