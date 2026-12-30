//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"
)

// The NFC controller speaks NCI (NFC Forum, NFC Controller Interface 2.0):
// commands, responses, notifications and data in packets of a 3-byte header
// and up to 255 bytes. This is the small part a watch needs to be one
// contactless card (ISO-DEP over NFC-A, answered by this program), and
// nothing else: it never polls and never reads other cards.
//
// The antenna settings stay as the stock system left them inside the chip:
// nothing here writes them.

// nciPort is the packet device of the stock driver: one packet per read.
type nciPort interface {
	Power(on bool) error
	Write(p []byte) error
	// Read returns one packet, or nil when there is none yet.
	Read() ([]byte, error)
	Close() error
}

const (
	nciData = 0x00
	nciCmd  = 0x20
	nciRsp  = 0x40
	nciNtf  = 0x60

	nciReplyTimeout = 500 * time.Millisecond
	nciPollEvery    = 2 * time.Millisecond
	nciLinger       = 1500 * time.Millisecond
)

var errNCITimeout = errors.New("nfc: the controller did not answer")

type nciCard struct {
	port    nciPort
	sleep   func(time.Duration)
	now     func() time.Time
	credits int
	maxData int
	pending [][]byte // notifications that arrived while waiting for a response
}

func newNCICard(port nciPort) *nciCard {
	return &nciCard{port: port, sleep: time.Sleep, now: time.Now}
}

// next returns the next packet, or errNCITimeout.
func (n *nciCard) next(ctx context.Context, wait time.Duration) ([]byte, error) {
	if len(n.pending) > 0 {
		p := n.pending[0]
		n.pending = n.pending[1:]
		return p, nil
	}
	return n.receive(ctx, wait)
}

func (n *nciCard) receive(ctx context.Context, wait time.Duration) ([]byte, error) {
	for deadline := n.now().Add(wait); ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := n.port.Read()
		if err != nil {
			return nil, err
		}
		if p != nil {
			if len(p) < 3 || len(p) != 3+int(p[2]) {
				return nil, fmt.Errorf("nfc: malformed packet (%d bytes)", len(p))
			}
			return p, nil
		}
		if !n.now().Before(deadline) {
			return nil, errNCITimeout
		}
		n.sleep(nciPollEvery)
	}
}

// command sends one control command and returns its response's payload.
// Notifications met on the way are kept for next.
func (n *nciCard) command(ctx context.Context, gid, oid byte, payload ...byte) ([]byte, error) {
	if err := n.port.Write(append([]byte{nciCmd | gid, oid, byte(len(payload))}, payload...)); err != nil {
		return nil, fmt.Errorf("nfc: command %x/%x: %w", gid, oid, err)
	}
	for deadline := n.now().Add(nciReplyTimeout); n.now().Before(deadline); {
		p, err := n.receive(ctx, deadline.Sub(n.now()))
		if err != nil {
			return nil, fmt.Errorf("nfc: command %x/%x: %w", gid, oid, err)
		}
		if p[0] == nciRsp|gid && p[1] == oid {
			if len(p) < 4 || p[3] != 0 {
				return nil, fmt.Errorf("nfc: command %x/%x refused: % x", gid, oid, p[3:])
			}
			return p[3:], nil
		}
		if p[0]&0xE0 == nciNtf && len(n.pending) < 32 {
			n.pending = append(n.pending, p)
		}
	}
	return nil, fmt.Errorf("nfc: command %x/%x: %w", gid, oid, errNCITimeout)
}

