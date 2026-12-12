//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

type pipeTransport struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p *pipeTransport) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipeTransport) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeTransport) Close() error {
	_ = p.r.Close()
	return p.w.Close()
}

func newPipePair() (*pipeTransport, *pipeTransport) {
	r1, w1 := io.Pipe()
	r2, w2 := io.Pipe()
	return &pipeTransport{r: r1, w: w2}, &pipeTransport{r: r2, w: w1}
}

func TestParseLPMetadataSyntheticSuper(t *testing.T) {
	super := make([]byte, 49152)
	// Primary geometry at 4096, backup geometry at 8192
	binary.LittleEndian.PutUint32(super[4096:4100], lpGeometryMagic)
	binary.LittleEndian.PutUint32(super[4096+40:4096+44], 16384) // metadata_max_size
	binary.LittleEndian.PutUint32(super[4096+44:4096+48], 2)     // slot_count
	binary.LittleEndian.PutUint32(super[8192:8196], lpGeometryMagic)

	// Primary metadata header slot 0 at offset 12288
	hdr := super[12288:]
	binary.LittleEndian.PutUint32(hdr[0:4], lpHeaderMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], 128)  // header_size
	binary.LittleEndian.PutUint32(hdr[44:48], 512) // tables_size
	// Partitions desc at offset 80: 2 entries * 52 bytes
	binary.LittleEndian.PutUint32(hdr[80:84], 0)
	binary.LittleEndian.PutUint32(hdr[84:88], 2)
	binary.LittleEndian.PutUint32(hdr[88:92], 52)
	// Extents desc at offset 92: 2 entries * 24 bytes at table offset 128
	binary.LittleEndian.PutUint32(hdr[92:96], 128)
	binary.LittleEndian.PutUint32(hdr[96:100], 2)
	binary.LittleEndian.PutUint32(hdr[100:104], 24)

	tables := hdr[128:]
	copy(tables[0:36], "vendor_dlkm_b")
	binary.LittleEndian.PutUint32(tables[40:44], 0)
	binary.LittleEndian.PutUint32(tables[44:48], 1)

	copy(tables[52:88], "vendor_b")
	binary.LittleEndian.PutUint32(tables[52+40:52+44], 1)
	binary.LittleEndian.PutUint32(tables[52+44:52+48], 1)

	// Extent 0: 100 sectors starting at sector 2048
	binary.LittleEndian.PutUint64(tables[128:136], 100)
	binary.LittleEndian.PutUint32(tables[136:140], 0)
	binary.LittleEndian.PutUint64(tables[140:148], 2048)

	// Extent 1: 400 sectors starting at sector 4096
	binary.LittleEndian.PutUint64(tables[152:160], 400)
	binary.LittleEndian.PutUint32(tables[160:164], 0)
	binary.LittleEndian.PutUint64(tables[164:172], 4096)

	path := filepath.Join(t.TempDir(), "super.img")
	if err := os.WriteFile(path, super, 0o600); err != nil {
		t.Fatal(err)
	}
	exts, err := parseLPMetadata(path)
	if err != nil {
		t.Fatalf("parseLPMetadata failed: %v", err)
	}
	if len(exts) != 2 || exts[0].Name != "vendor_dlkm_b" || exts[0].OffsetBytes != 2048*512 || exts[0].SizeBytes != 100*512 {
		t.Fatalf("unexpected extents: %+v", exts)
	}
	if exts[1].Name != "vendor_b" || exts[1].OffsetBytes != 4096*512 || exts[1].SizeBytes != 400*512 {
		t.Fatalf("unexpected second extent: %+v", exts[1])
	}
}

