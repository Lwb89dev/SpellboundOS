package main

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// SDP, the Service Discovery Protocol (Bluetooth Core, Vol 3 Part B): the
// watch publishes one record, a Hands-Free unit on an RFCOMM channel, and
// looks up the phone's Audio Gateway channel.

const (
	psmSDP    = 0x0001
	psmRFCOMM = 0x0003

	sdpErrorRsp           = 0x01
	sdpSearchReq          = 0x02
	sdpSearchRsp          = 0x03
	sdpAttrReq            = 0x04
	sdpAttrRsp            = 0x05
	sdpSearchAttrReq      = 0x06
	sdpSearchAttrRsp      = 0x07
	sdpErrInvalidSyntax   = 0x0003
	sdpErrInvalidHandle   = 0x0002
	sdpErrInvalidContinue = 0x0005

	uuidL2CAP           = 0x0100
	uuidRFCOMM          = 0x0003
	uuidPublicBrowse    = 0x1002
	uuidHandsfree       = 0x111E
	uuidHandsfreeAG     = 0x111F
	uuidGenericAudio    = 0x1203
	attrRecordHandle    = 0x0000
	attrServiceClasses  = 0x0001
	attrProtocols       = 0x0004
	attrBrowseGroups    = 0x0005
	attrProfiles        = 0x0009
	attrServiceName     = 0x0100
	attrSupportedFeats  = 0x0311
	hfpRecordHandle     = 0x00010000
	hfRFCOMMChannel     = 3
	hfpVersion          = 0x0107 // HFP 1.7
	hfSDPFeatures       = 0x0014 // CLI presentation, remote volume control
	sdpMaxResponseBytes = 600
)

// sdpElem is an SDP data element. Kind: 0 nil, 1 uint, 2 int, 3 UUID,
// 4 text, 5 bool, 6 sequence, 7 alternative, 8 URL.
type sdpElem struct {
	kind  byte
	size  int // bytes of a uint/int/UUID: 1, 2, 4, 8, 16
	u     uint64
	uuid  [16]byte // 128-bit UUIDs only
	bytes []byte   // text, URL
	seq   []sdpElem
}

func sdpUint8(v uint8) sdpElem   { return sdpElem{kind: 1, size: 1, u: uint64(v)} }
func sdpUint16(v uint16) sdpElem { return sdpElem{kind: 1, size: 2, u: uint64(v)} }
func sdpUint32(v uint32) sdpElem { return sdpElem{kind: 1, size: 4, u: uint64(v)} }
func sdpUUID16(v uint16) sdpElem { return sdpElem{kind: 3, size: 2, u: uint64(v)} }
func sdpText(s string) sdpElem   { return sdpElem{kind: 4, bytes: []byte(s)} }
func sdpSeq(e ...sdpElem) sdpElem {
	return sdpElem{kind: 6, seq: e}
}

// bluetoothBaseUUID is 00000000-0000-1000-8000-00805F9B34FB, big-endian.
var bluetoothBaseUUID = [16]byte{0, 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0x80, 0x5F, 0x9B, 0x34, 0xFB}

// uuid16 gives the 16-bit form of a UUID element, if it has one.
func (e sdpElem) uuid16() (uint16, bool) {
	if e.kind != 3 {
		return 0, false
	}
	switch e.size {
	case 2:
		return uint16(e.u), true
	case 4:
		return uint16(e.u), e.u <= 0xFFFF
	case 16:
		if e.uuid[0] == 0 && e.uuid[1] == 0 && [12]byte(e.uuid[4:]) == [12]byte(bluetoothBaseUUID[4:]) {
			return binary.BigEndian.Uint16(e.uuid[2:4]), true
		}
	}
	return 0, false
}

func (e sdpElem) encode(out []byte) []byte {
	sizeIndex := func(n int) byte {
		switch n {
		case 1:
			return 0
		case 2:
			return 1
		case 4:
			return 2
		case 8:
			return 3
		}
		return 4
	}
	varLen := func(kind byte, body []byte) []byte {
		switch {
		case len(body) < 0x100:
			out = append(out, kind<<3|5, byte(len(body)))
		case len(body) < 0x10000:
			out = append(out, kind<<3|6)
			out = binary.BigEndian.AppendUint16(out, uint16(len(body)))
		default:
			out = append(out, kind<<3|7)
			out = binary.BigEndian.AppendUint32(out, uint32(len(body)))
		}
		return append(out, body...)
	}
	switch e.kind {
	case 0:
		return append(out, 0)
	case 1, 2, 3:
		if e.kind == 3 && e.size == 16 {
			out = append(out, 3<<3|4)
			return append(out, e.uuid[:]...)
		}
		out = append(out, e.kind<<3|sizeIndex(e.size))
		for i := e.size - 1; i >= 0; i-- {
			out = append(out, byte(e.u>>(8*uint(i))))
		}
		return out
	case 5:
		return append(out, 5<<3, byte(e.u))
	case 4, 8:
		return varLen(e.kind, e.bytes)
	case 6, 7:
		var body []byte
		for _, c := range e.seq {
			body = c.encode(body)
		}
		return varLen(e.kind, body)
	}
	return out
}

