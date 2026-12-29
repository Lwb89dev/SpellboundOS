package main

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// The Bluetooth Classic layers against each other: two L2CAP links joined by
// a queue (as the controller would carry the ACL), RFCOMM above, and the
// Hands-Free client against a scripted phone.

func TestRFCOMMFCSVector(t *testing.T) {
	// SABM on DLCI 0 from the initiator, as in the RFCOMM spec (TS 07.10 example).
	s := newRFCSession(nil, true)
	got := s.frame(0, rfcSABM|rfcPF, true, -1, nil)
	if want := []byte{0x03, 0x3F, 0x01, 0x1C}; !bytes.Equal(got, want) {
		t.Fatalf("SABM % x, want % x", got, want)
	}
	if !rfcFCSOK(got[:3], got[3]) {
		t.Fatal("FCS does not check")
	}
	// UA response on DLCI 0 from the responder.
	r := newRFCSession(nil, false)
	if got, want := r.frame(0, rfcUA|rfcPF, false, -1, nil), []byte{0x03, 0x73, 0x01, 0xD7}; !bytes.Equal(got, want) {
		t.Fatalf("UA % x, want % x", got, want)
	}
}

// aclWire carries PDUs between two links, cut into ACL fragments.
type aclWire struct {
	q    []func()
	frag int
}

func (w *aclWire) to(dst **l2Link) func([]byte) error {
	return func(pdu []byte) error {
		pdu = append([]byte(nil), pdu...)
		for off := 0; off < len(pdu); off += w.frag {
			end := min(len(pdu), off+w.frag)
			pb := uint8(0x02)
			if off > 0 {
				pb = 0x01
			}
			part := pdu[off:end]
			w.q = append(w.q, func() { (*dst).ReceiveACL(pb, part) })
		}
		return nil
	}
}

func (w *aclWire) run(t *testing.T) {
	for n := 0; len(w.q) > 0; n++ {
		if n > 10000 {
			t.Fatal("the links never settle")
		}
		f := w.q[0]
		w.q = w.q[1:]
		f()
	}
}

func TestL2CAPAndRFCOMMLoopback(t *testing.T) {
	w := &aclWire{frag: 27}
	var watch, phone *l2Link
	watch = newL2Link(0x0040, w.to(&phone))
	phone = newL2Link(0x0041, w.to(&watch))

	// The phone side: an RFCOMM server whose channel 7 echoes in upper case.
	var phoneGot []byte
	phone.servers[psmRFCOMM] = func(ch *l2Chan) bool {
		rs := newRFCSession(func(f []byte) error { return ch.Send(f) }, false)
		var dlc *rfcDLC
		rs.accept = func(channel uint8) *rfcDLC {
			if channel != 7 {
				return nil
			}
			dlc = &rfcDLC{}
			dlc.onData = func(b []byte) {
				phoneGot = append(phoneGot, b...)
				_ = rs.Write(dlc, []byte(strings.ToUpper(string(b))))
			}
			return dlc
		}
		ch.onData = func(_ *l2Chan, sdu []byte) {
			if err := rs.Receive(sdu); err != nil {
				t.Errorf("phone RFCOMM: %v", err)
			}
		}
		return true
	}

	var watchGot []byte
	opened, refused := false, false
	ch := &l2Chan{}
	ch.onOpen = func(ch *l2Chan) {
		rs := newRFCSession(func(f []byte) error { return ch.Send(f) }, true)
		ch.onData = func(_ *l2Chan, sdu []byte) {
			if err := rs.Receive(sdu); err != nil {
				t.Errorf("watch RFCOMM: %v", err)
			}
		}
		d := &rfcDLC{}
		d.onOpen = func() {
			opened = true
			_ = rs.Write(d, []byte("at+brsf=180\r"))
			_ = rs.Write(d, bytes.Repeat([]byte("x"), 300)) // over one frame: split by the peer's MTU
		}
		d.onData = func(b []byte) { watchGot = append(watchGot, b...) }
		if err := rs.Start(); err != nil {
			t.Fatal(err)
		}
		if err := rs.Connect(7, d); err != nil {
			t.Fatal(err)
		}
		// A channel nobody serves is refused, not hung.
		bad := &rfcDLC{onClose: func() { refused = true }}
		if err := rs.Connect(9, bad); err != nil {
			t.Fatal(err)
		}
	}
	watch.Connect(psmRFCOMM, ch)
	w.run(t)

	if !opened {
		t.Fatal("the DLC never opened")
	}
	if !refused {
		t.Fatal("the unserved DLC was not refused")
	}
	want := "at+brsf=180\r" + strings.Repeat("x", 300)
	if string(phoneGot) != want {
		t.Fatalf("phone got %q", phoneGot)
	}
	if string(watchGot) != strings.ToUpper(want) {
		t.Fatalf("watch got %q", watchGot)
	}

	// Closing the L2CAP channel tells both ends.
	closed := false
	ch.onClose = func(*l2Chan, error) { closed = true }
	ch.Close()
	w.run(t)
	if !closed || len(watch.chans) != 0 || len(phone.chans) != 0 {
		t.Fatalf("closed=%v watch=%d phone=%d channels left", closed, len(watch.chans), len(phone.chans))
	}
}

