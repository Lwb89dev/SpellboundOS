package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

// Dictating a reply: the watch's microphone records, the phone turns speech
// into text (Android's recogniser, on the phone, preferring its offline
// model), and the text comes back to be checked and sent. The watch sends
// 16 kHz speech as IMA ADPCM in 20 ms blocks (about 8.5 KB/s over the
// encrypted BLE link) and stops by itself after a pause.
//
// Frames, watch → phone:
//
//	0x80 start  session u32, notification id u32, action u8, rate u16, codec u8 (1 = IMA ADPCM), lang (len u8 + UTF-8)
//	0x81 data   session u32, seq u16, samples u16, IMA block (predictor i16, index u8, nibbles)
//	0x82 end    session u32, reason u8 (0 = done speaking, 1 = cancelled)
//
// and phone → watch:
//
//	0x83 text   session u32, flags u8 (bit 0 final, bit 1 error), UTF-8 text (an error code when bit 1)
const (
	msgVoiceStart = 0x80
	msgVoiceData  = 0x81
	msgVoiceEnd   = 0x82
	msgVoiceText  = 0x83
	// msgCallsPair (phone to watch, empty): open the Bluetooth Classic
	// pairing window, so the app can bond for calls (bt_classic.go).
	msgCallsPair = 0x84

	voiceRate         = 16000
	voiceBlock        = voiceRate / 50 // 20 ms
	voiceCodecIMA     = 1
	voiceMaxListen    = 30 * time.Second
	voiceNoSpeech     = 8 * time.Second // nothing said at all: stop
	voiceEndSilence   = 1600 * time.Millisecond
	voiceAnswerWithin = 25 * time.Second // after the end, the final text (the phone takes about 5 s)
)

type dictPhase int

const (
	dictIdle dictPhase = iota
	dictPreparing
	dictListening
	dictWaiting // the phone is finishing the text
	dictDone    // Final holds the text to send
	dictFailed  // Err holds a reason key
)

// dictationView is what the dictation screen shows.
type dictationView struct {
	Phase   dictPhase
	Partial string
	Final   string
	Level   float64 // 0..1, the loudness of the last block
	Err     string  // ui string key
	NotifID uint32
	Action  int
	Started time.Time
}

type dictation struct {
	mu       sync.Mutex
	view     dictationView
	session  uint32
	stop     chan struct{} // closed: the speaker is done
	cancel   context.CancelFunc
	answer   *time.Timer
	onChange func()

	// openMic is the microphone; replaced in tests.
	openMic func(ctx context.Context) (io.ReadCloser, error)
	send    func(kind uint8, payload []byte) error
}

var voice = newDictation()

func newDictation() *dictation {
	return &dictation{openMic: func(ctx context.Context) (io.ReadCloser, error) {
		st, err := watchAudio.Open(ctx, "mic")
		if err != nil {
			return nil, err
		}
		return st, nil
	}}
}

func (d *dictation) View() dictationView {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.view
}

func (d *dictation) changed() {
	if f := d.onChange; f != nil {
		f()
	}
}

// Busy says whether a dictation is running (preparing, listening, waiting).
func (d *dictation) Busy() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.view.Phase >= dictPreparing && d.view.Phase <= dictWaiting
}

var errDictationBusy = errors.New("a dictation is running")

