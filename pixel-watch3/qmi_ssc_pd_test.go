//go:build linux

package main

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestQMISSCProtobufEncodeDecode(t *testing.T) {
	suid := SNSSUID{Low: snsSuidLookupLow, High: snsSuidLookupHigh}
	pb := encodeSNSClientRequest(suid, snsSuidMsgIDReq, encodeSNSSUIDReq("accel", false))
	qmi := buildQMISNSClientReq(1, pb)
	flags, txn, msgID, tlvs, err := parseQMIMessage(qmi)
	if err != nil {
		t.Fatalf("parseQMIMessage failed: %v", err)
	}
	if flags != 0x00 || txn != 1 || msgID != qmiSnsClientReqV01 {
		t.Fatalf("unexpected QMI header: flags=%x txn=%d msg=%x", flags, txn, msgID)
	}
	raw := tlvs[0x01]
	if len(raw) != 2+len(pb) || int(binary.LittleEndian.Uint16(raw[0:2])) != len(pb) {
		t.Fatalf("expected 2-byte length prefix (%d), got len=%d", len(pb), len(raw))
	}

	// Build a synthetic SNS_SUID_EVENT indication and verify decode.
	accelSUID := SNSSUID{Low: 0x1122334455667788, High: 0x99aabbccddeeff00}
	var suidEv []byte
	suidEv = pbAppendBytes(suidEv, 1, []byte("accel"))
	suidEv = pbAppendBytes(suidEv, 2, encodeSNSSUID(accelSUID))

	var clientEv []byte
	clientEv = pbAppendFixed32(clientEv, 1, snsSuidMsgIDEvent)
	clientEv = pbAppendFixed64(clientEv, 2, 123456789)
	clientEv = pbAppendBytes(clientEv, 3, suidEv)

	var evMsg []byte
	evMsg = pbAppendBytes(evMsg, 1, encodeSNSSUID(suid))
	evMsg = pbAppendBytes(evMsg, 2, clientEv)

	gotSUID, evs := decodeSNSClientEventMsg(evMsg)
	if gotSUID != suid || len(evs) != 1 || evs[0].MsgID != snsSuidMsgIDEvent {
		t.Fatalf("unexpected decoded event msg: suid=%+v evs=%+v", gotSUID, evs)
	}
	dt, suids := decodeSNSSUIDEvent(evs[0].Payload)
	if dt != "accel" || len(suids) != 1 || suids[0] != accelSUID {
		t.Fatalf("unexpected SUID event: dt=%q suids=%+v", dt, suids)
	}

	// Build packed float32 SNS_STD_SENSOR_EVENT and verify decode + SensorManager ingest.
	var packed []byte
	for _, v := range []float32{0.12, -0.34, 9.81} {
		var tmp [4]byte
		binary.LittleEndian.PutUint32(tmp[:], math.Float32bits(v))
		packed = append(packed, tmp[:]...)
	}
	var stdEv []byte
	stdEv = pbAppendBytes(stdEv, 1, packed)
	stdEv = pbAppendVarintField(stdEv, 2, 3) // HIGH accuracy
	vals, st := decodeSNSStdSensorEvent(stdEv)
	if len(vals) != 3 || st != 3 || math.Abs(float64(vals[2])-9.81) > 1e-4 {
		t.Fatalf("unexpected std sensor event: vals=%v status=%d", vals, st)
	}

	sm := newSensorManager(nil, t.TempDir())
	sm.IngestSSCSample(SNSSensorSample{DataType: "accel", Values: vals, Status: st})
	sm.IngestSSCSample(SNSSensorSample{DataType: "heart_rate", Values: []float32{72.0}, Status: 3})
	sm.IngestSSCSample(SNSSensorSample{DataType: "step_counter", Values: []float32{420}, Status: 3})
	snap := sm.Snapshot()
	if !snap.Accel.Valid || math.Abs(snap.Accel.Z-9.81) > 1e-3 || snap.HeartRateBPM != 72 || snap.Steps != 420 {
		t.Fatalf("unexpected SensorManager snapshot after SSC ingest: %+v", snap)
	}
}

func TestPDMapperLoadAndEncodeResponse(t *testing.T) {
	dir := t.TempDir()
	sample := `{
		"sr_domain": {"soc": "msm", "domain": "adsp", "subdomain": "audio_pd", "qmi_instance_id": 74},
		"sr_service": [{"provider": "avs", "service": "audio", "service_data_valid": 0, "service_data": 0}]
	}`
	if err := os.WriteFile(filepath.Join(dir, "adspua.jsn"), []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}
	db := loadPDMapperDB(dir)
	domains := db.byService["avs/audio"]
	if len(domains) != 1 || domains[0].DomainName != "msm/adsp/audio_pd" || domains[0].InstanceID != 74 {
		t.Fatalf("unexpected pd-mapper domains: %+v", domains)
	}

	resp := encodeServregDomainListResp(5, domains)
	flags, txn, msgID, tlvs, err := parseQMIMessage(resp)
	if err != nil {
		t.Fatalf("parseQMIMessage failed: %v", err)
	}
	if flags != 0x02 || txn != 5 || msgID != qmiServregLocGetDomainListResp {
		t.Fatalf("unexpected pd-mapper resp header: flags=%x txn=%d msg=%x", flags, txn, msgID)
	}
	res, code, ok := parseQMILocResult(tlvs)
	if !ok || res != 0 || code != 0 {
		t.Fatalf("expected QMI success, got res=%d code=%d ok=%v", res, code, ok)
	}
	if binary.LittleEndian.Uint16(tlvs[0x10]) != 1 {
		t.Fatalf("expected total_domains=1, got %d", binary.LittleEndian.Uint16(tlvs[0x10]))
	}
}
