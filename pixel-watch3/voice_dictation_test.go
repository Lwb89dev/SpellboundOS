package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"sync"
	"testing"
	"time"
)

// fakeMic plays 48 kHz PCM: silence, a voice-like tone, silence.
type fakeMic struct {
	pcm    []byte
	closed chan struct{}
	once   sync.Once
}

func newFakeMic(silence1, speech, silence2 time.Duration) *fakeMic {
	n := func(d time.Duration) int { return int(d.Seconds() * audioRate) }
	var s []int16
	s = append(s, make([]int16, n(silence1))...)
	for i := 0; i < n(speech); i++ {
		s = append(s, int16(8000*math.Sin(2*math.Pi*300*float64(i)/audioRate)))
	}
	s = append(s, make([]int16, n(silence2))...)
	return &fakeMic{pcm: pcmToBytes(s, nil), closed: make(chan struct{})}
}

func (m *fakeMic) Read(p []byte) (int, error) {
	select {
	case <-m.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	if len(m.pcm) == 0 {
		<-m.closed // a real microphone never ends by itself
		return 0, io.ErrClosedPipe
	}
	n := copy(p, m.pcm)
	m.pcm = m.pcm[n:]
	return n, nil
}

func (m *fakeMic) Close() error { m.once.Do(func() { close(m.closed) }); return nil }

type voiceLink struct {
	mu     sync.Mutex
	frames []struct {
		kind    uint8
		payload []byte
	}
	fail bool
}

func (l *voiceLink) send(kind uint8, payload []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail {
		return errors.New("phone away")
	}
	l.frames = append(l.frames, struct {
		kind    uint8
		payload []byte
	}{kind, append([]byte(nil), payload...)})
	return nil
}

func (l *voiceLink) kinds() (start, data, end int, last []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, f := range l.frames {
		switch f.kind {
		case msgVoiceStart:
			start++
		case msgVoiceData:
			data++
		case msgVoiceEnd:
			end++
			last = f.payload
		}
	}
	return
}

func newTestDictation(mic io.ReadCloser) *dictation {
	d := newDictation()
	d.openMic = func(context.Context) (io.ReadCloser, error) { return mic, nil }
	return d
}

func TestDictationStreamsUntilSilence(t *testing.T) {
	d := newTestDictation(newFakeMic(300*time.Millisecond, time.Second, 3*time.Second))
	link := &voiceLink{}
	if err := d.Start(link.send, 42, 1, "it"); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(link.send, 42, 1, "it"); !errors.Is(err, errDictationBusy) {
		t.Fatalf("second start: %v", err)
	}
	waitFor(t, "the end of speech", func() bool { return d.View().Phase == dictWaiting })
	start, data, end, last := link.kinds()
	if start != 1 || end != 1 || last[4] != 0 {
		t.Fatalf("start %d end %d last % x", start, end, last)
	}
	// 1 s + 1.6 s of silence = 130 blocks of 20 ms (the first 0.3 s is dropped).
	if data < 120 || data > 145 {
		t.Fatalf("%d data frames", data)
	}
	link.mu.Lock()
	first := link.frames[0].payload
	session := binary.LittleEndian.Uint32(first)
	if binary.LittleEndian.Uint32(first[4:]) != 42 || first[8] != 1 || binary.LittleEndian.Uint16(first[9:]) != 16000 ||
		first[11] != voiceCodecIMA || string(first[13:13+int(first[12])]) != "it-IT" {
		t.Fatalf("start % x", first)
	}
	for i, f := range link.frames[1 : len(link.frames)-1] {
		if binary.LittleEndian.Uint32(f.payload) != session || binary.LittleEndian.Uint16(f.payload[4:]) != uint16(i) ||
			binary.LittleEndian.Uint16(f.payload[6:]) != voiceBlock || len(f.payload) != 8+3+voiceBlock/2 {
			t.Fatalf("frame %d % x", i, f.payload[:8])
		}
	}
	link.mu.Unlock()

	// Words come, then the final text.
	if err := d.OnText(encodeVoiceText(session, 0, "Arrivo")); err != nil {
		t.Fatal(err)
	}
	if v := d.View(); v.Partial != "Arrivo" || v.Phase != dictWaiting {
		t.Fatalf("%+v", v)
	}
	_ = d.OnText(encodeVoiceText(session^2, 1, "someone else's")) // a stale session: ignored
	_ = d.OnText(encodeVoiceText(session, 1, "Arrivo tra cinque minuti"))
	text, ok := d.Take()
	if !ok || text != "Arrivo tra cinque minuti" {
		t.Fatalf("%q %v", text, ok)
	}
	if d.Busy() || d.View().Phase != dictIdle {
		t.Fatalf("%+v", d.View())
	}
}

func TestDictationPhoneFinishesFirst(t *testing.T) {
	mic := newFakeMic(0, 30*time.Second, 0) // talks on and on
	d := newTestDictation(mic)
	link := &voiceLink{}
	_ = d.Start(link.send, 7, 0, "en")
	waitFor(t, "listening", func() bool { _, data, _, _ := link.kinds(); return data > 5 })
	link.mu.Lock()
	session := binary.LittleEndian.Uint32(link.frames[0].payload)
	link.mu.Unlock()
	_ = d.OnText(encodeVoiceText(session, 1, "On my way"))
	waitFor(t, "the microphone closed", func() bool {
		select {
		case <-mic.closed:
			return true
		default:
			return false
		}
	})
	time.Sleep(20 * time.Millisecond)
	if v := d.View(); v.Phase != dictDone || v.Final != "On my way" {
		t.Fatalf("%+v", v)
	}
}

func TestDictationErrorsAndCancel(t *testing.T) {
	d := newTestDictation(newFakeMic(0, 0, 30*time.Second))
	link := &voiceLink{}
	_ = d.Start(link.send, 7, 0, "en")
	waitFor(t, "listening", func() bool { return d.View().Phase == dictListening })
	link.mu.Lock()
	session := binary.LittleEndian.Uint32(link.frames[0].payload)
	link.mu.Unlock()
	_ = d.OnText(encodeVoiceText(session, 2, "permission"))
	if v := d.View(); v.Phase != dictFailed || v.Err != "dict.err.permission" {
		t.Fatalf("%+v", v)
	}

	// Cancelled while listening: the phone hears reason 1.
	d2 := newTestDictation(newFakeMic(0, 0, 30*time.Second))
	link2 := &voiceLink{}
	_ = d2.Start(link2.send, 7, 0, "en")
	waitFor(t, "listening", func() bool { return d2.View().Phase == dictListening })
	d2.Cancel()
	_, _, end, last := link2.kinds()
	if end < 1 || last[4] != 1 || d2.Busy() {
		t.Fatalf("end %d last % x", end, last)
	}

	// No microphone.
	d3 := newDictation()
	d3.openMic = func(context.Context) (io.ReadCloser, error) { return nil, errAudioBusy }
	_ = d3.Start((&voiceLink{}).send, 7, 0, "en")
	waitFor(t, "failure", func() bool { return d3.View().Phase == dictFailed })
	if d3.View().Err != "dict.err.mic" {
		t.Fatalf("%+v", d3.View())
	}

	// No phone.
	if err := newDictation().Start(nil, 7, 0, "en"); !errors.Is(err, errPhoneAway) {
		t.Fatal(err)
	}
}

func TestVoiceErrorKeys(t *testing.T) {
	for code, want := range map[string]string{"no-match": "dict.err.nothing", "speech-timeout": "dict.err.nothing",
		"permission": "dict.err.permission", "language": "dict.err.recognizer", "busy": "dict.err.busy", "???": "dict.err.recognizer"} {
		if got := voiceErrorKey(code); got != want {
			t.Errorf("%s → %s, want %s", code, got, want)
		}
	}
}
