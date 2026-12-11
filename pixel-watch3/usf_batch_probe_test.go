//go:build linux

package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// usfTestField reads the vtable entry of slot and returns the offset of
// the field inside the table (0 if the slot is not set).
func usfTestField(t *testing.T, data []byte, slot int) int {
	t.Helper()
	tableAt := int(binary.LittleEndian.Uint32(data))
	vtAt := tableAt - int(int32(binary.LittleEndian.Uint32(data[tableAt:])))
	vtSize := int(binary.LittleEndian.Uint16(data[vtAt:]))
	if 4+slot*2+2 > vtSize {
		return 0
	}
	return int(binary.LittleEndian.Uint16(data[vtAt+4+slot*2:]))
}

func TestStartSamplingPayloadStock(t *testing.T) {
	data := usfStartSamplingPayload(1, 0x53424653)
	tableAt := int(binary.LittleEndian.Uint32(data))
	for slot, want := range map[int]int{0: 4, 1: 8, 10: 16, 15: 24} {
		if got := usfTestField(t, data, slot); got != want {
			t.Fatalf("slot %d at %d, want %d", slot, got, want)
		}
	}
	if got := usfTestField(t, data, 2); got != 0 {
		t.Fatalf("stock request sets slot 2 (%d)", got)
	}
	if len(data) != tableAt+32 {
		t.Fatalf("stock request is %d bytes, table at %d", len(data), tableAt)
	}
	if binary.LittleEndian.Uint32(data[tableAt+4:]) != 1 ||
		binary.LittleEndian.Uint64(data[tableAt+8:]) != uint64(time.Second) ||
		binary.LittleEndian.Uint64(data[tableAt+16:]) != 0x53424653 ||
		binary.LittleEndian.Uint32(data[tableAt+24:]) != 1 {
		t.Fatalf("stock fields changed: % x", data[tableAt:])
	}
}

func TestStartSamplingPayloadExtra(t *testing.T) {
	data := usfStartSamplingPayloadExtra(1, 0x53424653, 2, int64(20*time.Second))
	tableAt := int(binary.LittleEndian.Uint32(data))
	for slot, want := range map[int]int{0: 4, 1: 8, 2: 24, 10: 16, 15: 32} {
		if got := usfTestField(t, data, slot); got != want {
			t.Fatalf("slot %d at %d, want %d", slot, got, want)
		}
	}
	if len(data) != tableAt+40 {
		t.Fatalf("request is %d bytes, table at %d", len(data), tableAt)
	}
	if binary.LittleEndian.Uint64(data[tableAt+24:]) != uint64(20*time.Second) ||
		binary.LittleEndian.Uint32(data[tableAt+32:]) != 1 {
		t.Fatalf("extra fields wrong: % x", data[tableAt:])
	}
	// The 64-bit fields stay 8-byte aligned in the buffer.
	if (tableAt+8)%8 != 0 || (tableAt+24)%8 != 0 {
		t.Fatalf("misaligned table at %d", tableAt)
	}
}

func TestUSFBatchSlotOK(t *testing.T) {
	for _, slot := range []int{2, 3, 9, 11, 14, 16} {
		if !usfBatchSlotOK(slot) {
			t.Errorf("slot %d rejected", slot)
		}
	}
	for _, slot := range []int{-1, 0, 1, 10, 15, 17} {
		if usfBatchSlotOK(slot) {
			t.Errorf("slot %d accepted", slot)
		}
	}
}

func TestFrameStatsSummary(t *testing.T) {
	var f frameStats
	if got := f.summary(); got != "no frames" {
		t.Fatalf("empty: %q", got)
	}
	f.add(100*time.Millisecond, []uint64{1000, 1040})
	f.add(5100*time.Millisecond, []uint64{2000, 2040, 2080, 2120})
	got := f.summary()
	for _, want := range []string{"2 frames", "6 samples", "3.0 per frame", "at most 4", "median 5s", "max 5s", "span 1120"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary %q lacks %q", got, want)
		}
	}
}
