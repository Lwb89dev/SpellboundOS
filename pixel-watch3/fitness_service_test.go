//go:build linux

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStepTrackerCountsAcrossResubscribeRebootAndMidnight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "steps", "today.json")
	day := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	now := day
	local := func(time.Time) time.Time { return now }
	var published uint32
	tr := newStepTracker(path, local, func(n uint32) { published = n })

	tr.resetBaseline()
	for _, c := range []uint64{0, 10, 25} {
		tr.observe(c, now)
	}
	if published != 25 {
		t.Fatalf("published %d, want 25", published)
	}
	// A resubscription restarts the hub counter: the first value is a baseline.
	tr.resetBaseline()
	tr.observe(0, now)
	tr.observe(5, now)
	// A reset without a resubscription counts the new value as steps.
	tr.observe(3, now)
	// Implausible jumps are ignored.
	tr.observe(3+stepsMaxJump+1, now)
	if published != 33 {
		t.Fatalf("published %d, want 33", published)
	}
	tr.tick(now, true)

	// After a reboot the saved total is restored.
	reloaded := newStepTracker(path, local, func(n uint32) { published = n })
	if published != 33 {
		t.Fatalf("after reload published %d, want 33", published)
	}
	// Local midnight starts a new day.
	now = day.Add(4 * time.Hour)
	reloaded.tick(now, true)
	if published != 0 {
		t.Fatalf("after midnight published %d, want 0", published)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec stepsRecord
	if json.Unmarshal(raw, &rec) != nil || rec.Date != "2026-12-11" || rec.Steps != 0 {
		t.Fatalf("saved %s", raw)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

func TestStepTrackerKeepsDayWithoutClock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "today.json")
	if err := os.WriteFile(path, []byte(`{"date":"2026-12-10","steps":120}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var published uint32
	early := func(time.Time) time.Time { return time.Date(1972, 5, 29, 0, 0, 0, 0, time.UTC) }
	newStepTracker(path, early, func(n uint32) { published = n })
	if published != 120 {
		t.Fatalf("published %d, want 120 kept while the clock is unset", published)
	}
}

func TestUSFParseCompact(t *testing.T) {
	frame := make([]byte, 16+2*16)
	binary.LittleEndian.PutUint32(frame, 1)
	binary.LittleEndian.PutUint32(frame[4:], uint32(fitnessClient))
	binary.LittleEndian.PutUint32(frame[8:], 36)
	binary.LittleEndian.PutUint32(frame[12:], 30|2<<16|2<<26)
	binary.LittleEndian.PutUint64(frame[16+8:], 41)
	binary.LittleEndian.PutUint64(frame[32+8:], 42)
	id, kind, values, samples, ok := usfParseCompact(frame, uint32(fitnessClient))
	if !ok || id != 36 || kind != 30 || values != 2 || len(samples) != 2 ||
		binary.LittleEndian.Uint64(samples[1].body) != 42 {
		t.Fatalf("id=%d kind=%d values=%d n=%d ok=%v", id, kind, values, len(samples), ok)
	}
	if _, _, _, _, ok := usfParseCompact(frame, 7); ok {
		t.Fatal("accepted a frame for another client")
	}
	if _, _, _, _, ok := usfParseCompact(frame[:40], uint32(fitnessClient)); ok {
		t.Fatal("accepted a truncated frame")
	}
}

func TestUSFExclusiveMakesServiceYield(t *testing.T) {
	if usfSessionWaiters.Load() != 0 {
		t.Fatal("waiters not zero at start")
	}
	usfSessionMu.Lock() // the service holds the session
	got := make(chan struct{})
	go func() {
		release := usfAcquireExclusive()
		close(got)
		release()
	}()
	deadline := time.Now().Add(time.Second)
	for usfSessionWaiters.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if usfSessionWaiters.Load() != 1 {
		t.Fatal("diagnostic session not registered as waiting")
	}
	usfSessionMu.Unlock() // the service yields
	<-got
	for usfSessionWaiters.Load() != 0 && time.Now().Before(deadline.Add(time.Second)) {
		time.Sleep(time.Millisecond)
	}
	if usfSessionWaiters.Load() != 0 {
		t.Fatal("waiter count not released")
	}
}

func TestUSFReceiveReturnsQueuedSamplesFirst(t *testing.T) {
	u := &nanohubUSF{fd: -1, keepSamples: true, pending: [][]byte{{1}, {2}}}
	for _, want := range []byte{1, 2} {
		kind, p, err := u.receive(time.Now().Add(time.Second))
		if err != nil || kind != usfCompact || len(p) != 1 || p[0] != want {
			t.Fatalf("kind=%d p=%v err=%v", kind, p, err)
		}
	}
}

func TestUSFRequestDoesNotSpinOnQueuedSamples(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Skip(err)
	}
	defer syscall.Close(fds[0])
	defer syscall.Close(fds[1])
	if err := syscall.SetNonblock(fds[0], true); err != nil {
		t.Fatal(err)
	}
	u := &nanohubUSF{fd: fds[0], keepSamples: true, pending: [][]byte{{1}}}
	done := make(chan error, 1)
	go func() {
		_, err := u.request(usfStartSampling, 1, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("request without a reply succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request spun on the queued sample instead of timing out")
	}
	if len(u.pending) != 1 {
		t.Fatalf("queued sample lost: %d", len(u.pending))
	}
}

func TestReadBatteryInfoSeesCradleUSB(t *testing.T) {
	dir := t.TempDir()
	write := func(name, attr, v string) {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, attr), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Layout seen on the Pixel Watch 3 on its cradle: battery "Unknown",
	// charging shown only by the USB supply.
	write("battery", "type", "Battery")
	write("battery", "status", "Unknown")
	write("usb", "type", "USB")
	write("usb", "online", "1")
	if !readBatteryInfo(dir).ChargerOnline {
		t.Fatal("cradle USB not detected")
	}
	write("usb", "online", "0")
	if readBatteryInfo(dir).ChargerOnline {
		t.Fatal("charger reported without USB power")
	}
}

// usfSilentHub returns a USF transport whose peer never answers.
func usfSilentHub(t *testing.T) *nanohubUSF {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Skipf("socketpair: %v", err)
	}
	t.Cleanup(func() { syscall.Close(fds[0]); syscall.Close(fds[1]) })
	return &nanohubUSF{fd: fds[0]}
}

func TestRequestWithinGivesUpAfterTheWait(t *testing.T) {
	u := usfSilentHub(t)
	began := time.Now()
	_, err := u.requestWithin(usfStopSampling, 7, nil, 60*time.Millisecond)
	took := time.Since(began)
	if !errors.Is(err, syscall.ETIMEDOUT) {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if took < 60*time.Millisecond || took > time.Second {
		t.Fatalf("took %s, want about 60ms", took)
	}
}

// The hub ends a sampling without answering the stop request: stop must
// not hold the processor awake for the whole request timeout.
func TestFitnessStopDoesNotWaitForTheHub(t *testing.T) {
	s := &fitnessSession{u: usfSilentHub(t), active: map[uint32]usfFitnessSensor{9: {handle: 3, name: "ppg sensor"}}}
	took, err := s.stop(9)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if took > usfStopReplyWait+time.Second {
		t.Fatalf("stop took %s, want about %s", took, usfStopReplyWait)
	}
	if len(s.active) != 0 {
		t.Fatalf("sampling still active after stop: %v", s.active)
	}
	if took, err := s.stop(9); took != 0 || err != nil {
		t.Fatalf("second stop = %s, %v; want nothing to do", took, err)
	}
}
