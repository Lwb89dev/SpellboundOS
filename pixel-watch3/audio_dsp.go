package main

import (
	"encoding/binary"
	"math"
)

// Small DSP pieces for the voice paths: integer-ratio resampling between the
// 48 kHz audio backends and the 16 kHz (dictation) or 8 kHz (Bluetooth call)
// voice rates, and IMA ADPCM, which carries 16 kHz speech over BLE in 8 KB/s.

// lowPassFIR is a Blackman-windowed sinc with its cutoff at cutoff × Nyquist
// of the high rate, unity gain at DC.
func lowPassFIR(taps int, cutoff float64) []float64 {
	h := make([]float64, taps)
	mid := float64(taps-1) / 2
	sum := 0.0
	for i := range h {
		x := float64(i) - mid
		v := cutoff
		if x != 0 {
			v = math.Sin(math.Pi*cutoff*x) / (math.Pi * x)
		}
		w := 0.42 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(taps-1)) + 0.08*math.Cos(4*math.Pi*float64(i)/float64(taps-1))
		h[i] = v * w
		sum += h[i]
	}
	for i := range h {
		h[i] /= sum
	}
	return h
}

// decimator lowers the rate by an integer factor, keeping its history across
// calls so a stream cut into periods comes out as one.
type decimator struct {
	factor int
	h      []float64
	hist   []float64
	phase  int
}

func newDecimator(factor int) *decimator {
	return &decimator{factor: factor, h: lowPassFIR(16*factor+1, 0.9/float64(factor))}
}

func (d *decimator) process(in []int16, out []int16) []int16 {
	for _, s := range in {
		d.hist = append(d.hist, float64(s))
		if len(d.hist) > len(d.h) {
			d.hist = d.hist[1:]
		}
		d.phase++
		if d.phase < d.factor {
			continue
		}
		d.phase = 0
		acc := 0.0
		n := len(d.hist)
		for k := 0; k < n; k++ {
			acc += d.h[k] * d.hist[n-1-k]
		}
		out = append(out, clamp16(acc))
	}
	return out
}

// interpolator raises the rate by an integer factor (zero stuffing and the
// same low-pass, scaled by the factor).
type interpolator struct {
	factor int
	h      []float64
	hist   []float64
}

func newInterpolator(factor int) *interpolator {
	h := lowPassFIR(16*factor+1, 0.9/float64(factor))
	for i := range h {
		h[i] *= float64(factor)
	}
	return &interpolator{factor: factor, h: h, hist: make([]float64, (len(h)+factor-1)/factor)}
}

func (p *interpolator) process(in []int16, out []int16) []int16 {
	n := len(p.hist)
	for _, s := range in {
		copy(p.hist, p.hist[1:])
		p.hist[n-1] = float64(s)
		for phase := 0; phase < p.factor; phase++ {
			acc := 0.0
			for k := phase; k < len(p.h); k += p.factor {
				idx := n - 1 - k/p.factor
				if idx < 0 {
					break
				}
				acc += p.h[k] * p.hist[idx]
			}
			out = append(out, clamp16(acc))
		}
	}
	return out
}

func clamp16(v float64) int16 {
	v = math.Round(v)
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}

func pcmFromBytes(b []byte, out []int16) []int16 {
	for i := 0; i+1 < len(b); i += 2 {
		out = append(out, int16(binary.LittleEndian.Uint16(b[i:])))
	}
	return out
}

func pcmToBytes(s []int16, out []byte) []byte {
	for _, v := range s {
		out = binary.LittleEndian.AppendUint16(out, uint16(v))
	}
	return out
}

// scalePCM applies a gain in place (volume of a call).
func scalePCM(s []int16, gain float64) {
	for i, v := range s {
		s[i] = clamp16(float64(v) * gain)
	}
}

// IMA ADPCM (the classic DVI/IMA tables), 4 bits a sample, low nibble first.
var imaIndexTable = [16]int{-1, -1, -1, -1, 2, 4, 6, 8, -1, -1, -1, -1, 2, 4, 6, 8}

var imaStepTable = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31, 34, 37, 41, 45,
	50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130, 143, 157, 173, 190, 209, 230,
	253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658, 724, 796, 876, 963,
	1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327,
	3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487,
	12635, 13899, 15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767,
}

// imaState is the predictor a block starts from; every block carries it, so
// a lost block never corrupts the ones after it.
type imaState struct {
	pred  int
	index int
}

func (st *imaState) encodeSample(s int16) byte {
	step := imaStepTable[st.index]
	diff := int(s) - st.pred
	var code byte
	if diff < 0 {
		code = 8
		diff = -diff
	}
	delta := step >> 3
	if diff >= step {
		code |= 4
		diff -= step
		delta += step
	}
	step >>= 1
	if diff >= step {
		code |= 2
		diff -= step
		delta += step
	}
	step >>= 1
	if diff >= step {
		code |= 1
		delta += step
	}
	if code&8 != 0 {
		st.pred -= delta
	} else {
		st.pred += delta
	}
	st.pred = max(-32768, min(32767, st.pred))
	st.index = max(0, min(88, st.index+imaIndexTable[code]))
	return code
}

func (st *imaState) decodeNibble(code byte) int16 {
	step := imaStepTable[st.index]
	delta := step >> 3
	if code&4 != 0 {
		delta += step
	}
	if code&2 != 0 {
		delta += step >> 1
	}
	if code&1 != 0 {
		delta += step >> 2
	}
	if code&8 != 0 {
		st.pred -= delta
	} else {
		st.pred += delta
	}
	st.pred = max(-32768, min(32767, st.pred))
	st.index = max(0, min(88, st.index+imaIndexTable[code]))
	return int16(st.pred)
}

// encodeIMABlock writes a block: predictor (int16 LE), step index (1 byte),
// then the samples two to a byte. An odd last sample takes a whole byte.
func encodeIMABlock(st *imaState, samples []int16) []byte {
	out := binary.LittleEndian.AppendUint16(nil, uint16(int16(st.pred)))
	out = append(out, byte(st.index))
	for i := 0; i < len(samples); i += 2 {
		b := st.encodeSample(samples[i])
		if i+1 < len(samples) {
			b |= st.encodeSample(samples[i+1]) << 4
		}
		out = append(out, b)
	}
	return out
}

// decodeIMABlock is the inverse, for n samples (tests; the phone has its own).
func decodeIMABlock(block []byte, n int) []int16 {
	if len(block) < 3 {
		return nil
	}
	st := imaState{pred: int(int16(binary.LittleEndian.Uint16(block))), index: min(88, int(block[2]))}
	out := make([]int16, 0, n)
	for _, b := range block[3:] {
		if len(out) < n {
			out = append(out, st.decodeNibble(b&0x0F))
		}
		if len(out) < n {
			out = append(out, st.decodeNibble(b>>4))
		}
	}
	return out
}
