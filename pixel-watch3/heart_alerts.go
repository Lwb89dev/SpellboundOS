//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Heart alerts: an irregular rhythm that keeps coming back, and a heart rate
// that stays above or below a limit while the wearer is still. One window is
// never enough: every alert needs several windows that agree, spread over
// time, as the published watch features do (docs/HEART_ALERTS.md). After a
// suspicious window the next ones come sooner, so a real problem is confirmed
// in half an hour and a fluke is dropped as soon as a clean window follows.
// The alerts are not a diagnosis and say so.

const (
	// Irregular rhythm: 5 of the last 6 readable windows irregular, the
	// irregular ones spread over at least 30 minutes (one burst of motion
	// cannot do that), within 48 hours.
	rhythmConfirmNeed    = 5
	rhythmConfirmOf      = 6
	rhythmConfirmSpan    = 30 * time.Minute
	rhythmConfirmEvery   = 7*time.Minute + 30*time.Second
	rhythmSequenceMax    = 48 * time.Hour
	rhythmSequenceTries  = 24 // windows of one confirmation, readable or not
	rhythmRegularEnds    = 2  // readable windows that are not irregular end it
	rhythmAlertCooldown  = 24 * time.Hour
	rhythmStillSteps     = 2 // steps during a window that still count as still
	rateConfirmNeed      = 3
	rateConfirmSpan      = 10 * time.Minute
	rateConfirmEvery     = 5 * time.Minute
	rateSequenceGap      = 20 * time.Minute // no qualifying window for this long ends it
	rateSequenceTries    = 8
	rateStillStepsTotal  = 150 // steps over the whole confirmation
	rateAlertCooldown    = 4 * time.Hour
	heartAlertStateFile  = "heart_alerts.json"
	heartAlertEventLimit = 60
	tachoKeep            = 48 * time.Hour
)

// tachoRecord is one readable window.
type tachoRecord struct {
	At    time.Time   `json:"at"`
	Class rhythmClass `json:"class"`
	BPM   float64     `json:"bpm"`
}

// rateSequence is a confirmation of a high or low heart rate in progress.
type rateSequence struct {
	Start      time.Time `json:"start,omitempty"`
	Last       time.Time `json:"last,omitempty"`
	Count      int       `json:"count,omitempty"`
	Tries      int       `json:"tries,omitempty"`
	StepsStart uint32    `json:"steps_start,omitempty"`
	HaveSteps  bool      `json:"have_steps,omitempty"`
	Peak       float64   `json:"peak,omitempty"` // highest (high) or lowest (low) value seen
}

func (s rateSequence) active() bool { return !s.Start.IsZero() }

// heartMonitorState is what survives a reboot.
type heartMonitorState struct {
	Tachos       []tachoRecord `json:"tachos,omitempty"`
	SeqStart     time.Time     `json:"seq_start,omitempty"`
	SeqTries     int           `json:"seq_tries,omitempty"`
	LastRhythm   time.Time     `json:"last_rhythm_alert,omitempty"`
	High         rateSequence  `json:"high,omitempty"`
	Low          rateSequence  `json:"low,omitempty"`
	LastHigh     time.Time     `json:"last_high_alert,omitempty"`
	LastLow      time.Time     `json:"last_low_alert,omitempty"`
	Events       []string      `json:"events,omitempty"`
	LastReadable time.Time     `json:"last_readable,omitempty"`
	LastClass    rhythmClass   `json:"last_class,omitempty"`
	AlertsRaised int           `json:"alerts_raised,omitempty"`
	WindowsSeen  int           `json:"windows_seen,omitempty"`
	WindowsStill int           `json:"windows_still,omitempty"`
	LastAnalysis string        `json:"last_analysis,omitempty"`
}

type heartMonitor struct {
	mu   sync.Mutex
	path string
	st   heartMonitorState
}

var heartMon = &heartMonitor{}

