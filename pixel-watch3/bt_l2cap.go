package main

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// L2CAP over a BR/EDR ACL link (Bluetooth Core, Vol 3 Part A), basic mode
// only: the signalling channel, and the dynamic channels SDP and RFCOMM run
// on. Everything runs on the classic host's goroutine; nothing here locks.

const (
	l2capCIDSignal = 0x0001

	l2sigReject   = 0x01
	l2sigConnReq  = 0x02
	l2sigConnRsp  = 0x03
	l2sigConfReq  = 0x04
	l2sigConfRsp  = 0x05
	l2sigDiscReq  = 0x06
	l2sigDiscRsp  = 0x07
	l2sigEchoReq  = 0x08
	l2sigEchoRsp  = 0x09
	l2sigInfoReq  = 0x0A
	l2sigInfoRsp  = 0x0B
	l2FirstDynCID = 0x0040
	l2OurMTU      = 1017 // what the watch receives on a channel
	l2MaxPDU      = 4096 // reassembly bound
	l2ConnPending = 0x0001
	l2NoPSM       = 0x0002
)

// l2Chan is one dynamic channel.
type l2Chan struct {
	link          *l2Link
	psm           uint16
	local, remote uint16
	outMTU        int // the peer's receive MTU
	ourConfDone   bool
	theirConfDone bool
	open          bool
	outgoing      bool
	onOpen        func(ch *l2Chan)
	onData        func(ch *l2Chan, sdu []byte)
	onClose       func(ch *l2Chan, err error)
}

// Send writes one SDU on the channel.
func (c *l2Chan) Send(sdu []byte) error {
	if !c.open {
		return errors.New("L2CAP channel not open")
	}
	if len(sdu) > c.outMTU {
		return fmt.Errorf("L2CAP SDU of %d bytes over the peer's MTU %d", len(sdu), c.outMTU)
	}
	return c.link.sendPDU(c.remote, sdu)
}

// Close disconnects the channel.
func (c *l2Chan) Close() {
	if c.link.chans[c.local] == nil {
		return
	}
	c.link.signal(l2sigDiscReq, binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(nil, c.remote), c.local))
}

// l2Link is the L2CAP state of one ACL connection.
type l2Link struct {
	handle  uint16
	write   func(pdu []byte) error // a whole L2CAP PDU; the host fragments it
	chans   map[uint16]*l2Chan     // by local CID
	nextCID uint16
	sigID   byte
	reasm   []byte
	want    int
	// servers answers an incoming connection on psm: nil refuses it.
	servers map[uint16]func(ch *l2Chan) bool
	logf    func(format string, args ...any)
}

func newL2Link(handle uint16, write func([]byte) error) *l2Link {
	return &l2Link{handle: handle, write: write, chans: map[uint16]*l2Chan{}, nextCID: l2FirstDynCID,
		servers: map[uint16]func(*l2Chan) bool{}, logf: func(string, ...any) {}}
}

func (l *l2Link) sendPDU(cid uint16, payload []byte) error {
	pdu := binary.LittleEndian.AppendUint16(nil, uint16(len(payload)))
	pdu = binary.LittleEndian.AppendUint16(pdu, cid)
	return l.write(append(pdu, payload...))
}

func (l *l2Link) signal(code byte, data []byte) byte {
	l.sigID++
	if l.sigID == 0 {
		l.sigID = 1
	}
	l.reply(code, l.sigID, data)
	return l.sigID
}

func (l *l2Link) reply(code, id byte, data []byte) {
	cmd := []byte{code, id}
	cmd = binary.LittleEndian.AppendUint16(cmd, uint16(len(data)))
	if err := l.sendPDU(l2capCIDSignal, append(cmd, data...)); err != nil {
		l.logf("L2CAP signal 0x%02x: %v", code, err)
	}
}

func (l *l2Link) allocCID() uint16 {
	for {
		cid := l.nextCID
		l.nextCID++
		if l.nextCID == 0 {
			l.nextCID = l2FirstDynCID
		}
		if cid >= l2FirstDynCID && l.chans[cid] == nil {
			return cid
		}
	}
}

