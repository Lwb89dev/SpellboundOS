//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHRWindowResult(t *testing.T) {
	if _, ok := hrWindowResult([]float64{70, 72}); ok {
		t.Fatal("two estimates accepted")
	}
	if bpm, ok := hrWindowResult([]float64{90, 71, 70, 72, 140}); !ok || bpm != 72 {
		t.Fatalf("median=%v ok=%v", bpm, ok)
	}
}

func TestHRWindowStateEstimatesFromPPG(t *testing.T) {
	w := &hrWindowState{}
	raw := synthPPG(64, 25, 20, 3, 5)
	base := time.Now()
	for i, v := range raw {
		w.addAt(base.Add(time.Duration(i)*40*time.Millisecond), []float32{float32(v)})
	}
	bpm, ok := hrWindowResult(w.estimates)
	if !ok || bpm < 61 || bpm > 67 {
		t.Fatalf("bpm=%.1f ok=%v n=%d", bpm, ok, len(w.estimates))
	}
}

func TestPeriodicHeartRateStaysValid(t *testing.T) {
	rt := &osRuntime{}
	sm := newSensorManager(rt, t.TempDir())
	sm.ingestPeriodicHeartRate(72, time.Hour)
	if snap := sm.Snapshot(); !snap.HasHeartRate || snap.HeartRateBPM != 72 {
		t.Fatalf("periodic HR not visible: %+v", snap)
	}
	sm.mu.Lock()
	sm.heartRateAt = time.Now().Add(-2 * time.Hour)
	sm.mu.Unlock()
	if sm.Snapshot().HasHeartRate {
		t.Fatal("expired periodic HR still visible")
	}
	if !strings.Contains(formatHRStatus(), "every 5m0s") {
		t.Fatal(formatHRStatus())
	}
}

func TestPPGChannelStatsAndWindowLog(t *testing.T) {
	got := ppgChannelStats([][]float64{{1, 3}, nil, {5, 5}})
	if got != "c0=2/1 c2=5/0" {
		t.Fatalf("stats %q", got)
	}
	hrWindowLogPath = filepath.Join(t.TempDir(), "fitness", "hr_windows.log")
	defer func() { hrWindowLogPath = "" }()
	appendHRWindowLog("a")
	appendHRWindowLog("b")
	raw, err := os.ReadFile(hrWindowLogPath)
	if err != nil || string(raw) != "a\nb\n" {
		t.Fatalf("log %q %v", raw, err)
	}
	if info, _ := os.Stat(hrWindowLogPath); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

// The hub hands PPG samples over in bursts: every sample of a burst arrives
// at the same moment, so the stamps must carry the 25 Hz spacing.
func TestHRWindowStateBurstsGiveSamePulse(t *testing.T) {
	raw := synthPPG(64, 25, 20, 3, 5)
	streamed := &hrWindowState{}
	base := time.Now()
	for i, v := range raw {
		streamed.addAt(base.Add(time.Duration(i)*40*time.Millisecond), []float32{float32(v)})
	}
	want, ok := hrWindowResult(streamed.estimates)
	if !ok {
		t.Fatal("reference window has no result")
	}

	bursty := &hrWindowState{}
	const burst = 95 // the hub FIFO, 3.8 s
	for i, v := range raw {
		arrival := base.Add(time.Duration(i/burst+1) * burst * 40 * time.Millisecond)
		bursty.addStamped(arrival, 5_000_000_000+uint64(i)*40_000_000, []float32{float32(v)})
	}
	got, ok := hrWindowResult(bursty.estimates)
	if !ok || got < want-2 || got > want+2 {
		t.Fatalf("bursts: %.1f bpm ok=%v n=%d, streaming gave %.1f", got, ok, len(bursty.estimates), want)
	}
	if r := bursty.ppg.rate(); r < 24.9 || r > 25.1 {
		t.Fatalf("rate %.2f Hz, want 25", r)
	}
}

func TestHRWindowStateRebasesOnStampJump(t *testing.T) {
	w := &hrWindowState{}
	now := time.Now()
	for i := 0; i < 10; i++ {
		w.addStamped(now, 1_000_000_000+uint64(i)*40_000_000, []float32{1})
	}
	before := w.lastAt
	// The hub clock restarts: the new stamps are far below the old ones.
	w.addStamped(now.Add(time.Second), 100, []float32{1})
	if w.lastAt.Before(before) {
		t.Fatalf("time went back by %s", before.Sub(w.lastAt))
	}
	w.addStamped(now.Add(time.Second), 100+40_000_000, []float32{1})
	if d := w.lastAt.Sub(before); d < 0 || d > time.Second {
		t.Fatalf("after the restart the axis moved by %s", d)
	}
	// A forward jump beyond hubStampJump starts a new base too.
	last := w.lastAt
	w.addStamped(now.Add(2*time.Second), 100+40_000_000+uint64(time.Hour), []float32{1})
	if w.lastAt.Sub(last) > time.Second {
		t.Fatalf("a one-hour jump moved the axis by %s", w.lastAt.Sub(last))
	}
}

func TestHRWindowRequestIsTakenOnce(t *testing.T) {
	takeHRRequest() // clear leftovers
	if _, _, ok := takeHRRequest(); ok {
		t.Fatal("request without asking")
	}
	requestHRWindow(40*time.Second, true)
	delay, force, ok := takeHRRequest()
	if !ok || delay != 40*time.Second || !force {
		t.Fatalf("got %v %v %v", delay, force, ok)
	}
	if _, _, ok := takeHRRequest(); ok {
		t.Fatal("request taken twice")
	}
}