func TestL2CAPRefusesUnknownPSM(t *testing.T) {
	w := &aclWire{frag: 1021}
	var watch, phone *l2Link
	watch = newL2Link(1, w.to(&phone))
	phone = newL2Link(2, w.to(&watch))
	var gotErr error
	closed := false
	ch := &l2Chan{onClose: func(_ *l2Chan, err error) { closed, gotErr = true, err }}
	watch.Connect(0x1001, ch)
	w.run(t)
	if !closed || gotErr == nil {
		t.Fatalf("closed=%v err=%v", closed, gotErr)
	}
}

func TestL2CAPReassemblyBounds(t *testing.T) {
	l := newL2Link(1, func([]byte) error { return nil })
	// A continuation with no start, then a start claiming 60000 bytes: both dropped quietly.
	l.ReceiveACL(0x01, []byte{1, 2, 3})
	hdr := binary.LittleEndian.AppendUint16(nil, 60000)
	hdr = binary.LittleEndian.AppendUint16(hdr, 0x0040)
	l.ReceiveACL(0x02, hdr)
	l.ReceiveACL(0x01, make([]byte, 100))
	if len(l.reasm) > 4096 {
		t.Fatalf("reassembly grew to %d", len(l.reasm))
	}
}

// agRecord is a phone's Audio Gateway record, for the SDP client.
func agRecord(channel uint8) *sdpRecord {
	r := &sdpRecord{handle: 0x10005}
	r.set(attrRecordHandle, sdpUint32(0x10005))
	r.set(attrServiceClasses, sdpSeq(sdpUUID16(uuidHandsfreeAG), sdpUUID16(uuidGenericAudio)))
	r.set(attrProtocols, sdpSeq(sdpSeq(sdpUUID16(uuidL2CAP)), sdpSeq(sdpUUID16(uuidRFCOMM), sdpUint8(channel))))
	r.set(attrProfiles, sdpSeq(sdpSeq(sdpUUID16(uuidHandsfree), sdpUint16(0x0108))))
	r.set(attrServiceName, sdpText(strings.Repeat("Voice gateway ", 40))) // long: forces continuation
	r.set(attrSupportedFeats, sdpUint16(0x3EF))
	return r
}

func TestSDPFindsTheAudioGateway(t *testing.T) {
	phone := &sdpServer{records: []*sdpRecord{hfpRecord(), agRecord(13)}}
	var all, cont []byte
	tid := uint16(1)
	for i := 0; ; i++ {
		if i > 50 {
			t.Fatal("continuation never ends")
		}
		rsp := phone.handle(sdpAGQuery(tid, cont))
		part, c, err := parseSDPSearchAttrRsp(rsp)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, part...)
		if len(c) == 0 {
			break
		}
		cont = c
		tid++
	}
	ch, feats, err := agChannelFromAttrs(all)
	if err != nil {
		t.Fatal(err)
	}
	if ch != 13 || feats != 0x3EF {
		t.Fatalf("channel %d features 0x%x", ch, feats)
	}
}

