package main

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// micScene is 16 kHz sound as the watch's microphone gives it: an offset that
// settles, room noise, the opening click, then whatever add puts on top.
func micScene(d time.Duration, room float64, add func(t float64) float64) []int16 {
	r := rand.New(rand.NewSource(1))
	s := make([]int16, int(d.Seconds()*voiceRate))
	for i := range s {
		t := float64(i) / voiceRate
		v := 900*math.Exp(-t/0.5) + r.NormFloat64()*room
		if t < 0.12 {
			v += 2000 * math.Exp(-t/0.03) * math.Sin(2*math.Pi*400*t)
		}
		s[i] = clamp16(v + add(t))
	}
	return s
}

// syllables is a voice of the given RMS between from and to: 250 ms of sound,
// 80 ms of pause.
func syllables(rms, from, to float64) func(float64) float64 {
	return func(t float64) float64 {
		if t < from || t >= to || math.Mod(t-from, 0.33) > 0.25 {
			return 0
		}
		return rms * math.Sqrt2 * math.Sin(2*math.Pi*220*t)
	}
}

// listen runs the scene as the dictation does; endedAt is 0 if it never ended.
func listen(scene []int16) (v *voiceActivity, endedAt float64) {
	v = newVoiceActivity()
	var hp highPass100
	for i := 0; i+voiceBlock <= len(scene); i += voiceBlock {
		b := append([]int16(nil), scene[i:i+voiceBlock]...)
		hp.process(b)
		if t := float64(i) / voiceRate; t >= voiceSettle.Seconds() {
			v.feed(b)
			if v.heard && v.silentFor >= voiceEndSilence {
				return v, t
			}
		}
	}
	return v, 0
}

func TestVoiceActivityIgnoresTheOpeningClick(t *testing.T) {
	if v, end := listen(micScene(7*time.Second, 45, func(float64) float64 { return 0 })); v.heard || end != 0 {
		t.Fatalf("a quiet room was taken for speech: %v, ended %.1f s", v, end)
	}
}

func TestVoiceActivityIgnoresKnocks(t *testing.T) {
	knock := func(t float64) float64 {
		if math.Mod(t, 1) < 0.04 {
			return 6000 * math.Sin(2*math.Pi*300*t)
		}
		return 0
	}
	if v, _ := listen(micScene(7*time.Second, 45, knock)); v.heard {
		t.Fatalf("knocks were taken for speech: %v", v)
	}
}

// A voice at arm's length (-43 dBFS) that starts late is heard, and the end
// comes after its silence.
func TestVoiceActivityHearsAQuietVoice(t *testing.T) {
	for _, rms := range []float64{230, 412, 3000} {
		v, end := listen(micScene(12*time.Second, 45, syllables(rms, 3, 7)))
		if !v.heard || end < 8.2 || end > 9 {
			t.Errorf("voice %.0f: %v, ended at %.2f s", rms, v, end)
		}
	}
	// Speaking at once, for long: not cut off in the middle.
	if v, end := listen(micScene(14*time.Second, 45, syllables(412, 0.2, 11))); !v.heard || end < 12 {
		t.Errorf("a long sentence: %v, ended at %.2f s", v, end)
	}
}

func TestVoiceGainLiftsWithoutClipping(t *testing.T) {
	var g voiceGain
	scene := micScene(4*time.Second, 5, syllables(300, 1, 4))
	var hp highPass100
	top := 0
	for i := 0; i+voiceBlock <= len(scene); i += voiceBlock {
		b := scene[i : i+voiceBlock]
		hp.process(b)
		g.process(b)
		if i > 2*voiceRate {
			for _, s := range b {
				top = max(top, int(math.Abs(float64(s))))
			}
		}
	}
	if top < 4000 || top > 13000 {
		t.Fatalf("peak after the gain %d", top)
	}
}
