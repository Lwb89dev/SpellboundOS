package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Health history: what the phone's Biostats screen draws. The watch keeps
// one fixed-size record per accepted heart-rate window and one per quarter
// hour with steps, and the phone fetches the records it has not seen yet
// (msgHealthQuery), by record number: a steps record carries the start of
// its quarter hour, so the times in the file are not in order. The phone keeps its copy encrypted; on the watch the
// file sits on userdata next to the step total, like the rest of the
// fitness data (see the debt register for data at rest on the watch).
const (
	healthKindHeartRate = 1 // value: bpm
	healthKindSteps     = 2 // value: steps in the quarter hour that starts at the record's time

	healthRecordSize = 8 // u32 unix seconds, u8 kind, u8 reserved, u16 value
	healthStepsSlot  = 15 * time.Minute
	// healthHistoryMax bounds the file (about 3 KB a day: well over a year);
	// past it the older half is dropped.
	healthHistoryMax = 2 << 20

	msgHealthQuery   = 0x54
	msgHealthRecords = 0x55
	// healthBatchMax records fit one reply (10 + 30*8 = 250 <= maxPayload).
	healthBatchMax = 30
)

type healthRecord struct {
	at    uint32
	kind  byte
	value uint16
}

func (r healthRecord) encode() []byte {
	out := binary.LittleEndian.AppendUint32(nil, r.at)
	out = append(out, r.kind, 0)
	return binary.LittleEndian.AppendUint16(out, r.value)
}

type healthHistory struct {
	mu   sync.Mutex
	path string
	// Steps of the current quarter hour, written when the slot ends.
	slot      int64
	slotSteps uint32
}

// healthLog is the running history; its path is set once userdata is mounted.
var healthLog = &healthHistory{}

func (h *healthHistory) setPath(path string) {
	h.mu.Lock()
	h.path = path
	h.mu.Unlock()
}

// plausibleClock keeps records out of the file before the clock was set.
func plausibleClock(t time.Time) bool { return t.Year() >= 2025 }

func (h *healthHistory) appendLocked(r healthRecord) error {
	if h.path == "" {
		return errors.New("no history file")
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	if info, err := os.Stat(h.path); err == nil && info.Size() >= healthHistoryMax {
		h.trimLocked()
	}
	f, err := os.OpenFile(h.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(r.encode()); err != nil {
		return err
	}
	return f.Sync()
}

// trimLocked keeps the newer half of the file.
func (h *healthHistory) trimLocked() {
	raw, err := os.ReadFile(h.path)
	if err != nil {
		return
	}
	keep := len(raw) / 2 / healthRecordSize * healthRecordSize
	dropped := uint32((len(raw) - keep) / healthRecordSize)
	tail := raw[len(raw)-keep:]
	// The number of the first record moves on first, so a crash between
	// the two writes can only skip records, never number two alike.
	if writeHealthBase(h.path, readHealthBase(h.path)+dropped) != nil {
		return
	}
	tmp := h.path + ".tmp"
	if os.WriteFile(tmp, tail, 0o600) == nil {
		_ = os.Rename(tmp, h.path)
	}
}

// The number of the file's first record, kept next to it (0 if absent).
func readHealthBase(path string) uint32 {
	raw, err := os.ReadFile(path + ".base")
	if err != nil || len(raw) != 4 {
		return 0
	}
	return binary.LittleEndian.Uint32(raw)
}

func writeHealthBase(path string, base uint32) error {
	tmp := path + ".base.tmp"
	if err := os.WriteFile(tmp, binary.LittleEndian.AppendUint32(nil, base), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path+".base")
}

func (h *healthHistory) recordHeartRate(now time.Time, bpm uint16) {
	if !plausibleClock(now) || bpm == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_ = h.appendLocked(healthRecord{at: uint32(now.Unix()), kind: healthKindHeartRate, value: bpm})
}

func stepsSlot(now time.Time) int64 {
	slot := int64(healthStepsSlot / time.Second)
	return now.Unix() / slot * slot
}

// addSteps counts steps into the current quarter hour.
func (h *healthHistory) addSteps(now time.Time, delta uint32) {
	if !plausibleClock(now) || delta == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	slot := stepsSlot(now)
	if h.slot != slot {
		h.flushLocked()
		h.slot = slot
	}
	h.slotSteps += delta
}

// flushSteps writes the last quarter hour once it is over, or now when
// force is set (shutdown).
func (h *healthHistory) flushSteps(now time.Time, force bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if force || (h.slot != 0 && stepsSlot(now) != h.slot) {
		h.flushLocked()
	}
}

func (h *healthHistory) flushLocked() {
	if h.slotSteps > 0 && h.slot > 0 {
		v := h.slotSteps
		if v > 0xFFFF {
			v = 0xFFFF
		}
		_ = h.appendLocked(healthRecord{at: uint32(h.slot), kind: healthKindSteps, value: uint16(v)})
	}
	h.slotSteps = 0
}

// since returns at most max records from number next on, the number of
// the first one returned and the number the next record will get. A next
// below the oldest kept record starts at the oldest.
func (h *healthHistory) since(next uint32, max int) (out []healthRecord, first, total uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.path == "" {
		return nil, 0, 0
	}
	base := readHealthBase(h.path)
	raw, _ := os.ReadFile(h.path)
	count := uint32(len(raw) / healthRecordSize)
	total = base + count
	if next < base {
		next = base
	}
	first = next
	for i := next - base; i < count && len(out) < max; i++ {
		off := int(i) * healthRecordSize
		out = append(out, healthRecord{
			at:    binary.LittleEndian.Uint32(raw[off:]),
			kind:  raw[off+4],
			value: binary.LittleEndian.Uint16(raw[off+6:]),
		})
	}
	return out, first, total
}

// healthQueryReply answers msgHealthQuery. In: u32 number of the next
// record wanted. Out: u8 count, u8 flags (bit 0: more records follow), u32
// number of the first record returned, u32 number the next record will get
// (lower than the phone's cursor after the watch lost its file), records.
func healthQueryReply(payload []byte) ([]byte, bool) {
	if len(payload) != 4 {
		return nil, false
	}
	records, first, total := healthLog.since(binary.LittleEndian.Uint32(payload), healthBatchMax)
	out := []byte{byte(len(records)), 0}
	if first+uint32(len(records)) < total {
		out[1] = 1
	}
	out = binary.LittleEndian.AppendUint32(out, first)
	out = binary.LittleEndian.AppendUint32(out, total)
	for _, r := range records {
		out = append(out, r.encode()...)
	}
	return out, true
}