// heartAlert is an alert to raise.
type heartAlert struct {
	Kind  string // rhythm, high, low
	Title string
	Body  string
}

// heartWindow is what one finished window tells the monitor.
type heartWindow struct {
	At        time.Time
	Wrist     bool // the window found a wrist and measured
	RateOK    bool // the heart rate passed hrWindowVerdict
	BPM       float64
	Still     bool // no steps or wrist motion during the window
	Steps     uint32
	HaveSteps bool
	Workout   bool // a workout is running: a high rate is expected
	Rhythm    *rhythmResult
}

func (h *heartMonitor) setPath(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.path = path
	if raw, err := os.ReadFile(path); err == nil {
		var st heartMonitorState
		if json.Unmarshal(raw, &st) == nil {
			h.st = st
		}
	}
}

func (h *heartMonitor) saveLocked() {
	if h.path == "" {
		return
	}
	raw, err := json.Marshal(h.st)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(h.path), 0o700)
	_ = atomicWriteFile(h.path, raw, 0o600)
}

func (h *heartMonitor) eventLocked(now time.Time, format string, args ...any) {
	line := now.UTC().Format(time.RFC3339) + " " + fmt.Sprintf(format, args...)
	h.st.Events = append(h.st.Events, line)
	if len(h.st.Events) > heartAlertEventLimit {
		h.st.Events = h.st.Events[len(h.st.Events)-heartAlertEventLimit:]
	}
}

// observe takes one window and returns the alerts to raise and how soon the
// next window should come to confirm something (0: on schedule).
func (h *heartMonitor) observe(w heartWindow, cfg OSConfig, lang string) (alerts []heartAlert, next time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	defer h.saveLocked()
	h.st.WindowsSeen++
	if w.Still {
		h.st.WindowsStill++
	}
	if a, n := h.observeRhythmLocked(w, cfg, lang); a != nil || n > 0 {
		if a != nil {
			alerts = append(alerts, *a)
		}
		next = minPositive(next, n)
	}
	if a, n := h.observeRateLocked(w, cfg, lang, true); a != nil || n > 0 {
		if a != nil {
			alerts = append(alerts, *a)
		}
		next = minPositive(next, n)
	}
	if a, n := h.observeRateLocked(w, cfg, lang, false); a != nil || n > 0 {
		if a != nil {
			alerts = append(alerts, *a)
		}
		next = minPositive(next, n)
	}
	h.st.AlertsRaised += len(alerts)
	return alerts, next
}

func minPositive(a, b time.Duration) time.Duration {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	}
	return min(a, b)
}

