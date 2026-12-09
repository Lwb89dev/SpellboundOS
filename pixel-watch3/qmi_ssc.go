//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"syscall"
	"time"
)

// Pure-Go Qualcomm ADSP SSC Sensor Client over Linux AF_QIPCRTR (QMI_SNS_CLIENT_SVC = 400).
//
// Implements Qualcomm's open sns_client_api_v01 QMI wrapper and sns_client.proto /
// sns_suid.proto / sns_std_sensor.proto protobuf wire encoding with zero CGo or external deps.

const (
	qmiSnsClientReqV01            = uint16(0x0020)
	qmiSnsClientRespV01           = uint16(0x0020)
	qmiSnsClientReportIndV01      = uint16(0x0021)
	qmiSnsClientJumboReportIndV01 = uint16(0x0022)

	snsSuidLookupLow  = uint64(0xabababababababab)
	snsSuidLookupHigh = uint64(0xabababababababab)

	snsSuidMsgIDReq        = uint32(512)
	snsStdSensorMsgIDCfg   = uint32(513)
	snsSuidMsgIDEvent      = uint32(768)
	snsStdSensorMsgIDEvent = uint32(1025)
	snsStdMsgIDErrorEvent  = uint32(128)
)

// SNSSUID identifies a single sensor driver instance on Qualcomm SSC/ADSP.
type SNSSUID struct {
	Low  uint64 `json:"low"`
	High uint64 `json:"high"`
}

func (s SNSSUID) String() string {
	return fmt.Sprintf("%016x:%016x", s.High, s.Low)
}

// SNSSensorSample holds one decoded real hardware sample from ADSP SSC.
type SNSSensorSample struct {
	DataType  string    `json:"data_type"`
	SUID      SNSSUID   `json:"suid"`
	Timestamp uint64    `json:"timestamp"`
	Values    []float32 `json:"values"`
	Status    uint32    `json:"status"`
}

// Minimal protobuf wire encoder/decoder helpers (proto2/proto3 wire format).

func pbAppendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbAppendTag(b []byte, fieldNum uint32, wireType uint8) []byte {
	return pbAppendVarint(b, uint64(fieldNum<<3)|uint64(wireType))
}

func pbAppendBytes(b []byte, fieldNum uint32, val []byte) []byte {
	b = pbAppendTag(b, fieldNum, 2)
	b = pbAppendVarint(b, uint64(len(val)))
	return append(b, val...)
}

func pbAppendFixed32(b []byte, fieldNum uint32, v uint32) []byte {
	b = pbAppendTag(b, fieldNum, 5)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], v)
	return append(b, tmp[:]...)
}

func pbAppendFixed64(b []byte, fieldNum uint32, v uint64) []byte {
	b = pbAppendTag(b, fieldNum, 1)
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], v)
	return append(b, tmp[:]...)
}

func pbAppendFloat32(b []byte, fieldNum uint32, v float32) []byte {
	return pbAppendFixed32(b, fieldNum, math.Float32bits(v))
}

func pbAppendVarintField(b []byte, fieldNum uint32, v uint64) []byte {
	b = pbAppendTag(b, fieldNum, 0)
	return pbAppendVarint(b, v)
}

func pbReadVarint(b []byte) (uint64, int, bool) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1, true
		}
	}
	return 0, 0, false
}

type pbField struct {
	Num      uint32
	WireType uint8
	Varint   uint64
	Fixed32  uint32
	Fixed64  uint64
	Bytes    []byte
}

