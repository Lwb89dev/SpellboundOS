package main

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"
)

func newTestHistory(t *testing.T) *healthHistory {
	h := &healthHistory{}
	h.setPath(filepath.Join(t.TempDir(), "history.bin"))
	return h
}

func TestHealthHistoryStepsAndHeartRate(t *testing.T) {
	h := newTestHistory(t)
	base := time.Date(2026, 12, 13, 10, 2, 0, 0, time.UTC)
	h.addSteps(base, 40)
	h.addSteps(base.Add(5*time.Minute), 60)
	h.recordHeartRate(base.Add(6*time.Minute), 72)
	// The quarter hour ends: its 100 steps are written with its start.
	h.addSteps(base.Add(14*time.Minute), 7)
	h.flushSteps(base.Add(30*time.Minute), false)
	got, first, total := h.since(0, 10)
	if first != 0 || total != 3 || len(got) != 3 {
		t.Fatalf("records = %+v first=%d total=%d", got, first, total)
	}
	slot := uint32(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).Unix())
	if got[0].kind != healthKindHeartRate || got[0].value != 72 {
		t.Fatalf("first record %+v, want the heart rate", got[0])
	}
	if got[1] != (healthRecord{at: slot, kind: healthKindSteps, value: 100}) {
		t.Fatalf("steps record %+v", got[1])
	}
	if got[2] != (healthRecord{at: slot + 900, kind: healthKindSteps, value: 7}) {
		t.Fatalf("second steps record %+v", got[2])
	}
	// Asked by number, the older-stamped steps records are not lost.
	if rest, first, _ := h.since(1, 10); len(rest) != 2 || first != 1 {
		t.Fatalf("from record 1: %+v", rest)
	}
}

func TestHealthHistoryIgnoresUnsetClock(t *testing.T) {
	h := newTestHistory(t)
	h.recordHeartRate(time.Unix(1000, 0), 70)
	h.addSteps(time.Unix(2000, 0), 10)
	h.flushSteps(time.Unix(5000, 0), true)
	if got, _, total := h.since(0, 10); len(got) != 0 || total != 0 {
		t.Fatalf("records before the clock was set: %+v", got)
	}
}

func TestHealthQueryReplyFrame(t *testing.T) {
	old := healthLog
	defer func() { healthLog = old }()
	healthLog = newTestHistory(t)
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	for i := 0; i < healthBatchMax+3; i++ {
		healthLog.recordHeartRate(at.Add(time.Duration(i)*5*time.Minute), uint16(60+i))
	}
	reply := dispatchControl(linuxWatch{}, controlFrame{kind: msgHealthQuery, seq: 9, payload: make([]byte, 4)})
	if reply.kind != msgHealthRecords || reply.payload[0] != healthBatchMax || reply.payload[1] != 1 {
		t.Fatalf("reply kind=%#x head=%v", reply.kind, reply.payload[:2])
	}
	if len(reply.payload) != 10+healthBatchMax*healthRecordSize || len(reply.payload) > maxPayload {
		t.Fatalf("payload %d bytes", len(reply.payload))
	}
	if binary.LittleEndian.Uint32(reply.payload[2:]) != 0 || binary.LittleEndian.Uint32(reply.payload[6:]) != healthBatchMax+3 {
		t.Fatalf("numbers %v", reply.payload[2:10])
	}
	next := binary.LittleEndian.AppendUint32(nil, healthBatchMax)
	reply = dispatchControl(linuxWatch{}, controlFrame{kind: msgHealthQuery, seq: 10, payload: next})
	if reply.payload[0] != 3 || reply.payload[1] != 0 || binary.LittleEndian.Uint16(reply.payload[10+6:]) != uint16(60+healthBatchMax) {
		t.Fatalf("second reply %v", reply.payload[:18])
	}
	if bad := dispatchControl(linuxWatch{}, controlFrame{kind: msgHealthQuery, payload: []byte{1}}); bad.kind != msgNack {
		t.Fatalf("short query answered with %#x", bad.kind)
	}
}

func TestHealthHistoryTrimKeepsNumbers(t *testing.T) {
	h := newTestHistory(t)
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		h.recordHeartRate(at.Add(time.Duration(i)*time.Minute), uint16(60+i))
	}
	h.mu.Lock()
	h.trimLocked()
	h.mu.Unlock()
	got, first, total := h.since(0, 20)
	if len(got) != 5 || first != 5 || total != 10 || got[0].value != 65 {
		t.Fatalf("after trim: %+v first=%d total=%d", got, first, total)
	}
	h.recordHeartRate(at.Add(time.Hour), 90)
	if got, first, total := h.since(10, 20); len(got) != 1 || first != 10 || total != 11 || got[0].value != 90 {
		t.Fatalf("after trim and append: %+v first=%d total=%d", got, first, total)
	}
}