var errSDPMalformed = errors.New("malformed SDP data element")

// decodeSDPElem reads one element; depth bounds nested sequences.
func decodeSDPElem(b []byte, depth int) (sdpElem, int, error) {
	if len(b) < 1 || depth > 8 {
		return sdpElem{}, 0, errSDPMalformed
	}
	kind, si := b[0]>>3, b[0]&7
	e := sdpElem{kind: kind}
	pos := 1
	fixed := map[byte]int{0: 1, 1: 2, 2: 4, 3: 8, 4: 16}
	switch kind {
	case 0:
		return e, 1, nil
	case 1, 2, 3, 5:
		n, ok := fixed[si]
		if !ok || len(b) < pos+n || (kind == 5 && n != 1) {
			return e, 0, errSDPMalformed
		}
		e.size = n
		if kind == 3 && n == 16 {
			copy(e.uuid[:], b[pos:pos+16])
		} else if n <= 8 {
			for _, c := range b[pos : pos+n] {
				e.u = e.u<<8 | uint64(c)
			}
		} else {
			return e, 0, errSDPMalformed
		}
		return e, pos + n, nil
	case 4, 6, 7, 8:
		var n int
		switch si {
		case 5:
			if len(b) < 2 {
				return e, 0, errSDPMalformed
			}
			n, pos = int(b[1]), 2
		case 6:
			if len(b) < 3 {
				return e, 0, errSDPMalformed
			}
			n, pos = int(binary.BigEndian.Uint16(b[1:])), 3
		case 7:
			if len(b) < 5 {
				return e, 0, errSDPMalformed
			}
			n, pos = int(binary.BigEndian.Uint32(b[1:])), 5
		default:
			return e, 0, errSDPMalformed
		}
		if n < 0 || len(b) < pos+n {
			return e, 0, errSDPMalformed
		}
		body := b[pos : pos+n]
		if kind == 4 || kind == 8 {
			e.bytes = append([]byte(nil), body...)
			return e, pos + n, nil
		}
		for off := 0; off < len(body); {
			c, used, err := decodeSDPElem(body[off:], depth+1)
			if err != nil {
				return e, 0, err
			}
			e.seq = append(e.seq, c)
			off += used
		}
		return e, pos + n, nil
	}
	return e, 0, errSDPMalformed
}

// sdpRecord is an attribute ID → value map, kept in ascending ID order.
type sdpRecord struct {
	handle uint32
	ids    []uint16
	attrs  map[uint16]sdpElem
}

func (r *sdpRecord) set(id uint16, v sdpElem) {
	if r.attrs == nil {
		r.attrs = map[uint16]sdpElem{}
	}
	if _, ok := r.attrs[id]; !ok {
		r.ids = append(r.ids, id)
		for i := len(r.ids) - 1; i > 0 && r.ids[i] < r.ids[i-1]; i-- {
			r.ids[i], r.ids[i-1] = r.ids[i-1], r.ids[i]
		}
	}
	r.attrs[id] = v
}

// hfpRecord is the watch's Hands-Free unit record.
func hfpRecord() *sdpRecord {
	r := &sdpRecord{handle: hfpRecordHandle}
	r.set(attrRecordHandle, sdpUint32(hfpRecordHandle))
	r.set(attrServiceClasses, sdpSeq(sdpUUID16(uuidHandsfree), sdpUUID16(uuidGenericAudio)))
	r.set(attrProtocols, sdpSeq(sdpSeq(sdpUUID16(uuidL2CAP)), sdpSeq(sdpUUID16(uuidRFCOMM), sdpUint8(hfRFCOMMChannel))))
	r.set(attrBrowseGroups, sdpSeq(sdpUUID16(uuidPublicBrowse)))
	r.set(attrProfiles, sdpSeq(sdpSeq(sdpUUID16(uuidHandsfree), sdpUint16(hfpVersion))))
	r.set(attrServiceName, sdpText("Hands-Free unit"))
	r.set(attrSupportedFeats, sdpUint16(hfSDPFeatures))
	return r
}

// hasUUID says whether u appears anywhere in the record.
func (r *sdpRecord) hasUUID(u uint16) bool {
	var walk func(e sdpElem) bool
	walk = func(e sdpElem) bool {
		if v, ok := e.uuid16(); ok && v == u {
			return true
		}
		for _, c := range e.seq {
			if walk(c) {
				return true
			}
		}
		return false
	}
	for _, id := range r.ids {
		if walk(r.attrs[id]) {
			return true
		}
	}
	return false
}