func pbParseFields(b []byte) []pbField {
	var fields []pbField
	off := 0
	for off < len(b) {
		tag, n, ok := pbReadVarint(b[off:])
		if !ok || n == 0 {
			break
		}
		off += n
		num := uint32(tag >> 3)
		wt := uint8(tag & 0x07)
		f := pbField{Num: num, WireType: wt}
		switch wt {
		case 0:
			v, vn, vok := pbReadVarint(b[off:])
			if !vok {
				return fields
			}
			f.Varint = v
			off += vn
		case 1:
			if off+8 > len(b) {
				return fields
			}
			f.Fixed64 = binary.LittleEndian.Uint64(b[off : off+8])
			off += 8
		case 2:
			l, ln, lok := pbReadVarint(b[off:])
			if !lok || off+ln+int(l) > len(b) {
				return fields
			}
			off += ln
			f.Bytes = b[off : off+int(l)]
			off += int(l)
		case 5:
			if off+4 > len(b) {
				return fields
			}
			f.Fixed32 = binary.LittleEndian.Uint32(b[off : off+4])
			off += 4
		default:
			return fields
		}
		fields = append(fields, f)
	}
	return fields
}

func encodeSNSSUID(s SNSSUID) []byte {
	var b []byte
	b = pbAppendFixed64(b, 1, s.Low)
	b = pbAppendFixed64(b, 2, s.High)
	return b
}

func decodeSNSSUID(b []byte) SNSSUID {
	var s SNSSUID
	for _, f := range pbParseFields(b) {
		if f.Num == 1 && f.WireType == 1 {
			s.Low = f.Fixed64
		} else if f.Num == 2 && f.WireType == 1 {
			s.High = f.Fixed64
		}
	}
	return s
}

func encodeSNSClientRequest(suid SNSSUID, msgID uint32, innerPayload []byte) []byte {
	// suspend_config: client_proc_type=0 (APSS), delivery_type=0 (WAKEUP)
	var susp []byte
	susp = pbAppendVarintField(susp, 1, 0)
	susp = pbAppendVarintField(susp, 2, 0)

	// sns_std_request: payload = innerPayload (field 2)
	var stdReq []byte
	if len(innerPayload) > 0 {
		stdReq = pbAppendBytes(stdReq, 2, innerPayload)
	}

	var req []byte
	req = pbAppendBytes(req, 1, encodeSNSSUID(suid))
	req = pbAppendFixed32(req, 2, msgID)
	req = pbAppendBytes(req, 3, susp)
	req = pbAppendBytes(req, 4, stdReq)
	return req
}

func encodeSNSSUIDReq(dataType string, defaultOnly bool) []byte {
	var b []byte
	b = pbAppendBytes(b, 1, []byte(dataType))
	b = pbAppendVarintField(b, 2, 0) // register_updates = false
	if defaultOnly {
		b = pbAppendVarintField(b, 3, 1)
	}
	return b
}

func encodeSNSStdSensorConfig(sampleRateHz float32) []byte {
	var b []byte
	b = pbAppendFloat32(b, 1, sampleRateHz)
	return b
}

// buildQMISNSClientReq wraps a protobuf sns_client_request_msg in QMI_SNS_CLIENT_REQ_V01.
// Per sns_client_api_v01.idl, TLV 0x01 payload is a 2-byte-count-prefixed opaque array.
func buildQMISNSClientReq(txnID uint16, pb []byte) []byte {
	val := make([]byte, 2+len(pb))
	binary.LittleEndian.PutUint16(val[0:2], uint16(len(pb)))
	copy(val[2:], pb)
	return buildQMIMessage(0x00, txnID, qmiSnsClientReqV01, []qmiTLV{
		{Type: 0x01, Value: val},
	})
}

type snsClientEvent struct {
	MsgID     uint32
	Timestamp uint64
	Payload   []byte
}

func decodeSNSClientEventMsg(pb []byte) (SNSSUID, []snsClientEvent) {
	var suid SNSSUID
	var events []snsClientEvent
	for _, f := range pbParseFields(pb) {
		switch {
		case f.Num == 1 && f.WireType == 2:
			suid = decodeSNSSUID(f.Bytes)
		case f.Num == 2 && f.WireType == 2:
			var ev snsClientEvent
			for _, ef := range pbParseFields(f.Bytes) {
				switch {
				case ef.Num == 1 && ef.WireType == 5:
					ev.MsgID = ef.Fixed32
				case ef.Num == 2 && ef.WireType == 1:
					ev.Timestamp = ef.Fixed64
				case ef.Num == 3 && ef.WireType == 2:
					ev.Payload = ef.Bytes
				}
			}
			events = append(events, ev)
		}
	}
	return suid, events
}

