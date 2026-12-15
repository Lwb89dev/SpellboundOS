//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestQRTRControlEncodeDecode(t *testing.T) {
	pkt := encodeQRTRCtrlLookup(qmiSvcLOC, 0)
	if len(pkt) != 20 {
		t.Fatalf("expected 20-byte QRTR ctrl packet, got %d", len(pkt))
	}
	if got := binary.LittleEndian.Uint32(pkt[0:4]); got != qrtrTypeNewLookup {
		t.Fatalf("expected NEW_LOOKUP (%d), got %d", qrtrTypeNewLookup, got)
	}
	if got := binary.LittleEndian.Uint32(pkt[4:8]); got != qmiSvcLOC {
		t.Fatalf("expected service %d, got %d", qmiSvcLOC, got)
	}

	// Valid NEW_SERVER packet.
	srv := make([]byte, 20)
	binary.LittleEndian.PutUint32(srv[0:4], qrtrTypeNewServer)
	binary.LittleEndian.PutUint32(srv[4:8], qmiSvcSNSClient)
	binary.LittleEndian.PutUint32(srv[8:12], 1)
	binary.LittleEndian.PutUint32(srv[12:16], 3)
	binary.LittleEndian.PutUint32(srv[16:20], 42)
	got, ok := decodeQRTRCtrlNewServer(srv)
	if !ok {
		t.Fatal("expected valid NEW_SERVER decode")
	}
	if got.Service != qmiSvcSNSClient || got.Node != 3 || got.Port != 42 || got.Name != "SNS_CLIENT(SSC)" {
		t.Fatalf("unexpected decoded QRTRService: %+v", got)
	}

	// End-of-lookup sentinel (all zero service/instance/node/port).
	sentinel := make([]byte, 20)
	binary.LittleEndian.PutUint32(sentinel[0:4], qrtrTypeNewServer)
	if _, ok := decodeQRTRCtrlNewServer(sentinel); ok {
		t.Fatal("expected end-of-lookup sentinel to return ok=false")
	}
}

func TestNanohubDataLinkFragmentLength(t *testing.T) {
	var r nanohubReassembly
	if data, err := r.consume([]byte{nanohubData, 'a', 'b'}); err != nil || !bytes.Equal(data, []byte("ab")) {
		t.Fatalf("single frame: %q, %v", data, err)
	}
	if data, err := r.consume([]byte{nanohubDataStart, 6, 0, 'a', 'b'}); err != nil || data != nil {
		t.Fatalf("first fragment: %q, %v", data, err)
	}
	if data, err := r.consume([]byte{nanohubData, 'c', 'd'}); err != nil || data != nil {
		t.Fatalf("intermediate fragment: %q, %v", data, err)
	}
	if data, err := r.consume([]byte{nanohubData, 'e', 'f'}); err != nil || !bytes.Equal(data, []byte("abcdef")) {
		t.Fatalf("complete message: %q, %v", data, err)
	}
	if _, err := r.consume([]byte{nanohubDataStart, 0xff, 0xff, 'a'}); err == nil {
		t.Fatal("oversized message accepted")
	}
}

func TestQMIMessageAndLocPositionParsing(t *testing.T) {
	statusBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(statusBuf, 0) // SUCCESS
	latBuf := make([]byte, 8)
	binary.LittleEndian.PutUint64(latBuf, math.Float64bits(45.464211))
	lonBuf := make([]byte, 8)
	binary.LittleEndian.PutUint64(lonBuf, math.Float64bits(9.191383))
	uncBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(uncBuf, math.Float32bits(4.5))
	altBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(altBuf, math.Float32bits(122.0))

	pkt := buildQMIMessage(0x04, 7, qmiLocEventPosReportInd, []qmiTLV{
		{Type: 0x01, Value: statusBuf},
		{Type: 0x10, Value: latBuf},
		{Type: 0x11, Value: lonBuf},
		{Type: 0x12, Value: uncBuf},
		{Type: 0x1A, Value: altBuf},
	})
	flags, txn, msgID, tlvs, err := parseQMIMessage(pkt)
	if err != nil {
		t.Fatalf("parseQMIMessage failed: %v", err)
	}
	if flags != 0x04 || txn != 7 || msgID != qmiLocEventPosReportInd {
		t.Fatalf("unexpected QMI header: flags=0x%02x txn=%d msg=0x%04x", flags, txn, msgID)
	}
	rep, ok := parseQMILocPositionInd(tlvs)
	if !ok || !rep.HasFix {
		t.Fatalf("expected valid GNSS fix, got %+v ok=%v", rep, ok)
	}
	if math.Abs(rep.Latitude-45.464211) > 1e-6 || math.Abs(rep.Longitude-9.191383) > 1e-6 {
		t.Fatalf("unexpected coords: lat=%f lon=%f", rep.Latitude, rep.Longitude)
	}
	if math.Abs(float64(rep.AltitudeM)-122.0) > 1e-3 || math.Abs(float64(rep.HorUncM)-4.5) > 1e-3 {
		t.Fatalf("unexpected alt/unc: %+v", rep)
	}

	// Non-zero session status (e.g. IN_PROGRESS = 1) must NOT claim HasFix.
	binary.LittleEndian.PutUint32(statusBuf, 1)
	tlvs[0x01] = statusBuf
	repInProg, _ := parseQMILocPositionInd(tlvs)
	if repInProg.HasFix {
		t.Fatal("in-progress GNSS status must not set HasFix=true")
	}
	delete(tlvs, 0x01)
	if rep, ok := parseQMILocPositionInd(tlvs); ok || rep.HasFix {
		t.Fatalf("position with missing status accepted: %+v", rep)
	}
}

// The ADSP reads the board identity once, at boot; modemsmem.ko writes it. The
// microphone does not open when the module loads later.
func TestADSPBaseModulesWriteBoardIdentity(t *testing.T) {
	smem, id := -1, -1
	for i, m := range stageH6ADSPBaseModules {
		switch m {
		case "smem.ko":
			smem = i
		case "modemsmem.ko":
			id = i
		}
	}
	if smem < 0 || id < smem {
		t.Fatalf("modemsmem.ko at %d, smem.ko at %d: it must be in the list, after smem.ko", id, smem)
	}
}
