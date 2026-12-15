package main

import (
	"context"
	"encoding/binary"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// The classic host against a fake controller and a fake phone: dialling the
// bonded phone, its key, encryption, finding its Audio Gateway, the
// Hands-Free connection, a call answered on the watch and its voice link.

type hciCmd struct {
	op     uint16
	params []byte
}

type fakeAGPhone struct {
	mu      sync.Mutex
	l2      *l2Link
	rfc     *rfcSession
	dlc     *rfcDLC
	got     []string // AT commands from the watch
	rx      string
	answers func(cmd string) string
}

type fakeController struct {
	mu    sync.Mutex
	cmds  []hciCmd
	sco   [][]byte
	phone *fakeAGPhone
	c     *btClassic
	acl   uint16
}

func (f *fakeController) Command(_ context.Context, op uint16, params []byte) ([]byte, error) {
	f.mu.Lock()
	f.cmds = append(f.cmds, hciCmd{op, append([]byte(nil), params...)})
	f.mu.Unlock()
	if op == hciOpReadBufferSize {
		return []byte{0, 0x1B, 0x00, 60, 8, 0, 4, 0}, nil // ACL 27 bytes: forces fragments
	}
	return nil, nil
}

func (f *fakeController) WriteACL(handle uint16, pb uint8, data []byte) error {
	d := append([]byte(nil), data...)
	f.phone.mu.Lock()
	defer f.phone.mu.Unlock()
	f.phone.l2.ReceiveACL(pb, d)
	return nil
}

func (f *fakeController) WriteSCO(handle uint16, data []byte) error {
	f.mu.Lock()
	f.sco = append(f.sco, append([]byte(nil), data...))
	f.mu.Unlock()
	return nil
}

func (f *fakeController) sent(op uint16) []hciCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []hciCmd
	for _, c := range f.cmds {
		if c.op == op {
			out = append(out, c)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// newFakeAGPhone serves SDP (an Audio Gateway on RFCOMM 5) and the AG itself.
func newFakeAGPhone(f *fakeController) *fakeAGPhone {
	p := &fakeAGPhone{}
	p.l2 = newL2Link(f.acl, func(pdu []byte) error {
		// The phone's packets reach the host like the controller's would.
		for off := 0; off < len(pdu); off += 27 {
			end := min(len(pdu), off+27)
			pb := uint16(0x02)
			if off > 0 {
				pb = 0x01
			}
			f.c.HandleACL(f.acl|pb<<12, pdu[off:end])
		}
		return nil
	})
	sdp := &sdpServer{records: []*sdpRecord{agRecord(5)}}
	p.l2.servers[psmSDP] = func(ch *l2Chan) bool {
		ch.onData = func(ch *l2Chan, sdu []byte) {
			if rsp := sdp.handle(sdu); rsp != nil {
				_ = ch.Send(rsp)
			}
		}
		return true
	}
	p.l2.servers[psmRFCOMM] = func(ch *l2Chan) bool {
		p.rfc = newRFCSession(func(b []byte) error { return ch.Send(b) }, false)
		p.rfc.accept = func(channel uint8) *rfcDLC {
			if channel != 5 {
				return nil
			}
			p.dlc = &rfcDLC{}
			p.dlc.onData = func(b []byte) {
				p.rx += string(b)
				for {
					i := strings.IndexByte(p.rx, '\r')
					if i < 0 {
						return
					}
					cmd := p.rx[:i]
					p.rx = p.rx[i+1:]
					p.got = append(p.got, cmd)
					_ = p.rfc.Write(p.dlc, []byte(p.answers(cmd)))
				}
			}
			return p.dlc
		}
		ch.onData = func(_ *l2Chan, sdu []byte) { _ = p.rfc.Receive(sdu) }
		return true
	}
	return p
}

func (p *fakeAGPhone) say(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.rfc.Write(p.dlc, []byte(s))
}

func (p *fakeAGPhone) commands() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.got...)
}

func agAnswers(cmd string) string {
	switch {
	case strings.HasPrefix(cmd, "AT+BRSF="):
		return "\r\n+BRSF: 871\r\n\r\nOK\r\n"
	case cmd == "AT+CIND=?":
		return "\r\n+CIND: (\"call\",(0,1)),(\"callsetup\",(0-3)),(\"service\",(0-1))\r\n\r\nOK\r\n"
	case cmd == "AT+CIND?":
		return "\r\n+CIND: 0,0,1\r\n\r\nOK\r\n"
	}
	return "\r\nOK\r\n"
}

func evConnComplete(status byte, handle uint16, a btAddr, linkType byte) []byte {
	p := []byte{status}
	p = binary.LittleEndian.AppendUint16(p, handle)
	p = append(p, a[:]...)
	return append(p, linkType, 0)
}

func TestClassicHostCallOnTheWatch(t *testing.T) {
	phoneAddr := btAddr{0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
	key := strings.Repeat("ab", 16)
	f := &fakeController{acl: 0x000B}
	calls := newCallManager()
	warmed := make(chan struct{}, 4)
	calls.warm = func() { warmed <- struct{}{} }
	opened := make(chan struct{}, 1)
	calls.audio.open = func(ctx context.Context) (io.ReadWriteCloser, error) {
		opened <- struct{}{}
		return newFakeAudioStream(), nil
	}
	oldWait := answerAudioWait
	answerAudioWait = time.Hour
	defer func() { answerAudioWait = oldWait }()

	dir := t.TempDir()
	c := newBTClassic(f, dir, "SB Watch", nil, calls)
	if err := c.saveBond(&btBond{Addr: phoneAddr.String(), Key: key, KeyType: 8}); err != nil {
		t.Fatal(err)
	}
	f.c = c
	f.phone = newFakeAGPhone(f)
	f.phone.answers = agAnswers
	calls.classic.Store(c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	// Bonded and not pairing: pages answered, inquiries not; then it dials.
	waitFor(t, "page scan", func() bool {
		s := f.sent(hciOpWriteScanEnable)
		return len(s) > 0 && s[len(s)-1].params[0] == 0x02
	})
	waitFor(t, "dialling the phone", func() bool { return len(f.sent(hciOpCreateConn)) > 0 })
	if got := f.sent(hciOpCreateConn)[0].params[:6]; btAddr(got) != phoneAddr {
		t.Fatalf("dialled %x", got)
	}
	c.HandleEvent(hciEvtConnComplete, evConnComplete(0, f.acl, phoneAddr, 1))
	waitFor(t, "authentication", func() bool { return len(f.sent(hciOpAuthRequested)) > 0 })
	c.HandleEvent(hciEvtLinkKeyRequest, phoneAddr[:])
	waitFor(t, "the stored key", func() bool { return len(f.sent(hciOpLinkKeyReply)) > 0 })
	if got := f.sent(hciOpLinkKeyReply)[0].params; len(got) != 22 || got[6] != 0xAB {
		t.Fatalf("link key reply % x", got)
	}
	auth := append([]byte{0}, binary.LittleEndian.AppendUint16(nil, f.acl)...)
	c.HandleEvent(hciEvtAuthComplete, auth)
	waitFor(t, "encryption", func() bool { return len(f.sent(hciOpSetEncryption)) > 0 })
	c.HandleEvent(hciEvtEncryptChange, append(auth, 1))

	// SDP, RFCOMM and the service level connection follow on their own.
	waitFor(t, "hands-free", calls.HFPReady)
	if st := c.Status(); !st.Connected || !st.HFP || st.Paired != phoneAddr.String() {
		t.Fatalf("status %+v", st)
	}

	// A call rings, the owner answers on the watch.
	f.phone.say("\r\n+CIEV: 2,1\r\n\r\n+CLIP: \"+3902123\",145\r\n")
	waitFor(t, "ringing", func() bool { return calls.View().State == hfpIncoming })
	<-warmed // the audio domain gets ready while it rings
	if !calls.Answer() {
		t.Fatal("answer refused")
	}
	waitFor(t, "ATA", func() bool {
		for _, cmd := range f.phone.commands() {
			if cmd == "ATA" {
				return true
			}
		}
		return false
	})
	f.phone.say("\r\n+CIEV: 1,1\r\n\r\n+CIEV: 2,0\r\n")
	waitFor(t, "active", func() bool { return calls.View().State == hfpActive })

	// The phone opens the voice link: accepted, and the watch answers each packet.
	c.HandleEvent(hciEvtConnRequest, append(append(phoneAddr[:0:0], phoneAddr[:]...), 0x04, 0x02, 0x00, 0x02))
	waitFor(t, "accepting the voice link", func() bool { return len(f.sent(hciOpAcceptSync)) > 0 })
	syncEv := []byte{0}
	syncEv = binary.LittleEndian.AppendUint16(syncEv, 0x000C)
	syncEv = append(syncEv, phoneAddr[:]...)
	syncEv = append(syncEv, 0x02, 0, 0, 0, 0, 0, 0, 0)
	c.HandleEvent(hciEvtSyncConnComplete, syncEv)
	waitFor(t, "voice on the watch", func() bool { return calls.View().Audio })
	<-opened
	if !c.OwnsHandle(0x000C) {
		t.Fatal("the voice handle is not the host's")
	}
	c.HandleSCO(0x000C, make([]byte, 60))
	f.mu.Lock()
	n := len(f.sco)
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d voice packets back", n)
	}

	// The phone ends the call; the voice link goes.
	f.phone.say("\r\n+CIEV: 1,0\r\n")
	waitFor(t, "idle", func() bool { return calls.View().State == hfpIdle })
	disc := []byte{0}
	disc = binary.LittleEndian.AppendUint16(disc, 0x000C)
	c.HandleEvent(hciEvtDisconnComplete, append(disc, 0x13))
	waitFor(t, "voice closed", func() bool { return !calls.View().Audio })
}

func TestClassicHostRefusesStrangers(t *testing.T) {
	stranger := btAddr{1, 2, 3, 4, 5, 6}
	f := &fakeController{acl: 0x0010}
	c := newBTClassic(f, t.TempDir(), "SB Watch", nil, newCallManager())
	f.c = c
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, "set up", func() bool { return c.Status().Ready })
	// Nothing bonded, not pairing: no scans at all.
	if s := f.sent(hciOpWriteScanEnable); len(s) == 0 || s[len(s)-1].params[0] != 0 {
		t.Fatalf("scan %v", s)
	}
	c.HandleEvent(hciEvtConnRequest, append(append([]byte(nil), stranger[:]...), 0x0C, 0x02, 0x5A, 0x01))
	waitFor(t, "refusal", func() bool { return len(f.sent(hciOpRejectConn)) > 0 })
	c.HandleEvent(hciEvtIOCapRequest, stranger[:])
	waitFor(t, "no pairing", func() bool { return len(f.sent(hciOpIOCapNegReply)) > 0 })
	c.HandleEvent(hciEvtUserConfirm, append(append([]byte(nil), stranger[:]...), 1, 2, 3, 0))
	waitFor(t, "no confirmation", func() bool { return len(f.sent(hciOpUserConfirmNeg)) > 0 })
	if len(f.sent(hciOpAcceptConn)) != 0 || len(f.sent(hciOpUserConfirmReply)) != 0 {
		t.Fatal("a stranger was let in")
	}
}

func TestClassicHostPairing(t *testing.T) {
	phone := btAddr{9, 8, 7, 6, 5, 4}
	f := &fakeController{acl: 0x0010}
	asked := make(chan uint32, 1)
	var answer func(bool)
	paired := make(chan bool, 1)
	dir := t.TempDir()
	c := newBTClassic(f, dir, "SB Watch", nil, newCallManager())
	c.ui = btUI{
		confirmPairing: func(n uint32, a func(bool)) { answer = a; asked <- n },
		paired:         func(ok bool) { paired <- ok },
	}
	f.c = c
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, "set up", func() bool { return c.Status().Ready })
	c.StartPairing()
	waitFor(t, "discoverable", func() bool {
		s := f.sent(hciOpWriteScanEnable)
		return s[len(s)-1].params[0] == 0x03
	})
	c.HandleEvent(hciEvtConnRequest, append(append([]byte(nil), phone[:]...), 0x0C, 0x02, 0x5A, 0x01))
	waitFor(t, "accepted", func() bool { return len(f.sent(hciOpAcceptConn)) > 0 })
	c.HandleEvent(hciEvtIOCapRequest, phone[:])
	waitFor(t, "display yes/no", func() bool { return len(f.sent(hciOpIOCapReply)) > 0 })
	if p := f.sent(hciOpIOCapReply)[0].params; p[6] != 0x01 || p[8] != 0x05 {
		t.Fatalf("IO capability % x", p)
	}
	// 123456 = 0x0001E240
	c.HandleEvent(hciEvtUserConfirm, append(append([]byte(nil), phone[:]...), 0x40, 0xE2, 0x01, 0x00))
	if n := <-asked; n != 123456 {
		t.Fatalf("number %d", n)
	}
	answer(true)
	waitFor(t, "confirmed", func() bool { return len(f.sent(hciOpUserConfirmReply)) > 0 })
	key := make([]byte, 16)
	for i := range key {
		key[i] = byte(i)
	}
	c.HandleEvent(hciEvtLinkKeyNotify, append(append(append([]byte(nil), phone[:]...), key...), 0x08))
	if !<-paired {
		t.Fatal("not paired")
	}
	waitFor(t, "bonded", func() bool { return c.Status().Paired == phone.String() && !c.Status().Pairing })
	// The key is on disk, sealed, and comes back.
	again := newBTClassic(f, dir, "SB Watch", nil, nil)
	b := again.loadBond()
	if b == nil || b.Addr != phone.String() || b.Key != "000102030405060708090a0b0c0d0e0f" {
		t.Fatalf("bond %+v", b)
	}
	c.Forget()
	waitFor(t, "forgotten", func() bool { return c.Status().Paired == "" })
	if again.loadBond() != nil {
		t.Fatal("the key is still on disk")
	}
}

// fakeAudioStream stands in for the AGM helper: silence until closed.
type fakeAudioStream struct {
	done chan struct{}
	once sync.Once
}

func newFakeAudioStream() *fakeAudioStream { return &fakeAudioStream{done: make(chan struct{})} }

func (s *fakeAudioStream) Read(p []byte) (int, error) {
	select {
	case <-s.done:
		return 0, io.EOF
	case <-time.After(20 * time.Millisecond):
		clear(p)
		return len(p), nil
	}
}

func (s *fakeAudioStream) Write(p []byte) (int, error) { return len(p), nil }

func (s *fakeAudioStream) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil
}