// Start records a reply to action of phone notification notifID.
func (d *dictation) Start(send func(kind uint8, payload []byte) error, notifID uint32, action int, lang string) error {
	if send == nil || notifID == 0 {
		return errPhoneAway
	}
	d.mu.Lock()
	if d.view.Phase >= dictPreparing && d.view.Phase <= dictWaiting {
		d.mu.Unlock()
		return errDictationBusy
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	d.session = binary.LittleEndian.Uint32(b[:]) | 1
	d.send = send
	d.stop = make(chan struct{})
	if d.cancel != nil {
		d.cancel() // the last dictation's microphone, if it is still closing
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.view = dictationView{Phase: dictPreparing, NotifID: notifID, Action: action, Started: time.Now()}
	session, stop := d.session, d.stop
	d.mu.Unlock()
	d.changed()
	go d.run(ctx, session, stop, notifID, action, voiceLang(lang))
	return nil
}

// voiceLang is the recogniser's language tag.
func voiceLang(lang string) string {
	if lang == "it" {
		return "it-IT"
	}
	return "en-US"
}

// Finish ends the listening (the speaker tapped Done).
func (d *dictation) Finish() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.view.Phase == dictListening || d.view.Phase == dictPreparing {
		d.stopListeningLocked()
	}
}

// Cancel drops the dictation and anything the phone was still writing.
func (d *dictation) Cancel() {
	d.mu.Lock()
	running := d.view.Phase >= dictPreparing && d.view.Phase <= dictWaiting
	session, send, cancel := d.session, d.send, d.cancel
	d.view = dictationView{}
	d.session = 0
	if d.answer != nil {
		d.answer.Stop()
	}
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if running && send != nil {
		_ = send(msgVoiceEnd, encodeVoiceEnd(session, 1))
	}
	d.changed()
}

func (d *dictation) fail(session uint32, key string) {
	d.mu.Lock()
	if d.session != session {
		d.mu.Unlock()
		return
	}
	d.view.Phase, d.view.Err = dictFailed, key
	if d.answer != nil {
		d.answer.Stop()
	}
	d.stopListeningLocked()
	d.mu.Unlock()
	d.changed()
}

func (d *dictation) current(session uint32) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.session == session
}

func (d *dictation) run(ctx context.Context, session uint32, stop chan struct{}, notifID uint32, action int, lang string) {
	openCtx, cancelOpen := context.WithTimeout(ctx, 40*time.Second)
	mic, err := d.openMic(openCtx)
	cancelOpen()
	if err != nil {
		if ctx.Err() == nil {
			d.fail(session, "dict.err.mic")
		}
		return
	}
	defer mic.Close()
	d.mu.Lock()
	send := d.send
	d.mu.Unlock()
	if err := send(msgVoiceStart, encodeVoiceStart(session, notifID, uint8(action), lang)); err != nil {
		d.fail(session, "notif.phone.away")
		return
	}
	d.mu.Lock()
	if d.session != session {
		d.mu.Unlock()
		return
	}
	d.view.Phase, d.view.Started = dictListening, time.Now()
	d.mu.Unlock()
	d.changed()

	dec := newDecimator(audioRate / voiceRate)
	raw := make([]byte, audioPeriod*2)
	var pcm []int16
	var block []int16
	var st imaState
	var seq uint16
	start := time.Now()
	vad := newVoiceActivity()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			goto done
		default:
		}
		if _, err := io.ReadFull(mic, raw); err != nil {
			if ctx.Err() != nil {
				return
			}
			d.fail(session, "dict.err.mic")
			return
		}
		pcm = pcmFromBytes(raw, pcm[:0])
		block = dec.process(pcm, block)
		for len(block) >= voiceBlock {
			chunk := block[:voiceBlock]
			level := vad.feed(chunk)
			payload := encodeVoiceData(session, seq, &st, chunk)
			seq++
			if err := send(msgVoiceData, payload); err != nil {
				d.fail(session, "notif.phone.away")
				return
			}
			block = append(block[:0], block[voiceBlock:]...)
			d.mu.Lock()
			if d.session == session {
				d.view.Level = level
			}
			d.mu.Unlock()
			d.changed()
		}
		elapsed := time.Since(start)
		if elapsed >= voiceMaxListen || (!vad.heard && elapsed >= voiceNoSpeech) ||
			(vad.heard && vad.silentFor >= voiceEndSilence) {
			goto done
		}
	}
done:
	_ = mic.Close()
	if err := send(msgVoiceEnd, encodeVoiceEnd(session, 0)); err != nil {
		d.fail(session, "notif.phone.away")
		return
	}
	d.mu.Lock()
	if d.session != session || d.view.Phase != dictListening {
		// Cancelled, or the phone already had the last word (done or failed).
		d.view.Level = 0
		d.mu.Unlock()
		return
	}
	d.view.Phase, d.view.Level = dictWaiting, 0
	d.answer = time.AfterFunc(voiceAnswerWithin, func() { d.fail(session, "dict.err.timeout") })
	d.mu.Unlock()
	d.changed()
}

// stopListeningLocked ends the microphone when the phone has the answer
// before the watch heard the end.
func (d *dictation) stopListeningLocked() {
	if d.stop == nil {
		return
	}
	select {
	case <-d.stop:
	default:
		close(d.stop)
	}
}