// start brings the controller from power-off to answering as a card.
func (n *nciCard) start(ctx context.Context) error {
	if err := n.port.Power(false); err != nil {
		return err
	}
	n.sleep(20 * time.Millisecond)
	if err := n.port.Power(true); err != nil {
		return err
	}
	n.sleep(20 * time.Millisecond)
	steps := []struct {
		name     string
		gid, oid byte
		payload  []byte
	}{
		{"reset", 0, 0x00, []byte{0x00}}, // keep the stored configuration
		{"init", 0, 0x01, []byte{0x00, 0x00}},
		// ISO-DEP frames, when listening, are unwrapped by the controller.
		{"map", 1, 0x00, []byte{1, 0x04, 0x02, 0x02}},
		// NFC-A: ISO-DEP card, with a random identifier at every contact.
		{"config", 0, 0x02, []byte{2, 0x32, 1, 0x20, 0x33, 0}},
		// Everything goes to this program and nothing to the secure element,
		// and only while it runs: technology A, then the ISO-DEP protocol.
		{"routing", 1, 0x01, []byte{0, 2, 0x00, 3, 0x00, 0x01, 0x00, 0x01, 3, 0x00, 0x01, 0x04}},
		{"listen", 1, 0x03, []byte{1, 0x80, 0x01}},
	}
	for _, s := range steps {
		if _, err := n.command(ctx, s.gid, s.oid, s.payload...); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
		if s.name == "reset" {
			// NCI 2.0 says it again as a notification; init must come after.
			if err := n.awaitReset(ctx); err != nil {
				return fmt.Errorf("reset: %w", err)
			}
		}
	}
	return nil
}

func (n *nciCard) awaitReset(ctx context.Context) error {
	for deadline := n.now().Add(nciReplyTimeout); n.now().Before(deadline); {
		p, err := n.next(ctx, deadline.Sub(n.now()))
		if err != nil {
			return err
		}
		if p[0] == nciNtf && p[1] == 0x00 {
			n.pending = nil
			return nil
		}
	}
	return errNCITimeout
}

// send answers the terminal, in pieces if the controller asks for it.
func (n *nciCard) send(ctx context.Context, answer []byte) error {
	limit := n.maxData
	if limit <= 0 || limit > 255 {
		limit = 255
	}
	for {
		piece := answer[:min(limit, len(answer))]
		answer = answer[len(piece):]
		for deadline := n.now().Add(nciReplyTimeout); n.credits == 0; {
			p, err := n.receive(ctx, deadline.Sub(n.now()))
			if err != nil {
				return err
			}
			if !n.noteCredits(p) {
				n.pending = append(n.pending, p)
				if p[0] == nciNtf|1 && p[1] == 0x06 {
					return errors.New("nfc: the terminal left")
				}
			}
		}
		n.credits--
		header := []byte{nciData, 0x00, byte(len(piece))}
		if len(answer) > 0 {
			header[0] |= 0x10 // more follows
		}
		if err := n.port.Write(append(header, piece...)); err != nil {
			return err
		}
		if len(answer) == 0 {
			return nil
		}
	}
}

func (n *nciCard) noteCredits(p []byte) bool {
	if p[0] != nciNtf || p[1] != 0x06 {
		return false
	}
	for i := 4; i+1 < len(p); i += 2 {
		if p[i] == 0 { // the RF connection
			n.credits += int(p[i+1])
		}
	}
	return true
}

// activation reads the two numbers we need out of RF_INTF_ACTIVATED_NTF and
// checks that a terminal selected us as an ISO-DEP card.
func (n *nciCard) activation(p []byte) error {
	body := p[3:]
	if len(body) < 7 {
		return errors.New("nfc: short activation")
	}
	if body[1] != 0x02 || body[2] != 0x04 || body[3] != 0x80 {
		return fmt.Errorf("nfc: activated as interface %#x protocol %#x mode %#x", body[1], body[2], body[3])
	}
	n.maxData, n.credits = int(body[4]), int(body[5])
	return nil
}

