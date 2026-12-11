//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"io"
	"sync"
	"testing"
	"time"
)

// recordingTransport keeps every packet the server writes to the controller.
type recordingTransport struct {
	mu      sync.Mutex
	written [][]byte
	notify  chan struct{}
}

func newRecordingTransport() *recordingTransport {
	return &recordingTransport{notify: make(chan struct{}, 64)}
}

func (r *recordingTransport) Read([]byte) (int, error) { select {} }
func (r *recordingTransport) Close() error             { return nil }
func (r *recordingTransport) Write(b []byte) (int, error) {
	r.mu.Lock()
	r.written = append(r.written, append([]byte(nil), b...))
	r.mu.Unlock()
	select {
	case r.notify <- struct{}{}:
	default:
	}
	return len(b), nil
}

// disconnectsFor returns the handles of the HCI Disconnect commands written so far.
func (r *recordingTransport) disconnectsFor() []uint16 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []uint16
	for _, pkt := range r.written {
		if len(pkt) >= 7 && pkt[0] == h4Command && binary.LittleEndian.Uint16(pkt[1:3]) == hciOpDisconnect {
			out = append(out, binary.LittleEndian.Uint16(pkt[4:6]))
		}
	}
	return out
}

func (r *recordingTransport) waitForDisconnect(t *testing.T, handle uint16) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		for _, h := range r.disconnectsFor() {
			if h == handle {
				return
			}
		}
		select {
		case <-r.notify:
		case <-deadline:
			t.Fatalf("no HCI disconnect for handle 0x%04x", handle)
		}
	}
}

func connectedTestServer(t *testing.T) (*HCIGATTServer, *recordingTransport, context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	transport := newRecordingTransport()
	srv := newHCIGATTServer(transport, bytes.Repeat([]byte{7}, 32), linuxWatch{}, "SB Watch", nil)
	srv.fipsOnly = true
	srv.runCtx = ctx
	connect := []byte{hciLESubConnComplete, 0x00, 0x40, 0x00}
	srv.handleHCIEvent(ctx, hciEvtLEMeta, connect)
	if !srv.connected || srv.connHandle != 0x40 {
		t.Fatalf("connection was not recorded: connected=%v handle=0x%04x", srv.connected, srv.connHandle)
	}
	return srv, transport, ctx
}

func aclStart(handle uint16, cid uint16, announced int, body []byte) (uint16, []byte) {
	data := binary.LittleEndian.AppendUint16(nil, uint16(announced))
	data = binary.LittleEndian.AppendUint16(data, cid)
	return handle, append(data, body...)
}

func TestL2CAPReassemblyRefusesOversizedPDU(t *testing.T) {
	srv, _, _ := connectedTestServer(t)

	handle, data := aclStart(0x40, l2capCIDATT, 60000, bytes.Repeat([]byte{1}, 200))
	srv.handleACLData(handle, data)
	if len(srv.l2capBuf) != 0 || srv.l2capWant != 0 {
		t.Fatalf("an oversized PDU was buffered: buf=%d want=%d", len(srv.l2capBuf), srv.l2capWant)
	}
	// The rest of the refused PDU arrives as continuation fragments.
	for range 2000 {
		srv.handleACLData(0x40|0x1000, bytes.Repeat([]byte{2}, 251))
	}
	if len(srv.l2capBuf) != 0 {
		t.Fatalf("continuation fragments of a refused PDU grew the buffer to %d bytes", len(srv.l2capBuf))
	}
}

func TestL2CAPContinuationWithoutStartIsIgnored(t *testing.T) {
	srv, _, _ := connectedTestServer(t)
	for range 2000 {
		srv.handleACLData(0x40|0x1000, bytes.Repeat([]byte{3}, 251))
	}
	if len(srv.l2capBuf) != 0 {
		t.Fatalf("unsolicited continuation fragments were buffered: %d bytes", len(srv.l2capBuf))
	}
}