func TestSDPServesTheHandsFreeRecord(t *testing.T) {
	srv := newSDPServer()
	// ServiceSearchRequest for Hands-Free (0x111E).
	pattern := sdpSeq(sdpUUID16(uuidHandsfree)).encode(nil)
	body := append(pattern, 0x00, 0x10, 0x00) // max 16 records, no continuation
	rsp := srv.handle(sdpPDU(0x02, 9, body))
	if len(rsp) < 9 || rsp[0] != 0x03 || binary.BigEndian.Uint16(rsp[1:]) != 9 {
		t.Fatalf("search response % x", rsp)
	}
	if n := binary.BigEndian.Uint16(rsp[7:]); n != 1 || binary.BigEndian.Uint32(rsp[9:]) != hfpRecordHandle {
		t.Fatalf("search response % x", rsp)
	}
	// Ask for everything: the RFCOMM channel and the features come back.
	all := sdpSeq(sdpUint32(0x0000FFFF)).encode(nil)
	req := append(pattern, 0xFF, 0xFF)
	req = append(req, all...)
	req = append(req, 0)
	part, cont, err := parseSDPSearchAttrRsp(srv.handle(sdpPDU(0x06, 10, req)))
	if err != nil || len(cont) != 0 {
		t.Fatalf("err %v cont % x", err, cont)
	}
	lists, _, err := decodeSDPElem(part, 0)
	if err != nil || len(lists.seq) != 1 {
		t.Fatalf("lists %v err %v", lists, err)
	}
	var channel, feats uint64
	rec := lists.seq[0].seq
	for i := 0; i+1 < len(rec); i += 2 {
		switch rec[i].u {
		case attrProtocols:
			channel = rec[i+1].seq[1].seq[1].u
		case attrSupportedFeats:
			feats = rec[i+1].u
		}
	}
	if channel != hfRFCOMMChannel || feats != hfSDPFeatures {
		t.Fatalf("channel %d features 0x%x", channel, feats)
	}
	// Garbage gets an error PDU, never a panic.
	for _, junk := range [][]byte{{0x06}, {0x06, 0, 1, 0, 3, 0x35, 0xFF, 0}, {0x02, 0, 1, 0, 0}} {
		if rsp := srv.handle(junk); len(rsp) > 0 && rsp[0] != 0x01 {
			t.Fatalf("junk % x answered % x", junk, rsp)
		}
	}
}

// fakeAG answers the Hands-Free client like a phone.
type fakeAG struct {
	got  []string
	h    *hfpClient
	call int
	set  int
}

func (a *fakeAG) answer(t *testing.T) {
	for len(a.got) > 0 {
		cmd := a.got[0]
		a.got = a.got[1:]
		var rsp string
		switch {
		case strings.HasPrefix(cmd, "AT+BRSF="):
			rsp = "\r\n+BRSF: 871\r\n\r\nOK\r\n"
		case cmd == "AT+CIND=?":
			rsp = "\r\n+CIND: (\"call\",(0,1)),(\"callsetup\",(0-3)),(\"service\",(0-1)),(\"signal\",(0-5)),(\"roam\",(0,1)),(\"battchg\",(0-5)),(\"callheld\",(0-2))\r\n\r\nOK\r\n"
		case cmd == "AT+CIND?":
			rsp = "\r\n+CIND: 0,0,1,4,0,3,0\r\n\r\nOK\r\n"
		case cmd == "AT+CLCC":
			rsp = "\r\n+CLCC: 1,1,0,0,0,\"+390212345\",145\r\n\r\nOK\r\n"
		case strings.HasPrefix(cmd, "AT+BIA"), strings.HasPrefix(cmd, "AT+NREC"):
			rsp = "\r\nERROR\r\n"
		default:
			rsp = "\r\nOK\r\n"
		}
		a.h.Receive([]byte(rsp))
	}
}