// serve answers terminals until one has read the card, or ctx ends. newCard is
// called for every contact.
//
// The last piece of the link is still on its way out of the chip when it has
// been read, and some terminals read the card twice: the contact goes on for
// nciLinger, or until the wearer moves away.
func (n *nciCard) serve(ctx context.Context, newCard func() *type4Card) error {
	var card *type4Card
	var command []byte
	var doneAt time.Time
	for {
		if !doneAt.IsZero() && n.now().Sub(doneAt) >= nciLinger {
			return nil
		}
		p, err := n.next(ctx, 100*time.Millisecond)
		if errors.Is(err, errNCITimeout) {
			continue
		}
		if err != nil && !doneAt.IsZero() {
			return nil // the terminal has the link: whatever comes now changes nothing
		}
		if err != nil {
			return err
		}
		switch {
		case p[0] == nciNtf|1 && p[1] == 0x05: // activated
			card, command = nil, nil
			if !doneAt.IsZero() {
				return nil // a new contact would sign a second payment
			}
			if err := n.activation(p); err == nil {
				card = newCard()
			}
		case p[0] == nciNtf|1 && p[1] == 0x06: // deactivated
			if !doneAt.IsZero() {
				return nil
			}
			card, command = nil, nil
			if len(p) > 3 && p[3] == 0x00 { // back to idle: listen again
				if _, err := n.command(ctx, 1, 0x03, 1, 0x80, 0x01); err != nil {
					return err
				}
			}
		case n.noteCredits(p):
		case p[0] == nciNtf && p[1] == 0x00:
			return errors.New("nfc: the controller restarted")
		case p[0]&0xEF == nciData:
			if card == nil || len(command)+len(p)-3 > 512 {
				command = nil
				continue
			}
			command = append(command, p[3:]...)
			if p[0]&0x10 != 0 {
				continue
			}
			answer := card.Handle(command)
			command = nil
			if err := n.send(ctx, answer); err != nil {
				if !doneAt.IsZero() {
					return nil
				}
				if ctx.Err() != nil {
					return err
				}
				card = nil // this contact is over; wait for the next
				continue
			}
			if card.Done() && doneAt.IsZero() {
				doneAt = n.now()
			}
		}
	}
}

// ---- the stock driver ------------------------------------------------------

const (
	sn220Device = "/dev/sn220"
	sn220SetPwr = 0x4004E901 // _IOW(0xE9, 0x01, uint32_t)
	sn220Off    = 0
	sn220On     = 1
)

// sn220Port is /dev/sn220 of sn220_i2c.ko. It is read without blocking: the
// driver has no poll, and a blocked read could not be ended.
type sn220Port struct{ fd int }

func openSN220() (nciPort, error) {
	fd, err := syscall.Open(sn220Device, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", sn220Device, err)
	}
	return &sn220Port{fd}, nil
}

func (s *sn220Port) Power(on bool) error {
	arg := uintptr(sn220Off)
	if on {
		arg = sn220On
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(s.fd), sn220SetPwr, arg); errno != 0 {
		return fmt.Errorf("nfc power %v: %w", on, errno)
	}
	return nil
}

func (s *sn220Port) Write(p []byte) error {
	var err error
	for try := 0; try < 5; try++ { // the chip naps between packets: the first write wakes it
		var n int
		if n, err = syscall.Write(s.fd, p); err == nil && n == len(p) {
			return nil
		} else if err == nil {
			return fmt.Errorf("nfc: wrote %d of %d bytes", n, len(p))
		}
		time.Sleep(5 * time.Millisecond)
	}
	return err
}

func (s *sn220Port) Read() ([]byte, error) {
	head := make([]byte, 3)
	n, err := syscall.Read(s.fd, head)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) || (err == nil && n == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if n != 3 {
		return nil, fmt.Errorf("nfc: read %d header bytes", n)
	}
	if head[2] == 0 {
		return head, nil
	}
	body := make([]byte, head[2])
	for try := 0; try < 50; try++ {
		n, err = syscall.Read(s.fd, body)
		if err == nil && n == len(body) {
			return append(head, body...), nil
		}
		if err != nil && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			return nil, err
		}
		time.Sleep(time.Millisecond)
	}
	return nil, errors.New("nfc: the rest of a packet never came")
}

func (s *sn220Port) Close() error { return syscall.Close(s.fd) }
