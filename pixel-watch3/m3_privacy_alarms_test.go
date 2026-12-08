//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func TestProductionOfflinePolicyBlocksAllDirectNetwork(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.outbox = newActionOutbox(rt)
	rt.sync = newNostrSyncService(rt, time.Minute)
	_, err := rt.store.UpdateConfig(func(c *OSConfig) error {
		c.RelayURL = "wss://relay.example.com"
		c.Identities = []string{"Outkast=" + strings.Repeat("a", 64)}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if rt.privacy.DirectNetworkAllowed() {
		t.Fatalf("default production build must deny direct watch networking")
	}
	if _, err := rt.clock.SyncSNTP(context.Background(), "pool.ntp.org:123"); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for SyncSNTP, got %v", err)
	}
	if err := rt.sync.SyncOnce(context.Background()); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for NostrSync.SyncOnce, got %v", err)
	}
	if _, _, err := rt.outbox.Flush(context.Background()); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for Outbox.Flush, got %v", err)
	}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"net", "wifi", "connect", "HomeSSID", "secret"}, rt); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for net wifi connect, got %v", err)
	}
	if err := runWithRuntime(&out, []string{"net", "wifi", "scan"}, rt); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for net wifi scan, got %v", err)
	}
	if err := runWithRuntime(&out, []string{"feed", "wss://relay.example.com", strings.Repeat("a", 64)}, rt); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for cli feed, got %v", err)
	}
	if err := runWithRuntime(&out, []string{"road", "wss://relay.example.com", "u09tv"}, rt); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("expected ErrProductionOfflineMode for cli road, got %v", err)
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"privacy", "status"}, rt); err != nil {
		t.Fatalf("privacy status failed: %v", err)
	}
	wantPrefix := "profile=" + buildNetworkProfile + " direct_net=false blocked=7"
	if !strings.Contains(out.String(), wantPrefix) {
		t.Fatalf("unexpected privacy status: %s (want %q)", out.String(), wantPrefix)
	}
}

func TestFeatureBitmaskNoGNSSCollisionAndTimeSyncViaClockManager(t *testing.T) {
	if sensorFeatureHR != 1 || sensorFeatureSteps != 2 || sensorFeatureGNSS != 4 || sensorFeatureAutoBright != 8 {
		t.Fatalf("unexpected feature bits: hr=%d steps=%d gnss=%d autobright=%d",
			sensorFeatureHR, sensorFeatureSteps, sensorFeatureGNSS, sensorFeatureAutoBright)
	}
	if sensorFeatureGNSS == sensorFeatureAutoBright {
		t.Fatalf("GNSS and AutoBright feature bits must not collide")
	}

	rt := newOSRuntime(context.Background(), "")
	var setTo time.Time
	rt.clock.allowSysSet = true
	rt.clock.setSystemClk = func(tm time.Time) error {
		setTo = tm
		return nil
	}
	bridge := newOSWatchBridge(rt, true)

	wantUnix := uint64(time.Date(2026, 12, 8, 17, 30, 0, 0, time.UTC).Unix())
	tzMin := int16(60) // UTC+1
	payload := make([]byte, 10)
	binary.LittleEndian.PutUint64(payload[0:8], wantUnix)
	binary.LittleEndian.PutUint16(payload[8:10], uint16(tzMin))

	reply := dispatchControl(bridge, controlFrame{kind: msgTime, seq: 9, payload: payload})
	if reply.kind != msgAck {
		t.Fatalf("expected ACK for companion TIME_SYNC, got 0x%02x", reply.kind)
	}
	st := rt.clock.Status()
	if !st.Synced || st.Source != "companion" || st.TZOffsetMin != 60 {
		t.Fatalf("TIME_SYNC did not update ClockManager: %+v", st)
	}
	if setTo.Unix() != int64(wantUnix) {
		t.Fatalf("system clock set to %d want %d", setTo.Unix(), wantUnix)
	}
}