func TestBCMDownloadHCD(t *testing.T) {
	hostEnd, chipEnd := newPipePair()
	defer hostEnd.Close()
	defer chipEnd.Close()

	// Build 2 synthetic HCD records
	var hcd []byte
	hcd = binary.LittleEndian.AppendUint16(hcd, 0xFC4C)
	hcd = append(hcd, 2, 0xAA, 0xBB)
	hcd = binary.LittleEndian.AppendUint16(hcd, 0xFC4E)
	hcd = append(hcd, 4, 0xFF, 0xFF, 0xFF, 0xFF)

	go func() {
		r := bufio.NewReader(chipEnd)
		for range 2 {
			pt, err := r.ReadByte()
			if err != nil || pt != h4Command {
				return
			}
			var hdr [3]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return
			}
			params := make([]byte, int(hdr[2]))
			if _, err := io.ReadFull(r, params); err != nil {
				return
			}
			// Reply with HCI Command Complete (0x0E)
			evt := []byte{h4Event, hciEvtCmdComplete, 4, 1, hdr[0], hdr[1], 0x00}
			_, _ = chipEnd.Write(evt)
		}
	}()

	n, lastOp, err := bcmDownloadHCD(hostEnd, bufio.NewReader(hostEnd), hcd)
	if err != nil || n != 2 || lastOp != 0xFC4E {
		t.Fatalf("bcmDownloadHCD n=%d lastOp=0x%04x err=%v", n, lastOp, err)
	}
}

