package main

import (
	"context"
	"io"
	"testing"
	"time"
)

// Where a call's voice goes: the watch only for a call answered or moved here.
func TestCallVoicePolicy(t *testing.T) {
	m := newCallManager()
	m.warm = func() {}
	m.audio.open = func(context.Context) (io.ReadWriteCloser, error) { return newFakeAudioStream(), nil }
	var changes []callView
	m.onChange = func(v, _ callView) { changes = append(changes, v) }
	write := func(uint16, []byte) error { return nil }

	m.hfpConnected(true)
	if !m.HFPReady() {
		t.Fatal("not ready")
	}
	// Answered on the phone: the phone's voice link is refused.
	m.callState(hfpActive, "+39", "")
	if m.audioUp(0x0C, write) {
		t.Fatal("voice taken for a call answered on the phone")
	}
	if v := m.View(); v.Since.IsZero() || v.Audio {
		t.Fatalf("%+v", v)
	}
	// Moved here by the owner (no classic host in this test: the wish is kept).
	m.MoveAudio(true)
	if !m.audioUp(0x0C, write) || !m.View().Audio {
		t.Fatal("voice refused after moving it here")
	}
	m.SetMuted(true)
	m.StepVolume(+3)
	if v := m.View(); !v.Muted || v.Level != 13 {
		t.Fatalf("%+v", v)
	}
	m.StepVolume(+9)
	if m.View().Level != 15 {
		t.Fatal("volume over 15")
	}
	m.audioDown()
	// The call ends: everything resets, and the next call starts on the phone again.
	m.callState(hfpIdle, "", "")
	if v := m.View(); v.Muted || v.Pending || !v.Since.IsZero() || v.Number != "" {
		t.Fatalf("%+v", v)
	}
	m.callState(hfpActive, "+39", "")
	if m.audioUp(0x0C, write) {
		t.Fatal("the last call's wish leaked into this one")
	}
	// Losing Hands-Free clears the call.
	m.hfpConnected(false)
	if v := m.View(); v.HFP || v.State != hfpIdle {
		t.Fatalf("%+v", v)
	}
	if len(changes) == 0 {
		t.Fatal("no change reported")
	}
	if m.Answer() || m.Hangup() {
		t.Fatal("acted without a phone")
	}
}

func TestCallAudioAnswersEachPacket(t *testing.T) {
	a := newCallAudio()
	st := newFakeAudioStream()
	a.open = func(context.Context) (io.ReadWriteCloser, error) { return st, nil }
	var sent [][]byte
	a.start(7, func(h uint16, b []byte) error {
		if h != 7 {
			t.Errorf("handle %d", h)
		}
		sent = append(sent, b)
		return nil
	})
	waitFor(t, "speaker open", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.stream != nil })
	for i := 0; i < 5; i++ {
		a.onSCO(make([]byte, 60))
		time.Sleep(time.Millisecond)
	}
	if len(sent) != 5 || len(sent[0]) != 60 {
		t.Fatalf("%d packets back", len(sent))
	}
	a.stop()
	a.onSCO(make([]byte, 60)) // after the call: ignored
	if len(sent) != 5 {
		t.Fatal("answered after stop")
	}
	select {
	case <-st.done:
	default:
		t.Fatal("stream left open")
	}
}

// Bluetooth gives the number, the phone's notification the name: whichever
// comes first, the call shows the name.
func TestCallTakesTheNameFromTheNotification(t *testing.T) {
	m := newCallManager()
	m.warm = func() {}
	m.hfpConnected(true)
	m.noteCaller("Anna")
	m.callState(hfpIncoming, "+39 1", "")
	if v := m.View(); v.Name != "Anna" {
		t.Fatalf("notification first: %+v", v)
	}
	m.callState(hfpActive, "+39 1", "")
	if v := m.View(); v.Name != "Anna" {
		t.Fatalf("lost when answered: %+v", v)
	}
	m.callState(hfpIdle, "", "")
	m.callState(hfpIncoming, "+39 2", "")
	if v := m.View(); v.Name != "" {
		t.Fatalf("the last caller's name on a new call: %+v", v)
	}
	m.noteCaller("Bruno")
	if v := m.View(); v.Name != "Bruno" {
		t.Fatalf("notification second: %+v", v)
	}
}