func TestL2CAPReassemblyStillJoinsValidFragments(t *testing.T) {
	srv, transport, _ := connectedTestServer(t)
	mtuReq := []byte{attExchangeMTUReq, 247, 0}

	handle, first := aclStart(0x40, l2capCIDATT, len(mtuReq), mtuReq[:1])
	srv.handleACLData(handle, first)
	if srv.l2capWant != len(mtuReq) || len(srv.l2capBuf) != 1 {
		t.Fatalf("first fragment not buffered: want=%d buf=%d", srv.l2capWant, len(srv.l2capBuf))
	}
	srv.handleACLData(0x40|0x1000, mtuReq[1:])
	if srv.l2capWant != 0 || len(srv.l2capBuf) != 0 {
		t.Fatalf("complete PDU was not consumed: want=%d buf=%d", srv.l2capWant, len(srv.l2capBuf))
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	answered := false
	for _, pkt := range transport.written {
		if len(pkt) > 9 && pkt[0] == h4ACLData && pkt[9] == attExchangeMTURsp {
			answered = true
		}
	}
	if !answered {
		t.Fatal("the reassembled MTU request was not answered")
	}
}

func TestL2CAPOverlongFirstFragmentIsRefused(t *testing.T) {
	srv, _, _ := connectedTestServer(t)
	handle, data := aclStart(0x40, l2capCIDATT, 3, []byte{1, 2, 3, 4, 5, 6})
	srv.handleACLData(handle, data)
	if len(srv.l2capBuf) != 0 || srv.l2capWant != 0 {
		t.Fatalf("a PDU longer than announced was kept: buf=%d want=%d", len(srv.l2capBuf), srv.l2capWant)
	}
}

func TestUnauthenticatedPeerIsDroppedAfterTimeout(t *testing.T) {
	srv, _, _ := connectedTestServer(t)
	now := time.Now()
	if _, stale := srv.staleUnauthenticated(now.Add(bleAuthTimeout - time.Second)); stale {
		t.Fatal("peer dropped before the pairing deadline")
	}
	handle, stale := srv.staleUnauthenticated(now.Add(bleAuthTimeout + time.Second))
	if !stale || handle != 0x40 {
		t.Fatalf("silent peer not flagged: stale=%v handle=0x%04x", stale, handle)
	}

	srv.stateMu.Lock()
	srv.link.authenticated = true
	srv.stateMu.Unlock()
	if _, stale := srv.staleUnauthenticated(now.Add(time.Hour)); stale {
		t.Fatal("an authenticated phone must never be dropped by the pairing timer")
	}
}

func TestProvokingResetsDoesNotPostponeThePairingDeadline(t *testing.T) {
	srv, _, _ := connectedTestServer(t)
	srv.stateMu.Lock()
	srv.unauthSince = time.Now().Add(-20 * time.Second)
	before := srv.unauthSince
	srv.stateMu.Unlock()

	for range 10 {
		srv.handleATTPDU(0x40, []byte{attWriteReq, byte(gattHandleNotifyCCCD), 0x00, 0x01, 0x00})
	}
	srv.stateMu.Lock()
	after := srv.unauthSince
	srv.stateMu.Unlock()
	if !after.Equal(before) {
		t.Fatalf("CCCD writes moved the pairing deadline from %v to %v", before, after)
	}
}

func TestReauthenticationAfterAResetGetsAFreshDeadline(t *testing.T) {
	srv, _, _ := connectedTestServer(t)
	srv.stateMu.Lock()
	srv.unauthSince = time.Now().Add(-time.Hour)
	srv.link.authenticated = true
	srv.resetLinkLocked(time.Now())
	since := srv.unauthSince
	srv.stateMu.Unlock()
	if time.Since(since) > time.Second {
		t.Fatalf("a paired phone that restarts the handshake was given a stale deadline (%v ago)", time.Since(since))
	}
}

func TestSecondConnectionDoesNotDisplaceTheFirst(t *testing.T) {
	srv, transport, ctx := connectedTestServer(t)
	srv.stateMu.Lock()
	srv.link.authenticated = true
	srv.stateMu.Unlock()

	srv.handleHCIEvent(ctx, hciEvtLEMeta, []byte{hciLESubConnComplete, 0x00, 0x41, 0x00})

	srv.stateMu.Lock()
	handle, authenticated := srv.connHandle, srv.link.authenticated
	srv.stateMu.Unlock()
	if handle != 0x40 || !authenticated {
		t.Fatalf("second central displaced the session: handle=0x%04x authenticated=%v", handle, authenticated)
	}
	transport.waitForDisconnect(t, 0x41)
}

func TestRepeatedPairingFailuresDisconnectThePeer(t *testing.T) {
	srv, transport, _ := connectedTestServer(t)
	srv.stateMu.Lock()
	srv.notifying = true
	srv.stateMu.Unlock()

	garbage := binary.LittleEndian.AppendUint16(nil, 3)
	garbage = append(garbage, 0xAA, 0xBB, 0xCC)
	for i := range bleMaxAuthFailures {
		if got := transport.disconnectsFor(); len(got) != 0 {
			t.Fatalf("peer disconnected after only %d bad packets", i)
		}
		srv.handleSecureWrite(0x40, garbage)
	}
	transport.waitForDisconnect(t, 0x40)
}

func TestAuthenticatedPeerIsNotDisconnectedForABadPacket(t *testing.T) {
	srv, transport, _ := connectedTestServer(t)
	srv.stateMu.Lock()
	srv.notifying = true
	srv.stateMu.Unlock()
	garbage := binary.LittleEndian.AppendUint16(nil, 3)
	garbage = append(garbage, 0xAA, 0xBB, 0xCC)

	for range 3 * bleMaxAuthFailures {
		srv.stateMu.Lock()
		srv.link.authenticated = true
		srv.stateMu.Unlock()
		srv.handleSecureWrite(0x40, garbage)
	}
	time.Sleep(50 * time.Millisecond)
	if got := transport.disconnectsFor(); len(got) != 0 {
		t.Fatalf("an authenticated phone was disconnected: %v", got)
	}
}

var _ io.ReadWriteCloser = (*recordingTransport)(nil)

// panickingDevice makes the watch bridge blow up when the companion asks for
// the status, to prove the BLE server survives a bug behind it.
type panickingDevice struct{ linuxWatch }

func (panickingDevice) status() watchStatus { panic("device bug") }

func TestSecureLinkPanicBecomesARejectedPacket(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	transport := newRecordingTransport()
	srv := newHCIGATTServer(transport, bytes.Repeat([]byte{7}, 32), panickingDevice{}, "SB Watch", nil)
	srv.runCtx = ctx
	srv.handleHCIEvent(ctx, hciEvtLEMeta, []byte{hciLESubConnComplete, 0x00, 0x40, 0x00})

	// An authenticated link, so a status query reaches the panicking device.
	block, err := aes.NewCipher(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	srv.stateMu.Lock()
	srv.notifying = true
	srv.link = watchLink{send: gcm, receive: gcm, authenticated: true, version: 3, fipsOnly: true}
	srv.stateMu.Unlock()

	var header [wireHeader]byte
	header[0] = wireData
	var nonce [linkNonceSize]byte
	copy(nonce[4:], header[1:])
	sealed := gcm.Seal(append([]byte(nil), header[:]...), nonce[:], controlFrame{kind: msgQuery, seq: 5}.encode(), header[:])
	record := binary.LittleEndian.AppendUint16(nil, uint16(len(sealed)))
	record = append(record, sealed...)

	srv.handleSecureWrite(0x40, record) // must return, not crash

	done := make(chan struct{})
	go func() {
		srv.stateMu.Lock()
		srv.stateMu.Unlock()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stateMu stayed locked after a panic in the device")
	}
	srv.stateMu.Lock()
	stillAuthenticated := srv.link.authenticated
	srv.stateMu.Unlock()
	if stillAuthenticated {
		t.Fatal("a link whose dispatcher panicked must be reset, not kept")
	}
}

func TestGuardedStepSurvivesAPanic(t *testing.T) {
	srv := newHCIGATTServer(newRecordingTransport(), bytes.Repeat([]byte{7}, 32), linuxWatch{}, "SB Watch", nil)
	ran := false
	srv.guarded("test", func() { panic("boom") })
	srv.guarded("test", func() { ran = true })
	if !ran {
		t.Fatal("a panic stopped the following step")
	}
}

func FuzzBLEServerInput(f *testing.F) {
	f.Add([]byte{0, 0x40, 0x00, 4, 0, 4, 0, 2, 0xf7, 0})
	f.Add([]byte{1, attWriteReq, byte(gattHandleNotifyCCCD), 0, 1, 0})
	f.Add([]byte{2, 3, 0, 1, 2, 3})
	f.Add([]byte{3, hciEvtLEMeta, hciLESubConnComplete, 0, 0x41, 0})
	f.Add([]byte{3, hciEvtDisconnComplete, 0, 0x40, 0, 0x13})
	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		srv := newHCIGATTServer(newRecordingTransport(), bytes.Repeat([]byte{7}, 32), linuxWatch{}, "SB Watch", nil)
		srv.fipsOnly = true
		srv.runCtx = ctx
		srv.handleHCIEvent(ctx, hciEvtLEMeta, []byte{hciLESubConnComplete, 0x00, 0x40, 0x00})
		srv.stateMu.Lock()
		srv.notifying = true
		srv.stateMu.Unlock()

		// The input is a stream of steps: [op][len][len bytes].
		for len(data) >= 2 {
			op, n := data[0]%4, int(data[1])
			data = data[2:]
			if n > len(data) {
				n = len(data)
			}
			chunk := data[:n]
			data = data[n:]
			switch op {
			case 0:
				if len(chunk) >= 2 {
					srv.handleACLData(binary.LittleEndian.Uint16(chunk[:2]), chunk[2:])
				}
			case 1:
				if len(chunk) > 0 {
					srv.handleATTPDU(0x40, chunk)
				}
			case 2:
				srv.handleSecureWrite(0x40, chunk)
			case 3:
				if len(chunk) > 0 {
					srv.handleHCIEvent(ctx, chunk[0], chunk[1:])
				}
			}
			srv.stateMu.Lock()
			buffered, pending := len(srv.l2capBuf), len(srv.pending)
			srv.stateMu.Unlock()
			if buffered > maxL2CAPPDU {
				t.Fatalf("L2CAP buffer grew to %d bytes", buffered)
			}
			if pending > maxPacket+2+bleServerMaxMTU {
				t.Fatalf("secure-link buffer grew to %d bytes", pending)
			}
		}
	})
}
