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