// attrList encodes the attributes inside the requested ID ranges.
func (r *sdpRecord) attrList(ranges [][2]uint16) sdpElem {
	var out []sdpElem
	for _, id := range r.ids {
		for _, rg := range ranges {
			if id >= rg[0] && id <= rg[1] {
				out = append(out, sdpUint16(id), r.attrs[id])
				break
			}
		}
	}
	return sdpSeq(out...)
}

// sdpServer answers SDP requests for the watch's records. A response that
// does not fit the client's byte budget is cut and continued.
type sdpServer struct {
	records []*sdpRecord
	pending []byte // the rest of a long attribute list
	pendKey uint16
}

func newSDPServer() *sdpServer { return &sdpServer{records: []*sdpRecord{hfpRecord()}} }

func sdpErr(tid uint16, code uint16) []byte {
	out := []byte{sdpErrorRsp, byte(tid >> 8), byte(tid), 0, 2}
	return binary.BigEndian.AppendUint16(out, code)
}

func parseUUIDPattern(e sdpElem) ([]uint16, bool) {
	if e.kind != 6 || len(e.seq) == 0 || len(e.seq) > 12 {
		return nil, false
	}
	var out []uint16
	for _, c := range e.seq {
		u, ok := c.uuid16()
		if !ok {
			return nil, false
		}
		out = append(out, u)
	}
	return out, true
}

func parseAttrRanges(e sdpElem) ([][2]uint16, bool) {
	if e.kind != 6 || len(e.seq) == 0 {
		return nil, false
	}
	var out [][2]uint16
	for _, c := range e.seq {
		switch {
		case c.kind == 1 && c.size == 2:
			out = append(out, [2]uint16{uint16(c.u), uint16(c.u)})
		case c.kind == 1 && c.size == 4:
			out = append(out, [2]uint16{uint16(c.u >> 16), uint16(c.u)})
		default:
			return nil, false
		}
	}
	return out, true
}

func (s *sdpServer) match(pattern []uint16) []*sdpRecord {
	var out []*sdpRecord
	for _, r := range s.records {
		ok := true
		for _, u := range pattern {
			if !r.hasUUID(u) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, r)
		}
	}
	return out
}

// handle answers one request PDU.
func (s *sdpServer) handle(pdu []byte) []byte {
	if len(pdu) < 5 {
		return nil
	}
	op, tid := pdu[0], binary.BigEndian.Uint16(pdu[1:3])
	plen := int(binary.BigEndian.Uint16(pdu[3:5]))
	if len(pdu) < 5+plen {
		return sdpErr(tid, sdpErrInvalidSyntax)
	}
	p := pdu[5 : 5+plen]
	switch op {
	case sdpSearchReq:
		pat, n, err := decodeSDPElem(p, 0)
		pattern, ok := parseUUIDPattern(pat)
		if err != nil || !ok || len(p) < n+2 {
			return sdpErr(tid, sdpErrInvalidSyntax)
		}
		maxCount := int(binary.BigEndian.Uint16(p[n:]))
		var handles []byte
		count := 0
		for _, r := range s.match(pattern) {
			if count < maxCount {
				handles = binary.BigEndian.AppendUint32(handles, r.handle)
				count++
			}
		}
		body := binary.BigEndian.AppendUint16(nil, uint16(count))
		body = binary.BigEndian.AppendUint16(body, uint16(count))
		body = append(append(body, handles...), 0)
		return sdpPDU(sdpSearchRsp, tid, body)
	case sdpAttrReq, sdpSearchAttrReq:
		var lists sdpElem
		var rest []byte
		if op == sdpAttrReq {
			if len(p) < 6 {
				return sdpErr(tid, sdpErrInvalidSyntax)
			}
			handle := binary.BigEndian.Uint32(p)
			maxBytes := p[4:6]
			ids, n, err := decodeSDPElem(p[6:], 0)
			ranges, ok := parseAttrRanges(ids)
			if err != nil || !ok {
				return sdpErr(tid, sdpErrInvalidSyntax)
			}
			var rec *sdpRecord
			for _, r := range s.records {
				if r.handle == handle {
					rec = r
				}
			}
			if rec == nil {
				return sdpErr(tid, sdpErrInvalidHandle)
			}
			lists = rec.attrList(ranges)
			rest = append(append([]byte(nil), maxBytes...), p[6+n:]...)
		} else {
			pat, n, err := decodeSDPElem(p, 0)
			pattern, ok := parseUUIDPattern(pat)
			if err != nil || !ok || len(p) < n+2 {
				return sdpErr(tid, sdpErrInvalidSyntax)
			}
			maxBytes := p[n : n+2]
			ids, m, err := decodeSDPElem(p[n+2:], 0)
			ranges, ok := parseAttrRanges(ids)
			if err != nil || !ok {
				return sdpErr(tid, sdpErrInvalidSyntax)
			}
			var all []sdpElem
			for _, r := range s.match(pattern) {
				all = append(all, r.attrList(ranges))
			}
			lists = sdpSeq(all...)
			rest = append(append([]byte(nil), maxBytes...), p[n+2+m:]...)
		}
		if len(rest) < 3 {
			return sdpErr(tid, sdpErrInvalidSyntax)
		}
		maxBytes := max(7, min(int(binary.BigEndian.Uint16(rest)), sdpMaxResponseBytes))
		cont := rest[2:]
		full := lists.encode(nil)
		off := 0
		if cont[0] != 0 {
			if cont[0] != 2 || len(cont) < 3 || s.pending == nil || binary.BigEndian.Uint16(cont[1:]) != s.pendKey {
				return sdpErr(tid, sdpErrInvalidContinue)
			}
			full, off = s.pending, int(s.pendKey)
		}
		end := min(len(full), off+maxBytes)
		body := binary.BigEndian.AppendUint16(nil, uint16(end-off))
		body = append(body, full[off:end]...)
		if end < len(full) {
			s.pending, s.pendKey = full, uint16(end)
			body = binary.BigEndian.AppendUint16(append(body, 2), uint16(end))
		} else {
			s.pending = nil
			body = append(body, 0)
		}
		rsp := byte(sdpAttrRsp)
		if op == sdpSearchAttrReq {
			rsp = sdpSearchAttrRsp
		}
		return sdpPDU(rsp, tid, body)
	}
	return sdpErr(tid, sdpErrInvalidSyntax)
}

