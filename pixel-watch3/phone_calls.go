package main

import (
	"sync"
	"sync/atomic"
	"time"
)

// callManager is what the watch knows about the phone's call through HFP,
// and where its voice goes. The voice comes to the watch only when the call
// was answered on the watch (or the owner moves it there); a call answered
// on the phone stays on the phone, so the watch closes the audio link the
// phone opens to it.

type callView struct {
	HFP     bool
	State   hfpCallState
	Number  string
	Name    string
	Since   time.Time // the call became active
	Audio   bool      // the voice is on the watch
	Muted   bool
	Level   int  // 0..15
	Pending bool // the voice was asked for and is coming
}

type callManager struct {
	mu        sync.Mutex
	v         callView
	wantAudio bool // answered on the watch, or moved here
	audio     *callAudio
	classic   atomic.Pointer[btClassic]
	onChange  func(v callView, prev callView)
	now       func() time.Time
	warm      func() // readies the audio domain while a call rings

	// The caller as the phone's call notification names it: the app looks the
	// number up in the contacts, Bluetooth mostly gives the bare number.
	caller   string
	callerAt time.Time
}

// callerNameFor is how long the name in a call notification stands for the
// call Bluetooth reports (the two come in either order).
const callerNameFor = 90 * time.Second

// noteCaller takes the name from the phone's notification of a ringing call.
func (m *callManager) noteCaller(name string) {
	m.mu.Lock()
	m.caller, m.callerAt = name, m.now()
	m.mu.Unlock()
	m.update(func(v *callView) {
		if v.State != hfpIdle && v.Name == "" {
			v.Name = name
		}
	})
}

var phoneCalls = newCallManager()

// answerAudioWait is how long the watch lets the phone bring the voice of a
// call answered here before asking for it.
var answerAudioWait = 3 * time.Second

func newCallManager() *callManager {
	return &callManager{audio: newCallAudio(), now: time.Now, v: callView{Level: 10}, warm: func() { watchAudio.Warm() }}
}

// callOnWatch says whether a call's voice is on the watch right now.
func callOnWatch() bool {
	phoneCalls.mu.Lock()
	defer phoneCalls.mu.Unlock()
	return phoneCalls.v.Audio
}

func (m *callManager) View() callView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.v
}

func (m *callManager) update(fn func(v *callView)) {
	m.mu.Lock()
	prev := m.v
	fn(&m.v)
	v, cb := m.v, m.onChange
	m.mu.Unlock()
	if cb != nil && v != prev {
		cb(v, prev)
	}
}

func (m *callManager) hfpConnected(on bool) {
	m.update(func(v *callView) {
		v.HFP = on
		if !on {
			v.State, v.Number, v.Name, v.Since = hfpIdle, "", "", time.Time{}
		}
	})
	if !on {
		m.mu.Lock()
		m.wantAudio = false
		m.mu.Unlock()
	}
}

// HFPReady says whether calls can be answered with the watch's own voice.
func (m *callManager) HFPReady() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.v.HFP
}

func (m *callManager) callState(st hfpCallState, number, name string) {
	if st == hfpIncoming && m.warm != nil {
		m.warm() // ready by the time it is answered
	}
	var drop bool
	m.update(func(v *callView) {
		if st == hfpActive && v.State != hfpActive {
			v.Since = m.now()
		}
		if st == hfpIdle {
			v.Since = time.Time{}
			v.Muted, v.Pending = false, false
		}
		// The name stays with the call once known; a new call takes it from a
		// notification that came just before.
		if name == "" && st != hfpIdle {
			if v.State != hfpIdle && v.Number == number {
				name = v.Name
			} else if at := m.now().Sub(m.callerAt); m.caller != "" && at >= 0 && at < callerNameFor {
				name = m.caller
			}
		}
		if st == hfpIdle {
			m.caller = ""
		}
		v.State, v.Number, v.Name = st, number, name
	})
	m.mu.Lock()
	if st == hfpIdle {
		m.wantAudio = false
	}
	drop = st == hfpActive && !m.wantAudio && m.v.Audio
	m.mu.Unlock()
	if c := m.classic.Load(); drop && c != nil {
		c.DropAudio() // answered on the phone: the voice stays there
	}
}

func (m *callManager) setVolume(level int) {
	m.audio.setLevel(level)
	m.update(func(v *callView) { v.Level = max(0, min(15, level)) })
}

// audioUp is the phone opening the voice link; false refuses it.
func (m *callManager) audioUp(handle uint16, write func(uint16, []byte) error) bool {
	m.mu.Lock()
	want := m.wantAudio && m.v.State != hfpIdle
	m.mu.Unlock()
	if !want {
		return false
	}
	m.audio.start(handle, write)
	m.update(func(v *callView) { v.Audio, v.Pending = true, false })
	return true
}

func (m *callManager) audioDown() {
	m.audio.stop()
	m.update(func(v *callView) { v.Audio, v.Pending = false, false })
}

// Answer takes the ringing call on the watch.
func (m *callManager) Answer() bool {
	m.mu.Lock()
	m.wantAudio = true
	m.mu.Unlock()
	c := m.classic.Load()
	ok := c != nil && c.HFP(func(h *hfpClient) { h.Answer() })
	if ok {
		m.update(func(v *callView) { v.Pending = true })
		// Some phones wait for the watch to ask for the voice.
		time.AfterFunc(answerAudioWait, func() {
			if v := m.View(); v.State == hfpActive && !v.Audio && m.wants() {
				c.ConnectAudio()
			}
		})
	}
	return ok
}

func (m *callManager) wants() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.wantAudio
}

// Hangup declines a ringing call or ends the active one.
func (m *callManager) Hangup() bool {
	c := m.classic.Load()
	return c != nil && c.HFP(func(h *hfpClient) { h.Hangup() })
}

// MoveAudio puts the voice on the watch (true) or back on the phone.
func (m *callManager) MoveAudio(toWatch bool) {
	m.mu.Lock()
	m.wantAudio = toWatch
	m.mu.Unlock()
	c := m.classic.Load()
	if c == nil {
		return
	}
	if toWatch {
		m.update(func(v *callView) { v.Pending = true })
		c.ConnectAudio()
	} else {
		m.update(func(v *callView) { v.Pending = false })
		c.DropAudio()
	}
}

func (m *callManager) SetMuted(muted bool) {
	m.audio.setMuted(muted)
	m.update(func(v *callView) { v.Muted = muted })
}

// StepVolume changes the speaker level and tells the phone.
func (m *callManager) StepVolume(delta int) {
	v := m.View()
	level := max(0, min(15, v.Level+delta))
	m.setVolume(level)
	if c := m.classic.Load(); c != nil {
		c.HFP(func(h *hfpClient) { h.Volume(level) })
	}
}