// OnText handles a 0x83 frame from the phone.
func (d *dictation) OnText(payload []byte) error {
	if len(payload) < 5 {
		return errors.New("short voice text")
	}
	session, flags := binary.LittleEndian.Uint32(payload), payload[4]
	text := strings.ToValidUTF8(string(payload[5:]), "")
	d.mu.Lock()
	if session == 0 || d.session != session {
		d.mu.Unlock()
		return nil // a late answer to a dictation that was cancelled
	}
	switch {
	case flags&2 != 0:
		d.view.Phase, d.view.Err = dictFailed, voiceErrorKey(text)
		if d.answer != nil {
			d.answer.Stop()
		}
		d.stopListeningLocked()
	case flags&1 != 0:
		if d.answer != nil {
			d.answer.Stop()
		}
		d.stopListeningLocked()
		if strings.TrimSpace(text) == "" {
			d.view.Phase, d.view.Err = dictFailed, "dict.err.nothing"
		} else {
			d.view.Phase, d.view.Final, d.view.Partial = dictDone, text, text
		}
	default:
		d.view.Partial = text
	}
	d.mu.Unlock()
	d.changed()
	return nil
}

// voiceErrorKey maps the phone's error code to a UI string.
func voiceErrorKey(code string) string {
	switch code {
	case "no-match", "speech-timeout":
		return "dict.err.nothing"
	case "permission":
		return "dict.err.permission"
	case "unavailable", "language":
		return "dict.err.recognizer"
	case "no-model":
		return "dict.err.model"
	case "busy":
		return "dict.err.busy"
	}
	return "dict.err.recognizer"
}

// Take returns the dictated text once done, and clears the dictation.
func (d *dictation) Take() (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.view.Phase != dictDone {
		return "", false
	}
	text := d.view.Final
	d.view = dictationView{}
	d.session = 0
	return text, true
}

func encodeVoiceStart(session, notifID uint32, action uint8, lang string) []byte {
	out := binary.LittleEndian.AppendUint32(nil, session)
	out = binary.LittleEndian.AppendUint32(out, notifID)
	out = append(out, action)
	out = binary.LittleEndian.AppendUint16(out, voiceRate)
	out = append(out, voiceCodecIMA)
	lang = truncateUTF8(lang, 32)
	out = append(out, byte(len(lang)))
	return append(out, lang...)
}

func encodeVoiceData(session uint32, seq uint16, st *imaState, samples []int16) []byte {
	out := binary.LittleEndian.AppendUint32(nil, session)
	out = binary.LittleEndian.AppendUint16(out, seq)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(samples)))
	return append(out, encodeIMABlock(st, samples)...)
}

func encodeVoiceEnd(session uint32, reason uint8) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, session), reason)
}

func encodeVoiceText(session uint32, flags uint8, text string) []byte {
	out := append(binary.LittleEndian.AppendUint32(nil, session), flags)
	return append(out, truncateUTF8(text, maxReplyBytes)...)
}

// voiceActivity follows the loudness of the blocks against the room's noise:
// speech is a block clearly above the noise floor.
type voiceActivity struct {
	floor     float64
	heard     bool
	silentFor time.Duration
}

func newVoiceActivity() *voiceActivity { return &voiceActivity{floor: 200} }

// feed takes one 20 ms block and returns its level for the meter (0..1).
func (v *voiceActivity) feed(block []int16) float64 {
	sum := 0.0
	for _, s := range block {
		sum += float64(s) * float64(s)
	}
	rms := math.Sqrt(sum / float64(max(1, len(block))))
	speech := rms > max(600, 3.5*v.floor)
	if speech {
		v.heard = true
		v.silentFor = 0
	} else {
		v.silentFor += 20 * time.Millisecond
		// The floor follows quiet blocks quickly down and slowly up.
		if rms < v.floor {
			v.floor = 0.8*v.floor + 0.2*rms
		} else {
			v.floor = 0.98*v.floor + 0.02*rms
		}
	}
	// -50 dBFS → 0, -10 dBFS → 1.
	db := 20 * math.Log10(max(rms, 1)/32768)
	return max(0, min(1, (db+50)/40))
}