func TestHFPServiceLevelAndCall(t *testing.T) {
	ag := &fakeAG{}
	type ev struct {
		st     hfpCallState
		number string
	}
	var events []ev
	connected := false
	volume := -1
	var sent []string
	ag.h = newHFPClient(func(line string) error {
		sent = append(sent, strings.TrimSuffix(line, "\r"))
		if !strings.HasSuffix(line, "\r") {
			t.Errorf("command %q without CR", line)
		}
		ag.got = append(ag.got, strings.TrimSuffix(line, "\r"))
		return nil
	}, hfpEvents{
		connected: func(on bool) { connected = on },
		call:      func(st hfpCallState, number, _ string) { events = append(events, ev{st, number}) },
		volume:    func(l int) { volume = l },
	})
	ag.h.Start()
	ag.answer(t)
	if !connected {
		t.Fatalf("no service level connection; sent %v", sent)
	}
	for _, want := range []string{"AT+BRSF=52", "AT+CIND=?", "AT+CIND?", "AT+CMER=3,0,0,1", "AT+BIA=1,1,0,0,0,0,1", "AT+CLIP=1", "AT+CMEE=1"} {
		found := false
		for _, s := range sent {
			found = found || s == want
		}
		if !found {
			t.Fatalf("%s not sent: %v", want, sent)
		}
	}

	// A call rings: callsetup=1 (indicator 2), then the number.
	ag.h.Receive([]byte("\r\n+CIEV: 2,1\r\n\r\nRING\r\n\r\n+CLIP: \"+390212345\",145,,,,\"Mamma\"\r\n"))
	last := events[len(events)-1]
	if last.st != hfpIncoming || last.number != "+390212345" {
		t.Fatalf("events %v", events)
	}
	ag.h.Answer()
	if len(ag.got) != 1 || ag.got[0] != "ATA" {
		t.Fatalf("answer sent %v", ag.got)
	}
	ag.answer(t)
	ag.h.Receive([]byte("\r\n+CIEV: 1,1\r\n\r\n+CIEV: 2,0\r\n\r\n+VGS: 11\r\n"))
	if last = events[len(events)-1]; last.st != hfpActive {
		t.Fatalf("events %v", events)
	}
	if volume != 11 {
		t.Fatalf("volume %d", volume)
	}
	ag.h.Hangup()
	if ag.got[0] != "AT+CHUP" {
		t.Fatalf("hang up sent %v", ag.got)
	}
	ag.answer(t)
	ag.h.Receive([]byte("\r\n+CIEV: 1,0\r\n"))
	if last = events[len(events)-1]; last.st != hfpIdle {
		t.Fatalf("events %v", events)
	}

	// A call answered on the phone, never rung here: the number comes from +CLCC.
	ag.h.Receive([]byte("\r\n+CIEV: 1,1\r\n"))
	if len(ag.got) != 1 || ag.got[0] != "AT+CLCC" {
		t.Fatalf("CLCC not asked: %v", ag.got)
	}
	ag.answer(t)
	if last = events[len(events)-1]; last.st != hfpActive || last.number != "+390212345" {
		t.Fatalf("events %v", events)
	}
}

func TestHFPCommandTimeout(t *testing.T) {
	var sent []string
	h := newHFPClient(func(l string) error { sent = append(sent, l); return nil }, hfpEvents{})
	now := h.now()
	h.now = func() time.Time { return now }
	h.Answer()
	h.Hangup()
	if len(sent) != 1 {
		t.Fatalf("sent %v before the first answer", sent)
	}
	now = now.Add(hfpCmdTimeout + time.Second)
	h.Tick()
	if len(sent) != 2 || sent[1] != "AT+CHUP\r" {
		t.Fatalf("sent %v", sent)
	}
}

func TestSplitATFields(t *testing.T) {
	got := splitATFields(` "+39 02, 123",145,,,,"Rossi, Mario"`)
	if len(got) != 6 || got[0] != "+39 02, 123" || got[5] != "Rossi, Mario" {
		t.Fatalf("%q", got)
	}
}