// Connect opens a channel to psm on the peer.
func (l *l2Link) Connect(psm uint16, ch *l2Chan) {
	ch.link, ch.psm, ch.outgoing = l, psm, true
	ch.local = l.allocCID()
	ch.outMTU = 672
	l.chans[ch.local] = ch
	data := binary.LittleEndian.AppendUint16(nil, psm)
	data = binary.LittleEndian.AppendUint16(data, ch.local)
	l.signal(l2sigConnReq, data)
}

func (l *l2Link) sendConfReq(ch *l2Chan) {
	data := binary.LittleEndian.AppendUint16(nil, ch.remote)
	data = binary.LittleEndian.AppendUint16(data, 0) // flags
	data = append(data, 0x01, 2)                     // option: MTU
	data = binary.LittleEndian.AppendUint16(data, l2OurMTU)
	l.signal(l2sigConfReq, data)
}

func (l *l2Link) maybeOpen(ch *l2Chan) {
	if ch.ourConfDone && ch.theirConfDone && !ch.open {
		ch.open = true
		if ch.onOpen != nil {
			ch.onOpen(ch)
		}
	}
}

func (l *l2Link) dropChan(ch *l2Chan, err error) {
	if l.chans[ch.local] != ch {
		return
	}
	delete(l.chans, ch.local)
	ch.open = false
	if ch.onClose != nil {
		ch.onClose(ch, err)
	}
}

// Closed tears every channel down (the ACL link went away).
func (l *l2Link) Closed() {
	for _, ch := range l.chans {
		l.dropChan(ch, errors.New("link lost"))
	}
}

// ReceiveACL takes one ACL packet's data with its packet-boundary flag.
func (l *l2Link) ReceiveACL(pb uint8, data []byte) {
	if pb == 0x02 || pb == 0x00 { // start of a PDU
		if len(data) < 4 {
			l.reasm, l.want = nil, 0
			return
		}
		want := int(binary.LittleEndian.Uint16(data)) + 4
		if want > l2MaxPDU+4 || len(data) > want {
			l.reasm, l.want = nil, 0
			return
		}
		l.reasm, l.want = append(l.reasm[:0], data...), want
	} else {
		if l.want == 0 || len(l.reasm)+len(data) > l.want {
			l.reasm, l.want = nil, 0
			return
		}
		l.reasm = append(l.reasm, data...)
	}
	if len(l.reasm) < l.want {
		return
	}
	pdu := l.reasm
	l.reasm, l.want = nil, 0
	cid := binary.LittleEndian.Uint16(pdu[2:4])
	payload := pdu[4:]
	if cid == l2capCIDSignal {
		l.receiveSignal(payload)
		return
	}
	if ch := l.chans[cid]; ch != nil && ch.open && ch.onData != nil {
		ch.onData(ch, append([]byte(nil), payload...))
	}
}

func (l *l2Link) receiveSignal(b []byte) {
	for len(b) >= 4 {
		code, id := b[0], b[1]
		n := int(binary.LittleEndian.Uint16(b[2:4]))
		if len(b) < 4+n {
			return
		}
		d := b[4 : 4+n]
		b = b[4+n:]
		l.handleSignal(code, id, d)
	}
}