func decodeSNSSUIDEvent(pb []byte) (dataType string, suids []SNSSUID) {
	for _, f := range pbParseFields(pb) {
		switch {
		case f.Num == 1 && f.WireType == 2:
			dataType = string(f.Bytes)
		case f.Num == 2 && f.WireType == 2:
			suids = append(suids, decodeSNSSUID(f.Bytes))
		}
	}
	return dataType, suids
}

func decodeSNSStdSensorEvent(pb []byte) (values []float32, status uint32) {
	for _, f := range pbParseFields(pb) {
		switch {
		case f.Num == 1 && f.WireType == 5:
			values = append(values, math.Float32frombits(f.Fixed32))
		case f.Num == 1 && f.WireType == 2:
			for off := 0; off+4 <= len(f.Bytes); off += 4 {
				bits := binary.LittleEndian.Uint32(f.Bytes[off : off+4])
				values = append(values, math.Float32frombits(bits))
			}
		case f.Num == 2 && f.WireType == 0:
			status = uint32(f.Varint)
		}
	}
	return values, status
}

func extractQMISNSIndPayload(msgID uint16, tlvs map[uint8][]byte) ([]byte, bool) {
	raw, ok := tlvs[0x02]
	if !ok || len(raw) < 2 {
		return nil, false
	}
	if msgID == qmiSnsClientJumboReportIndV01 && len(raw) >= 4 {
		n := int(binary.LittleEndian.Uint32(raw[0:4]))
		if 4+n <= len(raw) && n > 0 {
			return raw[4 : 4+n], true
		}
	}
	n := int(binary.LittleEndian.Uint16(raw[0:2]))
	if 2+n <= len(raw) && n > 0 {
		return raw[2 : 2+n], true
	}
	return nil, false
}