func (h *heartMonitor) observeRhythmLocked(w heartWindow, cfg OSConfig, lang string) (*heartAlert, time.Duration) {
	now := w.At
	// Forget windows older than 48 hours.
	keep := h.st.Tachos[:0]
	for _, t := range h.st.Tachos {
		if now.Sub(t.At) < tachoKeep {
			keep = append(keep, t)
		}
	}
	h.st.Tachos = keep
	if w.Rhythm != nil {
		h.st.LastAnalysis = w.Rhythm.String()
	}
	if cfg.HeartRhythmOff {
		h.st.SeqStart, h.st.SeqTries = time.Time{}, 0
		return nil, 0
	}
	if w.Rhythm != nil && w.Rhythm.Class != rhythmUnreadable {
		h.st.Tachos = append(h.st.Tachos, tachoRecord{At: now, Class: w.Rhythm.Class, BPM: w.Rhythm.MeanBPM})
		h.st.LastReadable, h.st.LastClass = now, w.Rhythm.Class
		if w.Rhythm.Class == rhythmIrregular && h.st.SeqStart.IsZero() {
			h.st.SeqStart, h.st.SeqTries = now, 0
			h.eventLocked(now, "irregular window: confirmation starts (%s)", w.Rhythm)
		}
	}
	if h.st.SeqStart.IsZero() {
		return nil, 0
	}
	h.st.SeqTries++
	var seq []tachoRecord
	for _, t := range h.st.Tachos {
		if !t.At.Before(h.st.SeqStart) {
			seq = append(seq, t)
		}
	}
	last := seq
	if len(last) > rhythmConfirmOf {
		last = last[len(last)-rhythmConfirmOf:]
	}
	irregular, other := 0, 0
	var firstIrr, lastIrr time.Time
	for _, t := range last {
		if t.Class == rhythmIrregular {
			irregular++
			if firstIrr.IsZero() {
				firstIrr = t.At
			}
			lastIrr = t.At
		}
	}
	for _, t := range seq {
		if t.Class != rhythmIrregular {
			other++
		}
	}
	end := func(why string) {
		h.eventLocked(now, "confirmation ends without an alert: %s (%d irregular of %d readable)", why, irregular, len(seq))
		h.st.SeqStart, h.st.SeqTries = time.Time{}, 0
	}
	switch {
	case irregular >= rhythmConfirmNeed && lastIrr.Sub(firstIrr) >= rhythmConfirmSpan:
		h.st.SeqStart, h.st.SeqTries = time.Time{}, 0
		if !h.st.LastRhythm.IsZero() && now.Sub(h.st.LastRhythm) < rhythmAlertCooldown {
			h.eventLocked(now, "irregular rhythm confirmed again (%d of %d); alert already given %s ago", irregular, len(last), now.Sub(h.st.LastRhythm).Truncate(time.Minute))
			return nil, 0
		}
		h.st.LastRhythm = now
		h.eventLocked(now, "ALERT irregular rhythm: %d of the last %d readable windows over %s", irregular, len(last), lastIrr.Sub(firstIrr).Truncate(time.Minute))
		a := rhythmAlertText(lang, irregular, len(last), firstIrr, lastIrr)
		return &a, 0
	case other >= rhythmRegularEnds:
		end("regular windows came back")
		return nil, 0
	case now.Sub(h.st.SeqStart) > rhythmSequenceMax:
		end("48 hours passed")
		return nil, 0
	case h.st.SeqTries >= rhythmSequenceTries:
		end("too many windows without a verdict")
		return nil, 0
	}
	return nil, rhythmConfirmEvery
}

func (h *heartMonitor) observeRateLocked(w heartWindow, cfg OSConfig, lang string, high bool) (*heartAlert, time.Duration) {
	now := w.At
	seq, lastAlert, limit, name := &h.st.High, &h.st.LastHigh, cfg.heartHighLimit(), "high"
	if !high {
		seq, lastAlert, limit, name = &h.st.Low, &h.st.LastLow, cfg.heartLowLimit(), "low"
	}
	if limit <= 0 {
		*seq = rateSequence{}
		return nil, 0
	}
	beyond := w.BPM >= float64(limit)
	if !high {
		beyond = w.BPM <= float64(limit)
	}
	qualifies := w.Wrist && w.RateOK && w.Still && !w.Workout && beyond
	switch {
	case qualifies:
		if !seq.active() {
			*seq = rateSequence{Start: now, StepsStart: w.Steps, HaveSteps: w.HaveSteps, Peak: w.BPM}
			h.eventLocked(now, "%s heart rate %.0f bpm at rest (limit %d): confirmation starts", name, w.BPM, limit)
		}
		seq.Count++
		seq.Tries++
		seq.Last = now
		if (high && w.BPM > seq.Peak) || (!high && w.BPM < seq.Peak) {
			seq.Peak = w.BPM
		}
	case w.Wrist && w.RateOK:
		// A clean reading inside the limit, or while moving: it ends it.
		if seq.active() {
			h.eventLocked(now, "%s heart rate confirmation ends: %.0f bpm (still=%v)", name, w.BPM, w.Still)
		}
		*seq = rateSequence{}
		return nil, 0
	default:
		// A window that says nothing: try again soon, for a while.
		if !seq.active() {
			return nil, 0
		}
		seq.Tries++
		if now.Sub(seq.Last) > rateSequenceGap || seq.Tries >= rateSequenceTries {
			h.eventLocked(now, "%s heart rate confirmation ends: no clean reading", name)
			*seq = rateSequence{}
			return nil, 0
		}
		return nil, rateConfirmEvery
	}
	walked := uint32(0)
	if seq.HaveSteps && w.HaveSteps && w.Steps >= seq.StepsStart {
		walked = w.Steps - seq.StepsStart
	}
	if walked > rateStillStepsTotal {
		h.eventLocked(now, "%s heart rate confirmation ends: %d steps (not at rest)", name, walked)
		*seq = rateSequence{}
		return nil, 0
	}
	if seq.Count >= rateConfirmNeed && now.Sub(seq.Start) >= rateConfirmSpan {
		span, peak := now.Sub(seq.Start), seq.Peak
		*seq = rateSequence{}
		if !lastAlert.IsZero() && now.Sub(*lastAlert) < rateAlertCooldown {
			h.eventLocked(now, "%s heart rate confirmed again; alert already given %s ago", name, now.Sub(*lastAlert).Truncate(time.Minute))
			return nil, 0
		}
		*lastAlert = now
		h.eventLocked(now, "ALERT %s heart rate: %.0f bpm (limit %d) over %s at rest", name, w.BPM, limit, span.Truncate(time.Minute))
		a := rateAlertText(lang, high, limit, w.BPM, peak, span)
		return &a, 0
	}
	if seq.Tries >= rateSequenceTries {
		*seq = rateSequence{}
		return nil, 0
	}
	return nil, rateConfirmEvery
}