func (l *l2Link) handleSignal(code, id byte, d []byte) {
	u16 := func(i int) uint16 {
		if len(d) < i+2 {
			return 0
		}
		return binary.LittleEndian.Uint16(d[i:])
	}
	switch code {
	case l2sigConnReq:
		psm, scid := u16(0), u16(2)
		ch := &l2Chan{link: l, psm: psm, remote: scid, outMTU: 672}
		result := uint16(l2NoPSM)
		if srv := l.servers[psm]; srv != nil && scid >= l2FirstDynCID {
			ch.local = l.allocCID()
			if srv(ch) {
				l.chans[ch.local] = ch
				result = 0
			} else {
				ch.local = 0
			}
		}
		rsp := binary.LittleEndian.AppendUint16(nil, ch.local)
		rsp = binary.LittleEndian.AppendUint16(rsp, scid)
		rsp = binary.LittleEndian.AppendUint16(rsp, result)
		rsp = binary.LittleEndian.AppendUint16(rsp, 0)
		l.reply(l2sigConnRsp, id, rsp)
		if result == 0 {
			l.sendConfReq(ch)
		}
	case l2sigConnRsp:
		dcid, scid, result := u16(0), u16(2), u16(4)
		ch := l.chans[scid]
		if ch == nil || !ch.outgoing {
			return
		}
		switch result {
		case 0:
			ch.remote = dcid
			l.sendConfReq(ch)
		case l2ConnPending:
		default:
			l.dropChan(ch, fmt.Errorf("L2CAP connection to PSM 0x%04x refused (%d)", ch.psm, result))
		}
	case l2sigConfReq:
		dcid, flags := u16(0), u16(2)
		ch := l.chans[dcid]
		if ch == nil {
			rej := binary.LittleEndian.AppendUint16([]byte{}, 0x0002) // invalid CID
			rej = binary.LittleEndian.AppendUint16(rej, dcid)
			rej = binary.LittleEndian.AppendUint16(rej, 0)
			l.reply(l2sigReject, id, rej)
			return
		}
		result := uint16(0)
		var bad []byte
		opts := d[min(4, len(d)):]
		for len(opts) >= 2 {
			t, n := opts[0], int(opts[1])
			if len(opts) < 2+n {
				break
			}
			v := opts[2 : 2+n]
			switch t & 0x7F {
			case 0x01: // MTU
				if n >= 2 {
					ch.outMTU = max(48, int(binary.LittleEndian.Uint16(v)))
				}
			case 0x02, 0x03, 0x05, 0x06, 0x07: // flush timeout, QoS, FCS, EFS, window: accepted as given
			case 0x04: // retransmission and flow control: only basic mode
				if n >= 1 && v[0] != 0 {
					result = 0x0001 // unacceptable parameters
					bad = append(bad, 0x04, 9, 0, 0, 0, 0, 0, 0, 0, 0, 0)
				}
			default:
				if t&0x80 == 0 {
					result = 0x0003 // unknown option
					bad = append(bad, t)
				}
			}
			opts = opts[2+n:]
		}
		rsp := binary.LittleEndian.AppendUint16(nil, ch.remote)
		rsp = binary.LittleEndian.AppendUint16(rsp, flags&1)
		rsp = binary.LittleEndian.AppendUint16(rsp, result)
		rsp = append(rsp, bad...)
		l.reply(l2sigConfRsp, id, rsp)
		if result == 0 && flags&1 == 0 {
			ch.theirConfDone = true
			l.maybeOpen(ch)
		}
	case l2sigConfRsp:
		scid, result := u16(0), u16(4)
		ch := l.chans[scid]
		if ch == nil {
			return
		}
		if result != 0 {
			l.dropChan(ch, fmt.Errorf("L2CAP configuration refused (%d)", result))
			ch.Close()
			return
		}
		ch.ourConfDone = true
		l.maybeOpen(ch)
	case l2sigDiscReq:
		dcid, scid := u16(0), u16(2)
		rsp := binary.LittleEndian.AppendUint16(nil, dcid)
		rsp = binary.LittleEndian.AppendUint16(rsp, scid)
		l.reply(l2sigDiscRsp, id, rsp)
		if ch := l.chans[dcid]; ch != nil {
			l.dropChan(ch, nil)
		}
	case l2sigDiscRsp:
		if ch := l.chans[u16(2)]; ch != nil {
			l.dropChan(ch, nil)
		}
	case l2sigEchoReq:
		l.reply(l2sigEchoRsp, id, d)
	case l2sigInfoReq:
		typ := u16(0)
		rsp := binary.LittleEndian.AppendUint16(nil, typ)
		switch typ {
		case 0x0001: // connectionless MTU
			rsp = binary.LittleEndian.AppendUint16(rsp, 0)
			rsp = binary.LittleEndian.AppendUint16(rsp, 672)
		case 0x0002: // extended features: fixed channels
			rsp = binary.LittleEndian.AppendUint16(rsp, 0)
			rsp = binary.LittleEndian.AppendUint32(rsp, 0x00000080)
		case 0x0003: // fixed channels: signalling only
			rsp = binary.LittleEndian.AppendUint16(rsp, 0)
			rsp = binary.LittleEndian.AppendUint64(rsp, 0x02)
		default:
			rsp = binary.LittleEndian.AppendUint16(rsp, 1) // not supported
		}
		l.reply(l2sigInfoRsp, id, rsp)
	case l2sigReject, l2sigInfoRsp, l2sigEchoRsp:
	default:
		l.reply(l2sigReject, id, []byte{0, 0}) // command not understood
	}
}