func TestHCIGATTServerEndToEndV2X25519(t *testing.T) {
	watchEnd, ctrlEnd := newPipePair()
	defer watchEnd.Close()
	defer ctrlEnd.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rt := newOSRuntime(ctx, "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.clock.allowSysSet = true
	rt.clock.setSystemClk = func(time.Time) error { return nil }
	bridge := newOSWatchBridge(rt, true)
	psk := bytes.Repeat([]byte{0x42}, 32)

	srv := newHCIGATTServer(watchEnd, psk, bridge, "SB Watch", rt.logs)
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(ctx)
	}()

	ctrlReader := bufio.NewReader(ctrlEnd)
	readACLATT := func() []byte {
		for {
			pt, err := ctrlReader.ReadByte()
			if err != nil {
				t.Fatalf("ctrl read: %v", err)
			}
			if pt == h4Command {
				var hdr [3]byte
				_, _ = io.ReadFull(ctrlReader, hdr[:])
				p := make([]byte, int(hdr[2]))
				_, _ = io.ReadFull(ctrlReader, p)
				_, _ = ctrlEnd.Write([]byte{h4Event, hciEvtCmdComplete, 4, 1, hdr[0], hdr[1], 0x00})
				continue
			}
			if pt == h4ACLData {
				var hdr [4]byte
				_, _ = io.ReadFull(ctrlReader, hdr[:])
				dlen := int(binary.LittleEndian.Uint16(hdr[2:4]))
				body := make([]byte, dlen)
				_, _ = io.ReadFull(ctrlReader, body)
				return body[4:] // strip L2CAP len(2) + CID(2)
			}
		}
	}

	// Drain initial 7 advertising setup commands and reply Command Complete.
	advEnabled := false
	for !advEnabled {
		pt, err := ctrlReader.ReadByte()
		if err != nil {
			t.Fatalf("read adv cmd: %v", err)
		}
		if pt != h4Command {
			continue
		}
		var hdr [3]byte
		_, _ = io.ReadFull(ctrlReader, hdr[:])
		p := make([]byte, int(hdr[2]))
		_, _ = io.ReadFull(ctrlReader, p)
		op := binary.LittleEndian.Uint16(hdr[0:2])
		_, _ = ctrlEnd.Write([]byte{h4Event, hciEvtCmdComplete, 4, 1, hdr[0], hdr[1], 0x00})
		if op == hciOpLESetAdvEnable && len(p) == 1 && p[0] == 1 {
			advEnabled = true
		}
	}

	// Simulate LE Connection Complete (handle = 0x0040)
	connEvt := make([]byte, 2+19)
	connEvt[0] = h4Event
	connEvt[1] = hciEvtLEMeta
	connEvt[2] = 18
	connEvt[3] = hciLESubConnComplete
	connEvt[4] = 0x00 // status ok
	binary.LittleEndian.PutUint16(connEvt[5:7], 0x0040)
	_, _ = ctrlEnd.Write(connEvt)

	sendATT := func(attPDU []byte) {
		l2cap := make([]byte, 4+len(attPDU))
		binary.LittleEndian.PutUint16(l2cap[0:2], uint16(len(attPDU)))
		binary.LittleEndian.PutUint16(l2cap[2:4], l2capCIDATT)
		copy(l2cap[4:], attPDU)
		pkt := make([]byte, 5+len(l2cap))
		pkt[0] = h4ACLData
		binary.LittleEndian.PutUint16(pkt[1:3], 0x0040)
		binary.LittleEndian.PutUint16(pkt[3:5], uint16(len(l2cap)))
		copy(pkt[5:], l2cap)
		_, _ = ctrlEnd.Write(pkt)
	}

	// 1. MTU exchange
	sendATT([]byte{attExchangeMTUReq, 247, 0})
	if rsp := readACLATT(); rsp[0] != attExchangeMTURsp {
		t.Fatalf("expected MTU rsp, got 0x%02x", rsp[0])
	}
	// 2. Primary Service Discovery (0x0001 -> GAP 0x1800, then 0x0004 -> SpellboundFit 128-bit UUID)
	sendATT([]byte{attReadByGroupTypeReq, 0x01, 0x00, 0xFF, 0xFF, 0x00, 0x28})
	if rsp := readACLATT(); rsp[0] != attReadByGroupTypeRsp || binary.LittleEndian.Uint16(rsp[6:8]) != 0x1800 {
		t.Fatalf("unexpected GAP service discovery rsp: %x", rsp)
	}
	sendATT([]byte{attReadByGroupTypeReq, 0x04, 0x00, 0xFF, 0xFF, 0x00, 0x28})
	if rsp := readACLATT(); rsp[0] != attReadByGroupTypeRsp || !bytes.Equal(rsp[6:22], uuidServiceLE[:]) {
		t.Fatalf("unexpected SpellboundFit service discovery rsp: %x", rsp)
	}
	// 3. Enable CCCD notifications on handle 0x0015
	sendATT([]byte{attWriteReq, byte(gattHandleNotifyCCCD), 0x00, 0x01, 0x00})
	if rsp := readACLATT(); rsp[0] != attWriteRsp {
		t.Fatalf("expected WriteRsp for CCCD, got 0x%02x", rsp[0])
	}

	// 4. Perform Protocol v2 X25519 handshake over GATT Write (0x0012) -> Notify (0x0014)
	phonePriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	phoneNonce := bytes.Repeat([]byte{0x11}, 16)
	helloV2 := append([]byte{wireHelloV2}, phoneNonce...)
	helloV2 = append(helloV2, phonePriv.PublicKey().Bytes()...)
	rec := binary.LittleEndian.AppendUint16(nil, uint16(len(helloV2)))
	rec = append(rec, helloV2...)
	writePDU := append([]byte{attWriteCmd, byte(gattHandleWriteVal), 0x00}, rec...)
	sendATT(writePDU)

	ntf := readACLATT()
	if ntf[0] != attHandleValueNotify || binary.LittleEndian.Uint16(ntf[1:3]) != gattHandleNotifyVal {
		t.Fatalf("expected Handle Value Notify, got %x", ntf)
	}
	ackPkt := ntf[5:] // skip op(1)+handle(2)+recordLen(2)
	if len(ackPkt) != 81 || ackPkt[0] != wireProofV2 {
		t.Fatalf("unexpected HELLO_ACK_V2: len=%d type=0x%02x", len(ackPkt), ackPkt[0])
	}

	// Derive phone-side v2 keys and verify proof
	watchPub, err := ecdh.X25519().NewPublicKey(ackPkt[17:49])
	if err != nil {
		t.Fatal(err)
	}
	shared, err := phonePriv.ECDH(watchPub)
	if err != nil {
		t.Fatal(err)
	}
	var salt [32]byte
	copy(salt[:16], phoneNonce)
	copy(salt[16:], ackPkt[1:17])
	ikm := append(append([]byte(nil), psk...), shared...)
	var transcript [96]byte
	copy(transcript[0:16], phoneNonce)
	copy(transcript[16:32], ackPkt[1:17])
	copy(transcript[32:64], phonePriv.PublicKey().Bytes())
	copy(transcript[64:96], ackPkt[17:49])
	info := append([]byte("SpellboundFit-v2-session"), transcript[:]...)
	keys, err := hkdf.Key(sha256.New, ikm, salt[:], string(info), 64)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, keys[32:])
	mac.Write([]byte("WATCH-OK-V2"))
	mac.Write(transcript[:])
	if !hmac.Equal(mac.Sum(nil), ackPkt[49:81]) {
		t.Fatalf("watch v2 HMAC proof mismatch over HCI GATT")
	}

	// 5. Send encrypted PING over GATT Write -> expect encrypted PONG over GATT Notify!
	txAEAD, _ := chacha20poly1305.New(keys[:32])
	rxAEAD, _ := chacha20poly1305.New(keys[32:])
	pingFrame := controlFrame{kind: msgPing, seq: 1}.encode()
	var hdr [wireHeader]byte
	hdr[0] = wireData
	var nonce [12]byte
	sealed := txAEAD.Seal(append([]byte(nil), hdr[:]...), nonce[:], pingFrame, hdr[:])
	rec2 := binary.LittleEndian.AppendUint16(nil, uint16(len(sealed)))
	rec2 = append(rec2, sealed...)
	sendATT(append([]byte{attWriteCmd, byte(gattHandleWriteVal), 0x00}, rec2...))

	ntf2 := readACLATT()
	pongEnc := ntf2[5:]
	pongPlain, err := rxAEAD.Open(nil, nonce[:], pongEnc[wireHeader:], pongEnc[:wireHeader])
	if err != nil {
		t.Fatalf("decrypt PONG failed: %v", err)
	}
	pongFrame, err := readControlFrame(pongPlain)
	if err != nil || pongFrame.kind != msgPong || pongFrame.seq != 1 {
		t.Fatalf("unexpected PONG frame: %+v err=%v", pongFrame, err)
	}

	// A watch-originated media action arrives as its own authenticated GATT notification.
	commandDone := make(chan error, 1)
	go func() { commandDone <- srv.sendMediaCommand(MediaCmdSkipFwd, 30) }()
	mediaEnc := readACLATT()[5:]
	copy(nonce[4:], mediaEnc[1:wireHeader])
	mediaPlain, err := rxAEAD.Open(nil, nonce[:], mediaEnc[wireHeader:], mediaEnc[:wireHeader])
	if err != nil {
		t.Fatal(err)
	}
	media, err := readControlFrame(mediaPlain)
	if err != nil || media.kind != msgMediaCmd || !bytes.Equal(media.payload, []byte{MediaCmdSkipFwd, 30, 0, 0, 0}) {
		t.Fatalf("unexpected media command: %+v err=%v", media, err)
	}
	if err := <-commandDone; err != nil {
		t.Fatal(err)
	}
	cancel()
}

// The UI asks Authenticated while drawing, and companion frames reach the UI
// while the server holds stateMu: the check must never wait for that lock
// (a v64 candidate deadlocked on the watch on 2026-12-12).
func TestAuthenticatedDoesNotTakeStateLock(t *testing.T) {
	srv := newHCIGATTServer(nil, make([]byte, 32), nil, "", nil)
	srv.stateMu.Lock()
	srv.connected = true
	srv.link.authenticated = true
	srv.sessionUp.Store(true)
	done := make(chan bool, 1)
	go func() { done <- srv.Authenticated() }()
	select {
	case up := <-done:
		if !up {
			t.Fatal("an authenticated session should report true")
		}
	case <-time.After(2 * time.Second):
		srv.stateMu.Unlock()
		t.Fatal("Authenticated blocked on stateMu")
	}
	srv.resetLinkLocked(time.Now())
	srv.stateMu.Unlock()
	if srv.Authenticated() {
		t.Fatal("a reset link must not count as authenticated")
	}
}
