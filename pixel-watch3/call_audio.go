package main

import (
	"context"
	"io"
	"sync"
	"time"
)

// The voice of a call on the watch: SCO packets from the phone (16-bit PCM
// at 8 kHz, the controller decodes CVSD) go up to 48 kHz and out of the
// speaker; the microphone comes down to 8 kHz and goes back one packet for
// each packet received, so the two directions keep the same pace.

const (
	scoRate        = 8000
	scoUpFactor    = audioRate / scoRate
	micQueueMax    = scoRate * 120 / 1000 // 120 ms: more is dropped (latency)
	micQueueTarget = scoRate * 40 / 1000
)

type callAudio struct {
	mu       sync.Mutex
	handle   uint16
	writeSCO func(handle uint16, data []byte) error
	stream   io.ReadWriteCloser
	up       *interpolator
	mic      []int16 // 8 kHz, waiting to be sent
	gain     float64
	muted    bool
	speaker  chan []byte
	cancel   context.CancelFunc
	open     func(ctx context.Context) (io.ReadWriteCloser, error)
	packets  int
}

func newCallAudio() *callAudio {
	return &callAudio{gain: 1, open: func(ctx context.Context) (io.ReadWriteCloser, error) {
		st, err := watchAudio.Open(ctx, "call")
		if err != nil {
			return nil, err
		}
		return st, nil
	}}
}

// start begins a call's audio on SCO handle; the speaker and microphone
// open in the background (about a second once the audio domain is warm).
func (a *callAudio) start(handle uint16, write func(uint16, []byte) error) {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.handle, a.writeSCO, a.cancel = handle, write, cancel
	a.up = newInterpolator(scoUpFactor)
	a.mic = a.mic[:0]
	a.speaker = make(chan []byte, 64)
	a.packets = 0
	speaker := a.speaker
	a.mu.Unlock()
	go a.run(ctx, speaker)
}

func (a *callAudio) run(ctx context.Context, speaker chan []byte) {
	openCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	st, err := a.open(openCtx)
	cancel()
	if err != nil {
		return // the call goes on in silence on the watch: the screen offers the phone
	}
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		_ = st.Close()
		return
	}
	a.stream = st
	a.mu.Unlock()
	go func() {
		// Speaker: whatever the SCO side queued.
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-speaker:
				if _, err := st.Write(b); err != nil {
					return
				}
			}
		}
	}()
	dec := newDecimator(scoUpFactor)
	raw := make([]byte, audioPeriod*2)
	var pcm, out []int16
	for ctx.Err() == nil {
		if _, err := io.ReadFull(st, raw); err != nil {
			return
		}
		pcm = pcmFromBytes(raw, pcm[:0])
		out = dec.process(pcm, out[:0])
		a.mu.Lock()
		a.mic = append(a.mic, out...)
		if len(a.mic) > micQueueMax {
			a.mic = append(a.mic[:0], a.mic[len(a.mic)-micQueueTarget:]...)
		}
		a.mu.Unlock()
	}
}

// onSCO takes one voice packet from the phone and answers with one of the
// same length from the microphone. It runs on the HCI reader: it never blocks.
func (a *callAudio) onSCO(data []byte) {
	a.mu.Lock()
	if a.writeSCO == nil {
		a.mu.Unlock()
		return
	}
	n := len(data) / 2
	reply := make([]int16, n)
	if !a.muted && len(a.mic) >= n {
		copy(reply, a.mic[:n])
		a.mic = a.mic[n:]
	}
	var play []byte
	if a.stream != nil && a.up != nil {
		pcm := pcmFromBytes(data, make([]int16, 0, n))
		up := a.up.process(pcm, make([]int16, 0, n*scoUpFactor))
		scalePCM(up, a.gain)
		play = pcmToBytes(up, nil)
	}
	speaker, handle, write := a.speaker, a.handle, a.writeSCO
	a.packets++
	a.mu.Unlock()
	if play != nil {
		select {
		case speaker <- play:
		default: // the speaker is behind: drop rather than build up delay
		}
	}
	_ = write(handle, pcmToBytes(reply, nil))
}

// stop ends the call audio.
func (a *callAudio) stop() {
	a.mu.Lock()
	cancel, st := a.cancel, a.stream
	a.cancel, a.stream, a.writeSCO = nil, nil, nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if st != nil {
		_ = st.Close()
	}
}

func (a *callAudio) setMuted(m bool) {
	a.mu.Lock()
	a.muted = m
	a.mu.Unlock()
}

// setLevel maps the HFP speaker gain (0..15) to a gain on the PCM.
func (a *callAudio) setLevel(level int) {
	a.mu.Lock()
	a.gain = float64(max(0, min(15, level))) / 15 * 1.6
	a.mu.Unlock()
}
