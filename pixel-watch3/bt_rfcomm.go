package main

import (
	"errors"
	"fmt"
)

// RFCOMM (Bluetooth RFCOMM 1.2, on ETSI TS 07.10): serial channels over one
// L2CAP channel. The watch runs the Hands-Free AT channel on it, as the side
// that opened the session or the one that accepted it, with credit-based
// flow control as every phone uses.

const (
	rfcSABM = 0x2F
	rfcUA   = 0x63
	rfcDM   = 0x0F
	rfcDISC = 0x43
	rfcUIH  = 0xEF
	rfcPF   = 0x10

	rfcMccPN   = 0x20
	rfcMccMSC  = 0x38
	rfcMccRPN  = 0x24
	rfcMccRLS  = 0x14
	rfcMccTest = 0x08
	rfcMccNSC  = 0x04
	rfcMccFCon = 0x28
	rfcMccFOff = 0x18

	rfcMaxFrame       = 127 // N1: AT commands are short
	rfcInitialCredits = 7
	rfcLowCredits     = 2
	rfcMaxQueued      = 64
)

// rfcFCSTable is the reversed CRC-8 of TS 07.10 (polynomial x^8+x^2+x+1).
var rfcFCSTable = func() [256]byte {
	var t [256]byte
	for i := 0; i < 256; i++ {
		c := byte(i)
		for j := 0; j < 8; j++ {
			if c&1 != 0 {
				c = c>>1 ^ 0xE0
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return t
}()

func rfcFCS(b []byte) byte {
	fcs := byte(0xFF)
	for _, c := range b {
		fcs = rfcFCSTable[fcs^c]
	}
	return 0xFF - fcs
}

func rfcFCSOK(b []byte, fcs byte) bool {
	f := byte(0xFF)
	for _, c := range b {
		f = rfcFCSTable[f^c]
	}
	return rfcFCSTable[f^fcs] == 0xCF
}

// rfcDLC is one channel.
type rfcDLC struct {
	dlci      uint8
	open      bool
	txCredits int
	rxCredits int
	credits   bool // credit-based flow control negotiated
	queue     [][]byte
	mtu       int
	onData    func([]byte)
	onOpen    func()
	onClose   func()
	pnDone    bool
	mscSent   bool
	wantOpen  bool // we sent SABM
}

// rfcSession is the multiplexer over one L2CAP channel.
type rfcSession struct {
	send      func([]byte) error // one RFCOMM frame per L2CAP SDU
	initiator bool               // this side sent SABM on DLCI 0
	open      bool               // DLCI 0 is up
	dlcs      map[uint8]*rfcDLC
	// accept is asked about a DLC the peer opens; it returns the callbacks.
	accept  func(channel uint8) *rfcDLC
	pending []*rfcDLC // DLCs to open once DLCI 0 is up
	logf    func(format string, args ...any)
}

func newRFCSession(send func([]byte) error, initiator bool) *rfcSession {
	return &rfcSession{send: send, initiator: initiator, dlcs: map[uint8]*rfcDLC{}, logf: func(string, ...any) {}}
}

// cr is the C/R bit of a frame: commands from the initiator and responses
// from the responder carry 1.
func (s *rfcSession) cr(command bool) byte {
	if command == s.initiator {
		return 2
	}
	return 0
}

func (s *rfcSession) frame(dlci uint8, control byte, command bool, credits int, info []byte) []byte {
	addr := dlci<<2 | s.cr(command) | 1
	out := []byte{addr, control}
	if len(info) > 127 {
		out = append(out, byte(len(info)<<1), byte(len(info)>>7))
	} else {
		out = append(out, byte(len(info)<<1|1))
	}
	if credits >= 0 {
		out = append(out, byte(credits))
	}
	out = append(out, info...)
	var fcs byte
	if control&^rfcPF == rfcUIH {
		fcs = rfcFCS(out[:2])
	} else {
		fcs = rfcFCS(out[:3])
	}
	return append(out, fcs)
}

func (s *rfcSession) sendFrame(dlci uint8, control byte, command bool, credits int, info []byte) error {
	return s.send(s.frame(dlci, control, command, credits, info))
}

// Start opens the multiplexer (initiator side).
func (s *rfcSession) Start() error {
	return s.sendFrame(0, rfcSABM|rfcPF, true, -1, nil)
}

// dlciFor is the DLCI for a server channel opened from this side.
func (s *rfcSession) dlciFor(channel uint8) uint8 {
	d := channel << 1
	if !s.initiator {
		d |= 1
	}
	return d
}

// Connect opens a DLC to the peer's server channel.
func (s *rfcSession) Connect(channel uint8, d *rfcDLC) error {
	if channel == 0 || channel > 30 {
		return fmt.Errorf("RFCOMM channel %d out of range", channel)
	}
	d.dlci, d.wantOpen = s.dlciFor(channel), true
	s.dlcs[d.dlci] = d
	if !s.open {
		s.pending = append(s.pending, d)
		return nil
	}
	return s.sendPN(d, true)
}

func (s *rfcSession) sendPN(d *rfcDLC, command bool) error {
	cl := byte(0xF0) // credit-based flow control: request
	if !command {
		cl = 0xE0 // and its acceptance
	}
	k := byte(rfcInitialCredits)
	d.rxCredits = rfcInitialCredits
	pn := []byte{d.dlci, cl, 0, 0, byte(rfcMaxFrame), 0, 0, k}
	return s.mcc(rfcMccPN, command, pn)
}

func (s *rfcSession) mcc(kind byte, command bool, value []byte) error {
	t := kind<<2 | 1
	if command {
		t |= 2
	}
	info := append([]byte{t, byte(len(value)<<1 | 1)}, value...)
	return s.sendFrame(0, rfcUIH, true, -1, info)
}

// Write sends data on an open DLC, queueing it while the peer gives no credit.
func (s *rfcSession) Write(d *rfcDLC, data []byte) error {
	if !d.open {
		return errors.New("RFCOMM channel not open")
	}
	for len(data) > 0 {
		n := min(len(data), max(1, min(d.mtu, rfcMaxFrame)))
		if len(d.queue) >= rfcMaxQueued {
			return errors.New("RFCOMM queue full")
		}
		d.queue = append(d.queue, append([]byte(nil), data[:n]...))
		data = data[n:]
	}
	return s.flush(d)
}

func (s *rfcSession) flush(d *rfcDLC) error {
	for len(d.queue) > 0 && (!d.credits || d.txCredits > 0) {
		chunk := d.queue[0]
		credits := -1
		control := byte(rfcUIH)
		if d.credits {
			d.txCredits--
			if give := s.creditGrant(d); give > 0 {
				credits, control = give, rfcUIH|rfcPF
			}
		}
		if err := s.sendFrame(d.dlci, control, true, credits, chunk); err != nil {
			return err
		}
		d.queue = d.queue[1:]
	}
	return nil
}

// creditGrant tops the peer's credits back up when they run low.
func (s *rfcSession) creditGrant(d *rfcDLC) int {
	if d.rxCredits > rfcLowCredits {
		return 0
	}
	give := rfcInitialCredits - d.rxCredits
	d.rxCredits += give
	return give
}

// Close sends DISC on a DLC.
func (s *rfcSession) Close(d *rfcDLC) error {
	if !d.open {
		return nil
	}
	return s.sendFrame(d.dlci, rfcDISC|rfcPF, true, -1, nil)
}

// Receive handles one RFCOMM frame from the L2CAP channel.
func (s *rfcSession) Receive(b []byte) error {
	if len(b) < 4 {
		return errors.New("short RFCOMM frame")
	}
	addr, control := b[0], b[1]
	dlci := addr >> 2
	pos := 2
	length := int(b[2] >> 1)
	if b[2]&1 == 0 {
		if len(b) < 5 {
			return errors.New("short RFCOMM frame")
		}
		length |= int(b[3]) << 7
		pos = 4
	} else {
		pos = 3
	}
	kind := control &^ rfcPF
	pf := control&rfcPF != 0
	headerForFCS := b[:pos]
	if kind == rfcUIH {
		headerForFCS = b[:2]
	}
	credits := 0
	if kind == rfcUIH && pf && dlci != 0 {
		if len(b) < pos+1 {
			return errors.New("short RFCOMM frame")
		}
		credits = int(b[pos])
		pos++
	}
	if len(b) != pos+length+1 {
		return fmt.Errorf("RFCOMM length %d does not match frame of %d bytes", length, len(b))
	}
	if !rfcFCSOK(headerForFCS, b[len(b)-1]) {
		return errors.New("RFCOMM FCS mismatch")
	}
	info := b[pos : pos+length]
	switch kind {
	case rfcSABM:
		if dlci == 0 {
			s.open = true
			return s.sendFrame(0, rfcUA|rfcPF, false, -1, nil)
		}
		d := s.dlcs[dlci]
		if d == nil && s.accept != nil {
			if d = s.accept(dlci >> 1); d != nil {
				d.dlci = dlci
				s.dlcs[dlci] = d
			}
		}
		if d == nil {
			return s.sendFrame(dlci, rfcDM|rfcPF, false, -1, nil)
		}
		if err := s.sendFrame(dlci, rfcUA|rfcPF, false, -1, nil); err != nil {
			return err
		}
		s.dlcOpened(d)
	case rfcUA:
		if dlci == 0 {
			if !s.open {
				s.open = true
				for _, d := range s.pending {
					if err := s.sendPN(d, true); err != nil {
						return err
					}
				}
				s.pending = nil
			}
			return nil
		}
		if d := s.dlcs[dlci]; d != nil {
			if d.open {
				// The answer to our DISC.
				s.dlcClosed(d)
			} else if d.wantOpen {
				s.dlcOpened(d)
			}
		}
	case rfcDM:
		if d := s.dlcs[dlci]; d != nil {
			s.dlcClosed(d)
		}
	case rfcDISC:
		if err := s.sendFrame(dlci, rfcUA|rfcPF, false, -1, nil); err != nil {
			return err
		}
		if dlci == 0 {
			s.open = false
			for _, d := range s.dlcs {
				s.dlcClosed(d)
			}
			return nil
		}
		if d := s.dlcs[dlci]; d != nil {
			s.dlcClosed(d)
		}
	case rfcUIH:
		if dlci == 0 {
			return s.receiveMCC(info)
		}
		d := s.dlcs[dlci]
		if d == nil || !d.open {
			return nil
		}
		if d.credits {
			d.txCredits += credits
			if len(info) > 0 {
				d.rxCredits--
			}
		}
		if len(info) > 0 && d.onData != nil {
			d.onData(info)
		}
		if d.credits && d.rxCredits <= rfcLowCredits && len(d.queue) == 0 {
			// Nothing to piggyback the credits on: an empty frame carries them.
			if give := s.creditGrant(d); give > 0 {
				if err := s.sendFrame(d.dlci, rfcUIH|rfcPF, true, give, nil); err != nil {
					return err
				}
			}
		}
		return s.flush(d)
	}
	return nil
}

func (s *rfcSession) dlcOpened(d *rfcDLC) {
	if d.open {
		return
	}
	d.open = true
	if d.mtu == 0 {
		d.mtu = rfcMaxFrame
	}
	// Modem status: ready (RTC, RTR, DV), as every serial port says.
	_ = s.mcc(rfcMccMSC, true, []byte{d.dlci<<2 | 3, 0x8D})
	d.mscSent = true
	if d.onOpen != nil {
		d.onOpen()
	}
}

func (s *rfcSession) dlcClosed(d *rfcDLC) {
	delete(s.dlcs, d.dlci)
	wasOpen := d.open
	d.open = false
	if (wasOpen || d.wantOpen) && d.onClose != nil {
		d.onClose()
	}
}

func (s *rfcSession) receiveMCC(info []byte) error {
	if len(info) < 2 {
		return errors.New("short RFCOMM control message")
	}
	t := info[0]
	kind, command := t>>2, t&2 != 0
	n := int(info[1] >> 1)
	if len(info) < 2+n {
		return errors.New("short RFCOMM control message")
	}
	v := info[2 : 2+n]
	switch kind {
	case rfcMccPN:
		if len(v) < 8 {
			return errors.New("short PN")
		}
		dlci := v[0] & 0x3F
		cl := v[1] & 0xF0
		mtu := int(v[4]) | int(v[5])<<8
		k := int(v[7] & 7)
		d := s.dlcs[dlci]
		if command {
			if d == nil && s.accept != nil {
				if d = s.accept(dlci >> 1); d != nil {
					d.dlci = dlci
					s.dlcs[dlci] = d
				}
			}
			if d == nil {
				return s.sendFrame(dlci, rfcDM|rfcPF, false, -1, nil)
			}
			d.mtu = min(mtu, rfcMaxFrame)
			if mtu == 0 {
				d.mtu = rfcMaxFrame
			}
			d.credits = cl == 0xF0
			if d.credits {
				d.txCredits = k
			}
			d.pnDone = true
			resp := append([]byte(nil), v[:8]...)
			if d.credits {
				resp[1] = 0xE0
				resp[7] = rfcInitialCredits
				d.rxCredits = rfcInitialCredits
			} else {
				resp[1] = 0
			}
			resp[4], resp[5] = byte(d.mtu), byte(d.mtu>>8)
			return s.mcc(rfcMccPN, false, resp)
		}
		if d == nil {
			return nil
		}
		d.mtu = min(max(mtu, 1), rfcMaxFrame)
		d.credits = cl == 0xE0
		if d.credits {
			d.txCredits = k
		} else {
			d.rxCredits = 0
		}
		d.pnDone = true
		return s.sendFrame(d.dlci, rfcSABM|rfcPF, true, -1, nil)
	case rfcMccMSC:
		if command {
			return s.mcc(rfcMccMSC, false, append([]byte(nil), v...))
		}
	case rfcMccRPN:
		if command {
			resp := append([]byte(nil), v...)
			if len(resp) == 1 {
				// A query: the defaults (9600 8N1, no flow control).
				resp = append(resp, 0x03, 0x03, 0x00, 0x00, 0x11, 0x13, 0xFF, 0x3F)
			}
			return s.mcc(rfcMccRPN, false, resp)
		}
	case rfcMccRLS, rfcMccTest:
		if command {
			return s.mcc(kind, false, append([]byte(nil), v...))
		}
	case rfcMccFCon, rfcMccFOff:
		if command {
			return s.mcc(kind, false, nil)
		}
	case rfcMccNSC:
	default:
		if command {
			return s.mcc(rfcMccNSC, false, []byte{t})
		}
	}
	return nil
}