func sdpPDU(op byte, tid uint16, body []byte) []byte {
	out := []byte{op, byte(tid >> 8), byte(tid)}
	out = binary.BigEndian.AppendUint16(out, uint16(len(body)))
	return append(out, body...)
}

// sdpAGQuery is the request for the phone's Audio Gateway record: its
// protocol list (the RFCOMM channel) and its supported features.
func sdpAGQuery(tid uint16, cont []byte) []byte {
	body := sdpSeq(sdpUUID16(uuidHandsfreeAG)).encode(nil)
	body = binary.BigEndian.AppendUint16(body, sdpMaxResponseBytes)
	body = sdpSeq(sdpUint16(attrProtocols), sdpUint16(attrSupportedFeats)).encode(body)
	if len(cont) == 0 {
		body = append(body, 0)
	} else {
		body = append(append(body, byte(len(cont))), cont...)
	}
	return sdpPDU(sdpSearchAttrReq, tid, body)
}

// parseSDPSearchAttrRsp returns the attribute bytes of one response and its
// continuation state (empty when done).
func parseSDPSearchAttrRsp(pdu []byte) (part, cont []byte, err error) {
	if len(pdu) < 5 {
		return nil, nil, errSDPMalformed
	}
	if pdu[0] == sdpErrorRsp {
		return nil, nil, fmt.Errorf("SDP error %x", pdu[5:])
	}
	if pdu[0] != sdpSearchAttrRsp {
		return nil, nil, errSDPMalformed
	}
	p := pdu[5:]
	if len(p) < 3 {
		return nil, nil, errSDPMalformed
	}
	n := int(binary.BigEndian.Uint16(p))
	if len(p) < 2+n+1 {
		return nil, nil, errSDPMalformed
	}
	c := p[2+n:]
	if int(c[0]) > 16 || len(c) < 1+int(c[0]) {
		return nil, nil, errSDPMalformed
	}
	return p[2 : 2+n], c[1 : 1+int(c[0])], nil
}

// agChannelFromAttrs finds the RFCOMM channel in the AG's attribute lists.
func agChannelFromAttrs(lists []byte) (channel uint8, features uint16, err error) {
	all, _, err := decodeSDPElem(lists, 0)
	if err != nil {
		return 0, 0, err
	}
	for _, rec := range all.seq {
		for i := 0; i+1 < len(rec.seq); i += 2 {
			id := uint16(rec.seq[i].u)
			v := rec.seq[i+1]
			switch id {
			case attrProtocols:
				for _, proto := range v.seq {
					if len(proto.seq) >= 2 {
						if u, ok := proto.seq[0].uuid16(); ok && u == uuidRFCOMM && proto.seq[1].kind == 1 {
							channel = uint8(proto.seq[1].u)
						}
					}
				}
			case attrSupportedFeats:
				features = uint16(v.u)
			}
		}
		if channel != 0 {
			return channel, features, nil
		}
	}
	return 0, 0, errors.New("no Audio Gateway on the phone")
}