// rhythmAlertText is the alert for a confirmed irregular rhythm.
func rhythmAlertText(lang string, irregular, of int, first, last time.Time) heartAlert {
	mins := int(last.Sub(first).Minutes())
	if lang == "it" {
		return heartAlert{Kind: "rhythm", Title: "Ritmo cardiaco irregolare",
			Body: fmt.Sprintf("In %d misurazioni su %d, nell'arco di %d minuti, il battito è risultato irregolare, come può accadere con la fibrillazione atriale. "+
				"Non è una diagnosi: parlane con un medico, che può confermarlo con un ECG. "+
				"Se hai dolore al petto, fiato corto, svenimenti o debolezza improvvisa, chiama subito il 112.", irregular, of, mins)}
	}
	return heartAlert{Kind: "rhythm", Title: "Irregular heart rhythm",
		Body: fmt.Sprintf("In %d of %d readings over %d minutes your pulse was irregular, as can happen with atrial fibrillation. "+
			"This is not a diagnosis: talk to a doctor, who can check it with an ECG. "+
			"If you have chest pain, shortness of breath, fainting or sudden weakness, call emergency services now.", irregular, of, mins)}
}

// rateAlertText is the alert for a heart rate that stayed beyond its limit.
func rateAlertText(lang string, high bool, limit int, bpm, peak float64, span time.Duration) heartAlert {
	mins := int(span.Minutes())
	kind := "high"
	if !high {
		kind = "low"
	}
	if lang == "it" {
		title, side := "Battito alto a riposo", "sopra"
		if !high {
			title, side = "Battito basso", "sotto"
		}
		return heartAlert{Kind: kind, Title: title,
			Body: fmt.Sprintf("Il battito è rimasto %s %d bpm per almeno %d minuti mentre eri fermo (ultimo %.0f, estremo %.0f bpm). "+
				"Non è una diagnosi. Se ti senti male, hai dolore al petto, fiato corto o capogiri, chiama il 112.", side, limit, mins, bpm, peak)}
	}
	title, side := "High heart rate at rest", "above"
	if !high {
		title, side = "Low heart rate", "below"
	}
	return heartAlert{Kind: kind, Title: title,
		Body: fmt.Sprintf("Your heart rate stayed %s %d bpm for at least %d minutes while you were still (last %.0f, extreme %.0f bpm). "+
			"This is not a diagnosis. If you feel unwell, have chest pain, shortness of breath or dizziness, call emergency services.", side, limit, mins, bpm, peak)}
}