func TestOutboxConcurrentEnqueuePreservedAndFlushMutex(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.privacy.setTestAllowDirectNet(true)
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.signer = newNIP46Manager(rt.store)
	rt.outbox = newActionOutbox(rt)

	_, err := rt.store.UpdateConfig(func(c *OSConfig) error {
		c.RelayURL = "ws://127.0.0.1:1" // unreachable fast-fail
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an active Flush in flight while another goroutine enqueues + tries concurrent Flush.
	rt.outbox.mu.Lock()
	rt.outbox.flushing = true
	rt.outbox.mu.Unlock()

	// Pair dummy bunker URI with a valid secp256k1 pubkey so Flush reaches the flushing guard.
	bunkerPK := nostr.Generate().Public().Hex()
	if _, err := rt.signer.Pair("bunker://" + bunkerPK + "?relay=ws://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rt.outbox.Flush(context.Background()); !errors.Is(err, ErrOutboxFlushInProgress) {
		t.Fatalf("expected ErrOutboxFlushInProgress during concurrent flush, got %v", err)
	}

	rt.outbox.mu.Lock()
	rt.outbox.flushing = false
	rt.outbox.mu.Unlock()

	targetID := strings.Repeat("1", 64)
	targetAuthor := strings.Repeat("2", 64)
	if _, err := rt.outbox.Enqueue(PendingAction{Kind: "reaction", TargetEventID: targetID, TargetAuthorHex: targetAuthor, Content: "+"}); err != nil {
		t.Fatal(err)
	}

	// Run Flush (fails fast on closed port) concurrently with another Enqueue.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = rt.outbox.Enqueue(PendingAction{Kind: "road_vote", TargetEventID: strings.Repeat("3", 64), StillThere: true})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, _ = rt.outbox.Flush(ctx)
	wg.Wait()

	if got := len(rt.outbox.List()); got != 2 {
		t.Fatalf("expected both failed + concurrently enqueued actions preserved, got %d", got)
	}
}

func TestOfflineAlarmsTimerAndStopwatch(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.alarms = newAlarmManager(rt)

	// Set UTC+1 via companion clock sync so 07:30 local == 06:30 UTC.
	if err := rt.clock.ApplyCompanionTime(time.Date(2026, 12, 8, 6, 29, 0, 0, time.UTC), 60); err != nil {
		t.Fatal(err)
	}
	nowUTC := time.Date(2026, 12, 8, 6, 29, 0, 0, time.UTC)
	rt.alarms.now = func() time.Time { return nowUTC }

	alm, err := rt.alarms.AddAlarm("07:30", "Morning Run")
	if err != nil {
		t.Fatal(err)
	}

	// Reload from StateStore to verify atomic persistence.
	reloaded := newAlarmManager(rt)
	reloaded.now = func() time.Time { return nowUTC }
	if len(reloaded.ListAlarms()) != 1 || reloaded.ListAlarms()[0].ID != alm.ID {
		t.Fatalf("alarm did not persist: %+v", reloaded.ListAlarms())
	}

	// Start a 90s offline countdown timer + stopwatch.
	if _, err := reloaded.StartTimer(90*time.Second, "Espresso"); err != nil {
		t.Fatal(err)
	}
	reloaded.StopwatchStart()
	nowUTC = nowUTC.Add(60 * time.Second) // 06:30 UTC == 07:30 local!
	reloaded.StopwatchLap()

	fired := reloaded.Tick()
	if len(fired) != 1 || fired[0].Type != "alarm" {
		t.Fatalf("expected 1 alarm event at 07:30 local, got %+v", fired)
	}
	// Duplicate tick within same minute must NOT double-fire.
	if dup := reloaded.Tick(); len(dup) != 0 {
		t.Fatalf("alarm double-fired in same minute: %+v", dup)
	}

	// Advance +30s -> countdown timer completes!
	nowUTC = nowUTC.Add(30 * time.Second)
	fired = reloaded.Tick()
	if len(fired) != 1 || fired[0].Type != "timer" {
		t.Fatalf("expected timer completion event, got %+v", fired)
	}
	sw := reloaded.StopwatchStop()
	if sw.Elapsed != 90*time.Second || len(sw.Laps) != 1 || sw.Laps[0] != 60*time.Second {
		t.Fatalf("unexpected stopwatch state: %+v", sw)
	}

	// Verify CLI commands cleanly.
	var out bytes.Buffer
	rt.alarms = reloaded
	if err := runWithRuntime(&out, []string{"alarm", "list"}, rt); err != nil || !strings.Contains(out.String(), "Morning Run") {
		t.Fatalf("alarm list failed: err=%v out=%s", err, out.String())
	}
}
