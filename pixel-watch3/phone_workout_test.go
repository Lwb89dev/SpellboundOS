//go:build linux

package main

import (
	"testing"
	"time"

	"dev.spellboundfit/watch/watchapps"
)

func TestPhoneWorkoutStatsRoundTrip(t *testing.T) {
	in := phoneWorkoutTelemetry{
		Snapshot: watchapps.WorkoutSnapshot{
			Flags:        wkFlagActive | wkFlagRunstr | wkFlagHasHR,
			Sport:        4,
			DurationSec:  3665,
			DistanceM:    24850,
			AvgSpeedX100: 2441,
			CurSpeedX100: 2710,
			CaloriesKcal: 785,
			ElevGainM:    310,
			PaceSecKm:    147,
			HRBPM:        148,
		},
		Source: "RUNSTR",
	}
	raw := encodePhoneWorkoutStats(in)
	got, err := decodePhoneWorkoutStats(raw)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if got.Snapshot != in.Snapshot || got.Source != "RUNSTR" {
		t.Fatalf("round-trip mismatch:\n got=%+v\nwant=%+v", got, in)
	}
	if _, err := decodePhoneWorkoutStats(raw[:10]); err == nil {
		t.Fatal("expected short payload to fail")
	}
	bad := append([]byte(nil), raw...)
	bad[0] = 99
	if _, err := decodePhoneWorkoutStats(bad); err == nil {
		t.Fatal("expected unknown version to fail")
	}
}

func TestPhoneWorkoutBridgeFreshAndStale(t *testing.T) {
	t.Cleanup(func() { phoneWorkoutSeen.Store(0) })
	now := uiTime(100 * time.Second)
	rt := &osRuntime{}
	u := newWatchUIShell(rt)
	u.clock = func() uiTime { return now }
	rt.ui = u
	b := newOSWatchBridge(rt, false)

	// Disconnected and no stats yet -> -1
	if _, st := u.phoneWorkoutSnapshot(); st != -1 {
		t.Fatalf("initial status = %d, want -1", st)
	}

	// Deliver active Kratos stats via dispatchControl
	tel := phoneWorkoutTelemetry{
		Snapshot: watchapps.WorkoutSnapshot{
			Flags:        wkFlagActive,
			Sport:        1,
			DurationSec:  1200,
			DistanceM:    4000,
			AvgSpeedX100: 1200,
			CaloriesKcal: 310,
		},
		Source: "Kratos",
	}
	resp := dispatchControl(b, controlFrame{kind: msgWorkoutStats, seq: 7, payload: encodePhoneWorkoutStats(tel)})
	if resp.kind != msgAck {
		t.Fatalf("dispatch kind = %#x, want msgAck", resp.kind)
	}
	snap, st := u.phoneWorkoutSnapshot()
	if st != 1 || snap.DistanceM != 4000 || snap.AvgSpeedX100 != 1200 || snap.CaloriesKcal != 310 {
		t.Fatalf("got status=%d snap=%+v", st, snap)
	}

	// While it is on screen the pulse is measured more often.
	boot := bootTime()
	if !phoneWorkoutLive(boot) || hrPeriod(boot) != hrWorkoutInterval {
		t.Fatal("a running workout does not count as live")
	}
	if later := boot.Add(workoutLinkStale + time.Second); phoneWorkoutLive(later) || hrPeriod(later) != hrInterval {
		t.Fatal("a workout nobody reports any more still counts as live")
	}
	tel.Snapshot.Flags |= wkFlagPaused
	dispatchControl(b, controlFrame{kind: msgWorkoutStats, seq: 8, payload: encodePhoneWorkoutStats(tel)})
	if phoneWorkoutLive(bootTime()) {
		t.Fatal("a paused workout counts as live")
	}

	// After stale threshold without link -> -1
	now += workoutLinkStale + time.Second
	if _, st := u.phoneWorkoutSnapshot(); st != -1 {
		t.Fatalf("stale status = %d, want -1", st)
	}
}