// querySSCSensors queries Qualcomm ADSP QMI_SNS_CLIENT_SVC (service 400) for real sensor SUIDs
// and optionally streams brief real hardware readings when stream is true.
func querySSCSensors(svc QRTRService, dataTypes []string, stream bool, out io.Writer, rt *osRuntime) (map[string][]SNSSUID, []SNSSensorSample, error) {
	fd, _, err := qrtrOpenSocket()
	if err != nil {
		return nil, nil, err
	}
	defer syscall.Close(fd)

	dst := sockaddrQRTR{
		Family: afQIPCRTR,
		Node:   svc.Node,
		Port:   svc.Port,
	}

	suidLookup := SNSSUID{Low: snsSuidLookupLow, High: snsSuidLookupHigh}
	txn := uint16(1)
	for _, dt := range dataTypes {
		pb := encodeSNSClientRequest(suidLookup, snsSuidMsgIDReq, encodeSNSSUIDReq(dt, false))
		if err := qrtrSendTo(fd, dst, buildQMISNSClientReq(txn, pb)); err != nil {
			return nil, nil, fmt.Errorf("SSC SUID lookup(%q) send: %w", dt, err)
		}
		txn++
	}

	discovered := make(map[string][]SNSSUID)
	buf := make([]byte, 8192)
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		if rem > 350*time.Millisecond {
			rem = 350 * time.Millisecond
		}
		n, _, rErr := qrtrRecvFrom(fd, buf, rem)
		if rErr != nil {
			if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
				if len(discovered) > 0 {
					break
				}
				continue
			}
			return discovered, nil, rErr
		}
		_, _, msgID, tlvs, pErr := parseQMIMessage(buf[:n])
		if pErr != nil {
			continue
		}
		if msgID == qmiSnsClientRespV01 {
			res, code, ok := parseQMILocResult(tlvs)
			if ok && (res != 0 || code != 0) {
				fmt.Fprintf(out, "  SSC QMI resp err: result=%d code=%d\n", res, code)
			}
			continue
		}
		if msgID != qmiSnsClientReportIndV01 && msgID != qmiSnsClientJumboReportIndV01 {
			continue
		}
		pb, ok := extractQMISNSIndPayload(msgID, tlvs)
		if !ok {
			continue
		}
		_, events := decodeSNSClientEventMsg(pb)
		for _, ev := range events {
			if ev.MsgID == snsSuidMsgIDEvent {
				dt, suids := decodeSNSSUIDEvent(ev.Payload)
				if dt != "" && len(suids) > 0 {
					discovered[dt] = suids
				}
			}
		}
	}

	if len(discovered) == 0 {
		return discovered, nil, nil
	}

	// Print discovered real sensor SUIDs in deterministic order.
	names := make([]string, 0, len(discovered))
	for k := range discovered {
		names = append(names, k)
	}
	sort.Strings(names)
	fmt.Fprintf(out, "ADSP SSC discovered %d sensor types:\n", len(names))
	suidToType := make(map[SNSSUID]string)
	for _, dt := range names {
		suids := discovered[dt]
		fmt.Fprintf(out, "  %-20s count=%d first=%s\n", dt, len(suids), suids[0].String())
		suidToType[suids[0]] = dt
	}

	if !stream {
		return discovered, nil, nil
	}
	// Request brief real hardware samples for primary wearable sensors if discovered.
	streamTargets := []string{"accel", "ambient_light", "pressure", "heart_rate", "step_counter", "gyro", "mag"}
	requested := 0
	for _, dt := range streamTargets {
		suids, ok := discovered[dt]
		if !ok || len(suids) == 0 {
			continue
		}
		pb := encodeSNSClientRequest(suids[0], snsStdSensorMsgIDCfg, encodeSNSStdSensorConfig(5.0))
		if err := qrtrSendTo(fd, dst, buildQMISNSClientReq(txn, pb)); err == nil {
			txn++
			requested++
		}
	}
	if requested == 0 {
		return discovered, nil, nil
	}

	var samples []SNSSensorSample
	seenType := make(map[string]bool)
	sDead := time.Now().Add(2000 * time.Millisecond)
	for time.Now().Before(sDead) && len(seenType) < requested {
		rem := time.Until(sDead)
		if rem > 350*time.Millisecond {
			rem = 350 * time.Millisecond
		}
		n, _, rErr := qrtrRecvFrom(fd, buf, rem)
		if rErr != nil {
			if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
				continue
			}
			break
		}
		_, _, msgID, tlvs, pErr := parseQMIMessage(buf[:n])
		if pErr != nil || (msgID != qmiSnsClientReportIndV01 && msgID != qmiSnsClientJumboReportIndV01) {
			continue
		}
		pb, ok := extractQMISNSIndPayload(msgID, tlvs)
		if !ok {
			continue
		}
		suid, events := decodeSNSClientEventMsg(pb)
		dt := suidToType[suid]
		if dt == "" {
			dt = suid.String()
		}
		for _, ev := range events {
			if ev.MsgID == snsStdSensorMsgIDEvent {
				vals, status := decodeSNSStdSensorEvent(ev.Payload)
				if len(vals) == 0 {
					continue
				}
				samp := SNSSensorSample{
					DataType:  dt,
					SUID:      suid,
					Timestamp: ev.Timestamp,
					Values:    vals,
					Status:    status,
				}
				if !seenType[dt] {
					seenType[dt] = true
					samples = append(samples, samp)
					fmt.Fprintf(out, "  LIVE SSC [%s]: values=%v status=%d ts=%d\n", dt, vals, status, ev.Timestamp)
					if rt != nil && rt.sensors != nil {
						rt.sensors.IngestSSCSample(samp)
					}
				}
			}
		}
	}
	return discovered, samples, nil
}

func defaultSSCProbeTypes() []string {
	return []string{
		"accel",
		"gyro",
		"mag",
		"pressure",
		"ambient_light",
		"heart_rate",
		"step_counter",
		"pedometer",
		"ppg",
		"ambient_temperature",
		"thermopile",
		"wrist_tilt_gesture",
		"device_orient",
	}
}