// raiseHeartAlerts shows the alerts on the watch: stored in the notification
// centre, a strong buzz, the screen on, also in Do Not Disturb.
func raiseHeartAlerts(rt *osRuntime, alerts []heartAlert) {
	for _, a := range alerts {
		if rt != nil && rt.logs != nil {
			rt.logs.Log("warn", "heart", "alert %s: %s", a.Kind, a.Title)
		}
		if rt == nil || rt.bus == nil {
			continue
		}
		app := "Health"
		if rt.store != nil && effectiveLanguage(rt.store.Config().Language) == "it" {
			app = "Salute"
		}
		rt.bus.Publish(OSEvent{
			Topic:  "notification",
			Type:   "health",
			Source: "spellbound:heart",
			Payload: map[string]any{
				"app":     app,
				"author":  a.Title,
				"summary": a.Body,
				"kind":    a.Kind,
			},
		})
	}
}

// rhythmStatusLine is the rhythm line of the Health app: the latest readable
// window and the count over 48 hours. Empty before the first.
func rhythmStatusLine(lang string) string {
	heartMon.mu.Lock()
	defer heartMon.mu.Unlock()
	st := heartMon.st
	if st.LastReadable.IsZero() {
		return ""
	}
	irr, n := 0, 0
	for _, t := range st.Tachos {
		n++
		if t.Class == rhythmIrregular {
			irr++
		}
	}
	word := map[rhythmClass][2]string{
		rhythmRegular:   {"regular", "regolare"},
		rhythmIrregular: {"irregular", "irregolare"},
		rhythmEctopy:    {"extra beats", "battiti extra"},
	}[st.LastClass]
	if lang == "it" {
		s := fmt.Sprintf("Ultimo: %s · %d irregolari su %d in 48 h", word[1], irr, n)
		if !st.SeqStart.IsZero() {
			s += " · verifica in corso"
		}
		return s
	}
	s := fmt.Sprintf("Last: %s · %d irregular of %d in 48 h", word[0], irr, n)
	if !st.SeqStart.IsZero() {
		s += " · checking"
	}
	return s
}

// formatHeartAlertStatus is `sensors rhythm`.
func formatHeartAlertStatus() string {
	heartMon.mu.Lock()
	defer heartMon.mu.Unlock()
	st := heartMon.st
	var b strings.Builder
	counts := map[rhythmClass]int{}
	for _, t := range st.Tachos {
		counts[t.Class]++
	}
	fmt.Fprintf(&b, "Heart alerts: windows=%d still=%d readable_48h=%d (regular=%d irregular=%d extra-beats=%d) alerts=%d\n",
		st.WindowsSeen, st.WindowsStill, len(st.Tachos), counts[rhythmRegular], counts[rhythmIrregular], counts[rhythmEctopy], st.AlertsRaised)
	if st.LastAnalysis != "" {
		fmt.Fprintf(&b, "last analysis: %s\n", st.LastAnalysis)
	}
	if !st.SeqStart.IsZero() {
		fmt.Fprintf(&b, "irregular rhythm confirmation since %s (%d windows)\n", st.SeqStart.UTC().Format(time.RFC3339), st.SeqTries)
	}
	if st.High.active() {
		fmt.Fprintf(&b, "high rate confirmation: %d windows since %s\n", st.High.Count, st.High.Start.UTC().Format(time.RFC3339))
	}
	if st.Low.active() {
		fmt.Fprintf(&b, "low rate confirmation: %d windows since %s\n", st.Low.Count, st.Low.Start.UTC().Format(time.RFC3339))
	}
	for _, e := range st.Events {
		b.WriteString(e + "\n")
	}
	return b.String()
}
