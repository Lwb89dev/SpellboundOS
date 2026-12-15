package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestPCMLevels(t *testing.T) {
	pcm := make([]byte, 4)
	binary.LittleEndian.PutUint16(pcm, uint16(16384))
	v := int16(-16384)
	binary.LittleEndian.PutUint16(pcm[2:], uint16(v))
	rms, peak := pcmLevels(pcm)
	if peak != 16384 || math.Abs(rms-0.5) > 1e-9 {
		t.Fatalf("rms=%v peak=%d", rms, peak)
	}
	if d := dbfs(0.5); math.Abs(d+6.02) > 0.01 {
		t.Fatalf("dbfs(0.5)=%v", d)
	}
	if r, p := pcmLevels(nil); r != 0 || p != 0 || dbfs(0) != -120 {
		t.Fatal("empty input")
	}
}

func TestAudioHelperLogKeepsTheLastLines(t *testing.T) {
	a := newAudioStack()
	for i := 0; i < audioHelperLogLines+5; i++ {
		a.noteHelperLine(string(rune('a' + i%26)))
	}
	got := a.HelperLog()
	if len(got) != audioHelperLogLines || got[0] != string(rune('a'+5%26)) {
		t.Fatalf("kept %d lines, first %q", len(got), got[0])
	}
}
