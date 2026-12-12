//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"testing"
	"time"
)

// hciPhone is a phone talking ATT to the watch through a fake controller.
type hciPhone struct {
	t    *testing.T
	ctrl io.ReadWriter
	r    *bufio.Reader
}

func (p *hciPhone) send(att []byte) {
	l2cap := binary.LittleEndian.AppendUint16(nil, uint16(len(att)))
	l2cap = binary.LittleEndian.AppendUint16(l2cap, l2capCIDATT)
	l2cap = append(l2cap, att...)
	pkt := []byte{h4ACLData}
	pkt = binary.LittleEndian.AppendUint16(pkt, 0x0040)
	pkt = binary.LittleEndian.AppendUint16(pkt, uint16(len(l2cap)))
	_, _ = p.ctrl.Write(append(pkt, l2cap...))
}

// read returns the next ATT PDU the watch sends, answering HCI commands on the way.
func (p *hciPhone) read() []byte {
	for {
		pt, err := p.r.ReadByte()
		if err != nil {
			p.t.Fatalf("controller read: %v", err)
		}
		switch pt {
		case h4Command:
			var hdr [3]byte
			_, _ = io.ReadFull(p.r, hdr[:])
			params := make([]byte, int(hdr[2]))
			_, _ = io.ReadFull(p.r, params)
			_, _ = p.ctrl.Write([]byte{h4Event, hciEvtCmdComplete, 4, 1, hdr[0], hdr[1], 0x00})
		case h4ACLData:
			var hdr [4]byte
			_, _ = io.ReadFull(p.r, hdr[:])
			body := make([]byte, int(binary.LittleEndian.Uint16(hdr[2:4])))
			_, _ = io.ReadFull(p.r, body)
			return body[4:]
		}
	}
}

// write sends one pairing packet as a length-prefixed record in a Write Command.
func (p *hciPhone) write(packet []byte) {
	rec := binary.LittleEndian.AppendUint16(nil, uint16(len(packet)))
	rec = append(rec, packet...)
	p.send(append([]byte{attWriteCmd, byte(gattHandleWriteVal), 0x00}, rec...))
}

// notified returns the packet of the next notification (record prefix removed).
func (p *hciPhone) notified() []byte {
	ntf := p.read()
	if ntf[0] != attHandleValueNotify || binary.LittleEndian.Uint16(ntf[1:3]) != gattHandleNotifyVal {
		p.t.Fatalf("expected a notification, got %x", ntf)
	}
	return ntf[5:]
}

func startPairingServer(t *testing.T, hub *pairingHub, old []byte, keep func([]byte) error) (*HCIGATTServer, *hciPhone) {
	t.Helper()
	watchEnd, ctrlEnd := newPipePair()
	t.Cleanup(func() { watchEnd.Close(); ctrlEnd.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	srv := newHCIGATTServer(watchEnd, old, linuxWatch{}, "SB Watch", nil)
	srv.fipsOnly = true
	srv.attachPairing(hub, keep)
	go srv.Run(ctx)
	phone := &hciPhone{t: t, ctrl: ctrlEnd, r: bufio.NewReader(ctrlEnd)}
	for {
		pt, err := phone.r.ReadByte()
		if err != nil {
			t.Fatal(err)
		}
		if pt != h4Command {
			continue
		}
		var hdr [3]byte
		_, _ = io.ReadFull(phone.r, hdr[:])
		params := make([]byte, int(hdr[2]))
		_, _ = io.ReadFull(phone.r, params)
		_, _ = ctrlEnd.Write([]byte{h4Event, hciEvtCmdComplete, 4, 1, hdr[0], hdr[1], 0x00})
		if binary.LittleEndian.Uint16(hdr[0:2]) == hciOpLESetAdvEnable && len(params) == 1 && params[0] == 1 {
			break
		}
	}
	conn := make([]byte, 2+19)
	conn[0], conn[1], conn[2], conn[3] = h4Event, hciEvtLEMeta, 18, hciLESubConnComplete
	binary.LittleEndian.PutUint16(conn[5:7], 0x0040)
	_, _ = ctrlEnd.Write(conn)
	phone.send([]byte{attExchangeMTUReq, 247, 0})
	if rsp := phone.read(); rsp[0] != attExchangeMTURsp {
		t.Fatalf("no MTU response: %x", rsp)
	}
	phone.send([]byte{attWriteReq, byte(gattHandleNotifyCCCD), 0x00, 0x01, 0x00})
	if rsp := phone.read(); rsp[0] != attWriteRsp {
		t.Fatalf("no CCCD response: %x", rsp)
	}
	return srv, phone
}

// The whole thing through the GATT server: the phone pairs while the owner is
// slower than the phone, so the closing message leaves the watch on its own.
func TestPairingThroughTheGATTServer(t *testing.T) {
	dir := t.TempDir()
	old := bytes.Repeat([]byte{0x21}, 32)
	hub := newPairingHub()
	srv, phone := startPairingServer(t, hub, old, func(key []byte) error { return storeBLEPSK(dir, key) })
	hub.Open(0)

	p := newTestPhone(t)
	phone.write(p.req())
	p.onCommit(t, phone.notified())
	phone.write(p.nonce())
	if !p.onReveal(t, phone.notified()) {
		t.Fatal("the commitment did not hold over the air")
	}
	if got := hub.Status(); got.Phase != pairComparing || got.Code != p.code {
		t.Fatalf("watch %+v, phone %q", got, p.code)
	}
	phone.write(p.confirm()) // the phone's owner was quick; nothing may come back yet
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if hub.Status().Phase != pairComparing {
			t.Fatal("the watch moved on before its owner agreed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !bytes.Equal(srv.currentPSK(), old) {
		t.Fatal("the key changed before the owner agreed")
	}
	hub.Accept()
	done := phone.notified()
	if !p.checkDone(done) {
		t.Fatalf("the DONE that left the watch is wrong: %x", done)
	}
	if !bytes.Equal(srv.currentPSK(), p.psk) {
		t.Fatal("the running server did not take the new key")
	}
	if stored, _, err := loadOrCreateBLEPSK(dir); err != nil || !bytes.Equal(stored, p.psk) {
		t.Fatalf("the stored key is not the paired one: %x %v", stored, err)
	}
}

// A peer that connects without a handshake is dropped after bleAuthTimeout; a
// phone that is pairing is not, because the pairing window has its own limit.
func TestUnauthenticatedPeerIsNotDroppedWhilePairing(t *testing.T) {
	srv, _, _ := connectedTestServer(t)
	hub := newPairingHub()
	srv.attachPairing(hub, nil)
	later := time.Now().Add(bleAuthTimeout + time.Second)
	if _, stale := srv.staleUnauthenticated(later); !stale {
		t.Fatal("an idle unauthenticated peer must be dropped")
	}
	hub.Open(0)
	if _, stale := srv.staleUnauthenticated(later); stale {
		t.Fatal("a phone that is pairing was dropped by the unauthenticated-peer timer")
	}
	hub.Cancel()
	if _, stale := srv.staleUnauthenticated(later); !stale {
		t.Fatal("after the window the peer is dropped again")
	}
}
