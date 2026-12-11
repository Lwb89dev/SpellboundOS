//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEventBusPubSubAndSlowConsumerDrop(t *testing.T) {
	bus := newEventBus(4, nil)
	allCh, unsubAll := bus.Subscribe("")
	defer unsubAll()
	notifCh, unsubNotif := bus.Subscribe("notification")
	defer unsubNotif()

	bus.Publish(OSEvent{Topic: "system", Type: "boot", Source: "init"})
	bus.Publish(OSEvent{Topic: "notification", Type: "zap", Source: "nostr", Payload: map[string]any{"sats": 1000}})

	select {
	case ev := <-notifCh:
		if ev.Type != "zap" {
			t.Fatalf("unexpected notification event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for notification event")
	}

	// Drain allCh has 2 events; now overflow a fresh unconsumed subscriber to verify non-blocking drops.
	slowCh, unsubSlow := bus.Subscribe("system")
	defer unsubSlow()
	_ = slowCh
	for i := 0; i < defaultSubBufSize+10; i++ {
		bus.Publish(OSEvent{Topic: "system", Type: "tick", Source: "test"})
	}
	if bus.Dropped() == 0 {
		t.Fatal("expected slow consumer to increment drop counter without blocking")
	}
	if len(bus.History(0)) != 4 {
		t.Fatalf("expected bounded history len 4, got %d", len(bus.History(0)))
	}
	// Drain initial 2 from allCh
	<-allCh
	<-allCh
}

func TestIPCServerAndCrossSubsystemNotificationFlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	psDir, blDir := makeFakeSysfsPower(t, "70", "Discharging", "0")
	rt := newOSRuntime(ctx, "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{states: []string{"mem"}}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.input = newInputManager(t.TempDir(), t.TempDir(), rt.power, rt.logs)
	rt.wireSubsystems()

	// Put power manager into PowerOff so we prove an IPC notification wakes it and renders OLED!
	base := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	rt.power.now = func() time.Time { return base.Add(10 * time.Second) }
	rt.power.lastActivity = base
	_ = rt.power.Step()
	if rt.power.Snapshot().State != PowerOff || !rt.display.Info().Blanked {
		t.Fatalf("expected PowerOff + blanked display, got state=%s blanked=%v",
			rt.power.Snapshot().State, rt.display.Info().Blanked)
	}

	sockPath := filepath.Join(t.TempDir(), "bus.sock")
	ipc := newIPCServer(sockPath, rt)
	done := make(chan error, 1)
	go func() { done <- ipc.Run(ctx) }()

	// Wait for socket to listen.
	var conn net.Conn
	var err error
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.Dial("unix", sockPath)
		if err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("failed to dial IPC socket: %v", err)
	}
	defer conn.Close()

	// Also open a second subscriber connection.
	subConn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("failed to dial subscriber: %v", err)
	}
	defer subConn.Close()
	subEnc := json.NewEncoder(subConn)
	subScan := bufio.NewScanner(subConn)
	if err := subEnc.Encode(IPCRequest{Cmd: "subscribe", Topic: "notification"}); err != nil {
		t.Fatal(err)
	}
	if !subScan.Scan() || !strings.Contains(subScan.Text(), `"subscribed"`) {
		t.Fatalf("expected subscribe ack, got %q", subScan.Text())
	}

	enc := json.NewEncoder(conn)
	scan := bufio.NewScanner(conn)

	// 1. Ping
	if err := enc.Encode(IPCRequest{Cmd: "ping"}); err != nil {
		t.Fatal(err)
	}
	if !scan.Scan() || !strings.Contains(scan.Text(), `"pong"`) {
		t.Fatalf("unexpected ping reply: %q", scan.Text())
	}

	// 2. Publish a Nostr zap notification over IPC -> wakes power, unblanks display, caches alert, renders OLED card!
	if err := enc.Encode(IPCRequest{
		Cmd: "publish",
		Event: &OSEvent{
			Topic:  "notification",
			Type:   "zap",
			Source: "nostr-reader",
			Payload: map[string]any{
				"author": "Outkast",
				"sats":   21000,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if !scan.Scan() || !strings.Contains(scan.Text(), `"ok":true`) {
		t.Fatalf("unexpected publish reply: %q", scan.Text())
	}

	// Subscriber receives the streamed event.
	if !subScan.Scan() {
		t.Fatal("subscriber did not receive published zap event")
	}
	var streamed OSEvent
	if err := json.Unmarshal(subScan.Bytes(), &streamed); err != nil {
		t.Fatal(err)
	}
	if streamed.Topic != "notification" || streamed.Type != "zap" {
		t.Fatalf("unexpected streamed event: %+v", streamed)
	}

	// Verify power woke up, display unblanked and drew a frame, and alert cached persistently!
	if rt.power.Snapshot().State != PowerActive {
		t.Fatalf("expected notification to wake watch to PowerActive, got %s", rt.power.Snapshot().State)
	}
	if rt.display.Info().Blanked || rt.display.Info().FramesDrawn == 0 {
		t.Fatalf("expected display unblanked with rendered card, got %+v", rt.display.Info())
	}
	alerts := rt.store.Alerts()
	if len(alerts) != 1 || alerts[0].BadgeText() != "ZAP 21000 SAT" {
		t.Fatalf("expected cached zap alert, got %+v", alerts)
	}

	// 3. CLI bus history & alerts
	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"bus", "alerts"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ZAP 21000 SAT") {
		t.Fatalf("expected ZAP 21000 SAT in bus alerts output:\n%s", out.String())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("IPC server returned error on shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("IPC server did not exit on context cancel")
	}
}
