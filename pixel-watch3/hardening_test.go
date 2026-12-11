//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func chunkPayload(transferID uint16, index, total uint16, data []byte) []byte {
	out := binary.LittleEndian.AppendUint16(nil, transferID)
	out = append(out, chunkKindMap)
	out = binary.LittleEndian.AppendUint16(out, index)
	out = binary.LittleEndian.AppendUint16(out, total)
	out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(data))
	return append(out, data...)
}

func signedTestEvent(t *testing.T) nostr.Event {
	t.Helper()
	ev := nostr.Event{Kind: 1, CreatedAt: nostr.Timestamp(time.Now().Unix()), Content: "x"}
	if err := ev.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestChunkReassemblerCapsConcurrentTransfers(t *testing.T) {
	r := newChunkReassembler()
	for id := uint16(1); id <= 1000; id++ {
		// Every transfer announces two chunks and sends only the first.
		if _, _, err := r.FeedChunk(chunkPayload(id, 0, 2, []byte{1, 2, 3})); err != nil {
			t.Fatalf("transfer %d: %v", id, err)
		}
	}
	if n := len(r.active); n > maxActiveTransfers {
		t.Fatalf("%d transfers held at once, limit is %d", n, maxActiveTransfers)
	}
	if _, ok := r.active[1]; ok {
		t.Fatal("the oldest transfer should have been evicted first")
	}
	if _, ok := r.active[1000]; !ok {
		t.Fatal("the newest transfer must survive")
	}
}

func TestChunkReassemblerStillCompletesATransferUnderTheCap(t *testing.T) {
	r := newChunkReassembler()
	payload := []byte("hello world, in two chunks")
	crcData := payload
	first := binary.LittleEndian.AppendUint16(nil, 7)
	first = append(first, chunkKindMap)
	first = binary.LittleEndian.AppendUint16(first, 0)
	first = binary.LittleEndian.AppendUint16(first, 2)
	first = binary.LittleEndian.AppendUint32(first, crc32.ChecksumIEEE(crcData))
	second := append([]byte(nil), first...)
	binary.LittleEndian.PutUint16(second[3:5], 1)
	if _, done, err := r.FeedChunk(append(first, payload[:10]...)); err != nil || done != nil {
		t.Fatalf("first chunk: done=%v err=%v", done, err)
	}
	_, done, err := r.FeedChunk(append(second, payload[10:]...))
	if err != nil || done == nil || string(done.Data) != string(payload) {
		t.Fatalf("transfer did not complete: %+v err=%v", done, err)
	}
}

func TestNotificationLimiterAllowsABurstThenThrottles(t *testing.T) {
	l := newNotificationLimiter()
	now := time.Unix(1_800_000_000, 0)
	passed := 0
	for range 500 {
		if ok, _ := l.allow(now); ok {
			passed++
		}
	}
	if passed != int(notificationBurst) {
		t.Fatalf("burst let %d through, want %d", passed, int(notificationBurst))
	}
	// One second of idle refills notificationPerSec tokens, no more.
	refilled := 0
	for range 10 {
		if ok, _ := l.allow(now.Add(time.Second)); ok {
			refilled++
		}
	}
	if refilled != int(notificationPerSec) {
		t.Fatalf("one idle second refilled %d tokens, want %d", refilled, int(notificationPerSec))
	}
	if ok, dropped := l.allow(now.Add(time.Second)); ok || dropped == 0 {
		t.Fatalf("an empty bucket must refuse (ok=%v dropped=%d)", ok, dropped)
	}
	// Idle time refills, but never past the burst size.
	later := now.Add(24 * time.Hour)
	passed = 0
	for range 500 {
		if ok, _ := l.allow(later); ok {
			passed++
		}
	}
	if passed != int(notificationBurst) {
		t.Fatalf("after a long idle %d passed, want %d", passed, int(notificationBurst))
	}
}

func TestBridgeDropsANotificationFloodButKeepsTheFirstOnes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := newOSRuntime(ctx, "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	bridge := newOSWatchBridge(rt, false)
	ch, unsub := rt.bus.Subscribe("notification")
	defer unsub()
	counted := make(chan int, 1)
	stop := make(chan struct{})
	go func() {
		n := 0
		for {
			select {
			case <-ch:
				n++
			case <-stop:
				counted <- n
				return
			}
		}
	}()

	for i := range 300 {
		n := CompanionNotification{ID: uint32(i), Category: "generic", Title: "t", Body: "b"}
		if err := bridge.postNotification(n); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	close(stop)
	got := <-counted
	if got < int(notificationBurst) || got > int(notificationBurst)+5 {
		t.Fatalf("%d of 300 flooded notifications reached the bus, want about %d", got, int(notificationBurst))
	}
}

func TestRelayDialIsRefusedOutsideLoopbackInProduction(t *testing.T) {
	if buildAllowsDirectNetwork() {
		t.Skip("devnet build")
	}
	for _, remote := range []string{"wss://relay.damus.io", "wss://1.2.3.4/x", "ws://example.com", "wss://[2001:db8::1]"} {
		if err := requireRelayAllowed(remote); !errors.Is(err, ErrProductionOfflineMode) {
			t.Fatalf("%s: err=%v, want the offline policy", remote, err)
		}
	}
	for _, local := range []string{"ws://127.0.0.1:7777", "ws://localhost:7777", "wss://[::1]:443"} {
		if err := requireRelayAllowed(local); err != nil {
			t.Fatalf("%s: loopback must stay allowed: %v", local, err)
		}
	}
	// The dial helpers themselves enforce it, whatever the caller checked.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := queryRelay(ctx, "wss://relay.damus.io"); err == nil {
		t.Fatal("queryRelay with no filters should fail")
	}
	if err := publishRelayEvent(ctx, "wss://relay.damus.io", signedTestEvent(t)); !errors.Is(err, ErrProductionOfflineMode) {
		t.Fatalf("publishRelayEvent reached for a remote relay: %v", err)
	}
}

func TestIPCSocketDirectoryIsPrivateAndConnectionsAreCapped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := newOSRuntime(ctx, "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)

	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "bus.sock")
	ipc := newIPCServer(sock, rt)
	go func() { _ = ipc.Run(ctx) }()

	var first net.Conn
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		c, err := net.Dial("unix", sock)
		if err == nil {
			first = c
			break
		}
	}
	if first == nil {
		t.Fatal("socket never came up")
	}
	defer first.Close()
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("socket directory mode = %v (err %v), want 0700", info.Mode().Perm(), err)
	}

	// Fill the remaining slots with idle clients, then one more.
	conns := []net.Conn{first}
	for len(conns) < maxIPCConns {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	time.Sleep(100 * time.Millisecond)
	extra, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	_ = extra.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := bufio.NewReader(extra).ReadByte(); err == nil || os.IsTimeout(err) {
		t.Fatalf("the connection over the limit was kept open (err=%v)", err)
	}
	// Freeing a slot lets a client in again.
	conns[0].Close()
	time.Sleep(100 * time.Millisecond)
	again, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	_, _ = again.Write([]byte("{\"cmd\":\"ping\"}\n"))
	_ = again.SetReadDeadline(time.Now().Add(2 * time.Second))
	line, err := bufio.NewReader(again).ReadString('\n')
	if err != nil || len(line) == 0 {
		t.Fatalf("no reply after a slot was freed: %q %v", line, err)
	}
}

func TestCompanionTimeRejectsFarFutureDates(t *testing.T) {
	c := newClockManager("", "", true, nil)
	c.setSystemClk = func(time.Time) error { return nil }
	if err := c.ApplyExternalTime(time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC), "test"); err == nil {
		t.Fatal("a date in 2101 was accepted")
	}
	if err := c.ApplyExternalTime(time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC), "test"); err == nil {
		t.Fatal("a date before 2025 was accepted")
	}
	if err := c.ApplyExternalTime(time.Date(2027, 6, 1, 12, 0, 0, 0, time.UTC), "test"); err != nil {
		t.Fatalf("a plausible date was refused: %v", err)
	}
}
