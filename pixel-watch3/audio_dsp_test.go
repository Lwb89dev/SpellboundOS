package main

import (
	"encoding/hex"
	"math"
	"testing"
)

func sine(n int, freq, rate, amp float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/rate))
	}
	return out
}

func snrDB(ref, got []int16) float64 {
	var sig, noise float64
	for i := range ref {
		d := float64(ref[i]) - float64(got[i])
		sig += float64(ref[i]) * float64(ref[i])
		noise += d * d
	}
	return 10 * math.Log10(sig/max(noise, 1e-9))
}

func TestIMARoundTrip(t *testing.T) {
	in := sine(3200, 440, 16000, 9000)
	var enc imaState
	var out []int16
	for i := 0; i < len(in); i += 320 {
		block := encodeIMABlock(&enc, in[i:i+320])
		if len(block) != 3+160 {
			t.Fatalf("block of %d bytes", len(block))
		}
		out = append(out, decodeIMABlock(block, 320)...)
	}
	if snr := snrDB(in, out); snr < 20 {
		t.Fatalf("ADPCM SNR %.1f dB", snr)
	}
}

// The phone decodes the same bytes to the same samples (SpellboundFitSelfTest
// pins this vector too).
func TestIMAVectorForPhone(t *testing.T) {
	in := []int16{0, 1200, 2400, 3000, 1000, -1500, -3200, -800, 50}
	var st imaState
	block := encodeIMABlock(&st, in)
	if got := hex.EncodeToString(block); got != imaPhoneVectorHex {
		t.Fatalf("block %s, want %s", got, imaPhoneVectorHex)
	}
	got := decodeIMABlock(block, len(in))
	for i, want := range imaPhoneVectorPCM {
		if got[i] != want {
			t.Fatalf("sample %d = %d, want %d (all %v)", i, got[i], want, got)
		}
	}
}

func TestDecimateKeepsVoiceDropsAlias(t *testing.T) {
	for _, tc := range []struct {
		freq float64
		pass bool
	}{{500, true}, {3000, true}, {12000, false}, {20000, false}} {
		d := newDecimator(3)
		in := sine(4800, tc.freq, 48000, 10000)
		out := d.process(in, nil)
		if len(out) != 1600 {
			t.Fatalf("%v Hz: %d samples", tc.freq, len(out))
		}
		var e float64
		for _, s := range out[200:] {
			e += float64(s) * float64(s)
		}
		rms := math.Sqrt(e / float64(len(out)-200))
		if tc.pass && rms < 0.6*10000/math.Sqrt2 {
			t.Errorf("%v Hz lost: rms %.0f", tc.freq, rms)
		}
		if !tc.pass && rms > 0.1*10000/math.Sqrt2 {
			t.Errorf("%v Hz aliased through: rms %.0f", tc.freq, rms)
		}
	}
}

func TestInterpolateKeepsLevel(t *testing.T) {
	p := newInterpolator(6)
	out := p.process(sine(800, 1000, 8000, 10000), nil)
	if len(out) != 4800 {
		t.Fatalf("%d samples", len(out))
	}
	var e float64
	for _, s := range out[600:] {
		e += float64(s) * float64(s)
	}
	rms := math.Sqrt(e / float64(len(out)-600))
	if want := 10000 / math.Sqrt2; rms < 0.8*want || rms > 1.2*want {
		t.Fatalf("rms %.0f, want about %.0f", rms, want)
	}
}

func TestPCMBytes(t *testing.T) {
	in := []int16{0, -1, 32767, -32768, 258}
	if got := pcmFromBytes(pcmToBytes(in, nil), nil); len(got) != len(in) {
		t.Fatal(got)
	} else {
		for i := range in {
			if got[i] != in[i] {
				t.Fatal(got)
			}
		}
	}
	s := []int16{20000, -20000}
	scalePCM(s, 2)
	if s[0] != 32767 || s[1] != -32768 {
		t.Fatal(s)
	}
}

const imaPhoneVectorHex = "0000007077f78f05"

var imaPhoneVectorPCM = []int16{0, 11, 41, 104, 240, -53, -684, -774, 130}
