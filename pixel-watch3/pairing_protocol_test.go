package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testPhone is the phone's half of the protocol, written independently of the
// watch's pairSession so the two are checked against each other.
type testPhone struct {
	priv       *ecdh.PrivateKey
	pka, pkb   []byte
	na, nb     []byte
	commit     []byte
	transcript []byte
	code       string
	psk        []byte
	kPhone     []byte
	kWatch     []byte
}

func newTestPhone(t *testing.T) *testPhone {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &testPhone{priv: priv, pka: priv.PublicKey().Bytes(), na: make([]byte, pairNonceLen)}
	rand.Read(p.na)
	return p
}

func (p *testPhone) req() []byte   { return append([]byte{wirePairReq}, p.pka...) }
func (p *testPhone) nonce() []byte { return append([]byte{wirePairNonce}, p.na...) }

// onCommit takes COMMIT and keeps the watch's key and commitment.
func (p *testPhone) onCommit(t *testing.T, msg []byte) {
	t.Helper()
	if len(msg) != 1+pairPubLen+32 || msg[0] != wirePairCommit {
		t.Fatalf("bad COMMIT: % x", msg)
	}
	p.pkb = append([]byte(nil), msg[1:1+pairPubLen]...)
	p.commit = append([]byte(nil), msg[1+pairPubLen:]...)
}

// onReveal checks the commitment against the revealed nonce and derives the keys.
func (p *testPhone) onReveal(t *testing.T, msg []byte) bool {
	t.Helper()
	if len(msg) != 1+pairNonceLen || msg[0] != wirePairReveal {
		t.Fatalf("bad REVEAL: % x", msg)
	}
	p.nb = append([]byte(nil), msg[1:]...)
	if !verifyPairCommitment(p.commit, p.pkb, p.pka, p.nb) {
		return false
	}
	pkb, err := ecdh.P256().NewPublicKey(p.pkb)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := p.priv.ECDH(pkb)
	if err != nil {
		t.Fatal(err)
	}
	if p.psk, p.kPhone, p.kWatch, err = pairKeys(shared, p.pka, p.pkb, p.na, p.nb); err != nil {
		t.Fatal(err)
	}
	p.transcript = pairTranscript(p.pka, p.pkb, p.na, p.nb)
	p.code = pairCode(p.transcript)
	return true
}

func (p *testPhone) confirm() []byte {
	return append([]byte{wirePairConfirm}, pairProof(p.kPhone, pairLabelPhone, p.transcript)...)
}

func (p *testPhone) checkDone(msg []byte) bool {
	return len(msg) == 1+pairMACLen && msg[0] == wirePairDone &&
		bytes.Equal(msg[1:], pairProof(p.kWatch, pairLabelWatch, p.transcript))
}

type hubFixture struct {
	hub     *pairingHub
	clock   *time.Time
	kept    []byte
	pushed  [][]byte
	changes atomic.Int32
}

func newHubFixture() *hubFixture {
	f := &hubFixture{}
	now := time.Unix(1_800_000_000, 0)
	f.clock = &now
	f.hub = newPairingHub()
	f.hub.now = func() time.Time { return *f.clock }
	f.hub.commit = func(psk []byte) error { f.kept = append([]byte(nil), psk...); return nil }
	f.hub.push = func(m []byte) error { f.pushed = append(f.pushed, append([]byte(nil), m...)); return nil }
	f.hub.changed = func() { f.changes.Add(1) }
	return f
}

// run drives a phone up to the point where both sides show the number.
func (f *hubFixture) run(t *testing.T, p *testPhone) {
	t.Helper()
	reply, err := f.hub.handle(p.req())
	if err != nil {
		t.Fatal(err)
	}
	p.onCommit(t, reply)
	reply, err = f.hub.handle(p.nonce())
	if err != nil {
		t.Fatal(err)
	}
	if !p.onReveal(t, reply) {
		t.Fatal("the phone rejected an honest commitment")
	}
}

func TestPairingHappyPathBothOrders(t *testing.T) {
	for _, watchFirst := range []bool{false, true} {
		f := newHubFixture()
		f.hub.Open(0)
		p := newTestPhone(t)
		f.run(t, p)
		st := f.hub.Status()
		if st.Phase != pairComparing || st.Code != p.code || len(p.code) != 6 {
			t.Fatalf("watch %+v, phone code %q", st, p.code)
		}
		if watchFirst {
			f.hub.Accept()
			if reply, err := f.hub.handle(p.confirm()); err != nil || !p.checkDone(reply) {
				t.Fatalf("DONE after the phone's proof: %x %v", reply, err)
			}
		} else {
			if reply, err := f.hub.handle(p.confirm()); err != nil || reply != nil {
				t.Fatalf("the watch answered before the owner agreed: %x %v", reply, err)
			}
			if f.kept != nil {
				t.Fatal("the key was kept before the owner agreed")
			}
			f.hub.Accept()
			if len(f.pushed) != 1 || !p.checkDone(f.pushed[0]) {
				t.Fatalf("DONE was not pushed after Accept: %x", f.pushed)
			}
		}
		if !bytes.Equal(f.kept, p.psk) || len(f.kept) != 32 {
			t.Fatal("the watch and the phone ended with different keys")
		}
		if f.hub.Status().Phase != pairSucceeded || f.hub.Active() {
			t.Fatalf("hub after success: %+v", f.hub.Status())
		}
		// The window is over: another attempt is refused.
		if reply, _ := f.hub.handle(newTestPhone(t).req()); len(reply) != 2 || reply[0] != wirePairAbort || reply[1] != pairAbortClosed {
			t.Fatalf("a closed window answered %x", reply)
		}
	}
}

func TestPairingClosedWindowAndTimeout(t *testing.T) {
	f := newHubFixture()
	p := newTestPhone(t)
	if reply, err := f.hub.handle(p.req()); err != nil || len(reply) != 2 || reply[1] != pairAbortClosed {
		t.Fatalf("idle hub: %x %v", reply, err)
	}
	f.hub.Open(30 * time.Second)
	*f.clock = f.clock.Add(31 * time.Second)
	if reply, _ := f.hub.handle(p.req()); len(reply) != 2 || reply[1] != pairAbortClosed {
		t.Fatalf("expired window accepted a phone: %x", reply)
	}
	if st := f.hub.Status(); st.Phase != pairFailed || st.Reason != "timeout" {
		t.Fatalf("status after the window: %+v", st)
	}
	// A window can run out in the middle of a comparison.
	f.hub.Open(30 * time.Second)
	f.run(t, newTestPhone(t))
	*f.clock = f.clock.Add(31 * time.Second)
	f.hub.Accept()
	if f.kept != nil || f.hub.Status().Reason != "timeout" {
		t.Fatalf("the key was kept after the window: %+v", f.hub.Status())
	}
}

func TestPairingRejectAndPhoneAbort(t *testing.T) {
	f := newHubFixture()
	f.hub.Open(0)
	p := newTestPhone(t)
	f.run(t, p)
	f.hub.Reject()
	if f.kept != nil || f.hub.Status().Reason != "rejected" || len(f.pushed) != 1 || f.pushed[0][0] != wirePairAbort {
		t.Fatalf("reject: kept=%x status=%+v pushed=%x", f.kept, f.hub.Status(), f.pushed)
	}
	f.hub.Open(0)
	f.run(t, newTestPhone(t))
	if reply, err := f.hub.handle(pairAbort(pairAbortRejected)); err != nil || reply != nil {
		t.Fatal(reply, err)
	}
	if st := f.hub.Status(); st.Phase != pairFailed || st.Reason != "phone" {
		t.Fatalf("phone abort: %+v", st)
	}
}

// A device between the phone and the watch runs one exchange with each. The two
// numbers differ, and neither side accepts a proof made for the other.
func TestPairingMachineInTheMiddleIsSeen(t *testing.T) {
	collisions := 0
	for i := 0; i < 60; i++ {
		f := newHubFixture()
		f.hub.Open(0)
		attackerToWatch := newTestPhone(t) // what the watch talks to
		f.run(t, attackerToWatch)
		realPhone := newTestPhone(t)
		realPhone.pkb = attackerToWatch.pkb // the attacker would forward its own key
		// The real phone's exchange with the attacker has other nonces and keys.
		attackerKey, _ := ecdh.P256().GenerateKey(rand.Reader)
		realPhone.pkb = attackerKey.PublicKey().Bytes()
		realPhone.nb = make([]byte, pairNonceLen)
		rand.Read(realPhone.nb)
		pkb, _ := ecdh.P256().NewPublicKey(realPhone.pkb)
		shared, _ := realPhone.priv.ECDH(pkb)
		var err error
		if realPhone.psk, realPhone.kPhone, realPhone.kWatch, err = pairKeys(shared, realPhone.pka, realPhone.pkb, realPhone.na, realPhone.nb); err != nil {
			t.Fatal(err)
		}
		realPhone.transcript = pairTranscript(realPhone.pka, realPhone.pkb, realPhone.na, realPhone.nb)
		if pairCode(realPhone.transcript) == f.hub.Status().Code {
			collisions++
		}
		// Even if the owner ignored the numbers, the proof cannot be forwarded.
		f.hub.Accept()
		reply, _ := f.hub.handle(realPhone.confirm())
		if f.kept != nil || len(reply) != 2 || reply[0] != wirePairAbort || reply[1] != pairAbortInvalid {
			t.Fatalf("a proof from another exchange was accepted: kept=%x reply=%x", f.kept, reply)
		}
	}
	if collisions > 1 { // one in a million each: seeing two in sixty means the code is broken
		t.Fatalf("%d of 60 man-in-the-middle runs produced the same number", collisions)
	}
}

func TestPairingCommitmentBindsTheNonce(t *testing.T) {
	f := newHubFixture()
	f.hub.Open(0)
	p := newTestPhone(t)
	reply, _ := f.hub.handle(p.req())
	p.onCommit(t, reply)
	reply, _ = f.hub.handle(p.nonce())
	reply[1] ^= 1 // a watch that reveals another nonce than it committed to
	if p.onReveal(t, reply) {
		t.Fatal("the phone accepted a nonce that does not match the commitment")
	}
}

func TestPairingAttemptsAndOrdering(t *testing.T) {
	f := newHubFixture()
	f.hub.Open(0)
	// Messages out of order are refused without moving the state.
	p := newTestPhone(t)
	for _, msg := range [][]byte{p.nonce(), p.confirm()[: 1+pairMACLen-1 : 1+pairMACLen-1]} {
		if reply, err := f.hub.handle(msg); err == nil && (len(reply) != 2 || reply[1] != pairAbortInvalid) {
			t.Fatalf("out-of-order %x answered %x", msg[:1], reply)
		}
	}
	// A malformed key is an error the link counts against the peer.
	if _, err := f.hub.handle(append([]byte{wirePairReq}, bytes.Repeat([]byte{7}, pairPubLen)...)); err == nil {
		t.Fatal("an invalid point was accepted")
	}
	if _, err := f.hub.handle([]byte{wirePairReq, 1, 2}); err == nil {
		t.Fatal("a short REQ was accepted")
	}
	// Malformed requests count as tries, so a peer cannot probe without limit.
	if got := f.hub.attempts; got != 2 {
		t.Fatalf("malformed requests counted %d tries, want 2", got)
	}
	f = newHubFixture()
	f.hub.Open(0)
	// Three real tries are allowed; the fourth closes the window.
	for i := 0; i < pairMaxAttempts; i++ {
		f.hub.handle(newTestPhone(t).req())
		if i < pairMaxAttempts-1 {
			f.hub.LinkClosed()
		}
	}
	reply, _ := f.hub.handle(newTestPhone(t).req())
	if len(reply) != 2 || reply[1] != pairAbortTries || f.hub.Status().Reason != "attempts" {
		t.Fatalf("the fourth attempt: %x %+v", reply, f.hub.Status())
	}
	if reply, _ = f.hub.handle(newTestPhone(t).req()); len(reply) != 2 || reply[1] != pairAbortClosed {
		t.Fatalf("after the window closed for tries: %x", reply)
	}
}

func TestPairingLinkDropReturnsToWaiting(t *testing.T) {
	f := newHubFixture()
	f.hub.Open(0)
	f.run(t, newTestPhone(t))
	f.hub.LinkClosed()
	if st := f.hub.Status(); st.Phase != pairWaiting || st.Code != "" {
		t.Fatalf("after a drop: %+v", st)
	}
	p := newTestPhone(t)
	f.run(t, p)
	f.hub.Accept()
	if reply, err := f.hub.handle(p.confirm()); err != nil || !p.checkDone(reply) {
		t.Fatal("the second try did not finish", err)
	}
}

func TestPairingStorageFailureKeepsNothing(t *testing.T) {
	f := newHubFixture()
	f.hub.commit = func([]byte) error { return os.ErrPermission }
	f.hub.Open(0)
	p := newTestPhone(t)
	f.run(t, p)
	f.hub.Accept()
	reply, _ := f.hub.handle(p.confirm())
	if p.checkDone(reply) || len(reply) != 2 || reply[0] != wirePairAbort || f.hub.Status().Reason != "storage" {
		t.Fatalf("DONE was sent although the key was not saved: %x %+v", reply, f.hub.Status())
	}
}

func TestPairingCodeIsSixDigitsAndSpread(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 400; i++ {
		c := pairCode(bytes.Repeat([]byte{byte(i), byte(i >> 8)}, 65))
		if len(c) != 6 || strings.Trim(c, "0123456789") != "" {
			t.Fatalf("bad code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 395 {
		t.Fatalf("only %d distinct codes in 400", len(seen))
	}
}

func TestStoreBLEPSKReplacesTheFileAtomically(t *testing.T) {
	dir := t.TempDir()
	old, _, err := loadOrCreateBLEPSK(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{0x5a}, 32)
	if err := storeBLEPSK(dir, key); err != nil {
		t.Fatal(err)
	}
	got, created, err := loadOrCreateBLEPSK(dir)
	if err != nil || created || !bytes.Equal(got, key) || bytes.Equal(got, old) {
		t.Fatalf("stored key not read back: %x %v %v", got, created, err)
	}
	info, _ := os.Stat(filepath.Join(dir, blePSKFile))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(dir, blePSKFile+".tmp")); err == nil {
		t.Fatal("temporary file left behind")
	}
	if storeBLEPSK(dir, key[:31]) == nil {
		t.Fatal("a short key was stored")
	}
}

func TestPairingSwapsTheServerKeyAndKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	old := bytes.Repeat([]byte{0x11}, 32)
	srv := newHCIGATTServer(nil, old, &testWatch{}, "SB Watch", nil)
	hub := newPairingHub()
	srv.attachPairing(hub, func(key []byte) error { return storeBLEPSK(dir, key) })
	srv.link = watchLink{fipsOnly: true, hub: hub}
	hub.Open(0)

	// A phone talks to the unauthenticated link: pairing packets reach the hub,
	// and there is no way to reach it once a handshake has set the link up.
	p := newTestPhone(t)
	reply, err := srv.link.reply(srv.currentPSK(), p.req(), srv.device)
	if err != nil {
		t.Fatal(err)
	}
	p.onCommit(t, reply)
	reply, err = srv.link.reply(srv.currentPSK(), p.nonce(), srv.device)
	if err != nil || !p.onReveal(t, reply) {
		t.Fatal("no REVEAL", err)
	}
	hub.Accept()
	reply, err = srv.link.reply(srv.currentPSK(), p.confirm(), srv.device)
	if err != nil || !p.checkDone(reply) {
		t.Fatalf("no DONE: %x %v", reply, err)
	}
	if !bytes.Equal(srv.currentPSK(), p.psk) || bytes.Equal(srv.currentPSK(), old) {
		t.Fatal("the running server did not switch to the new key")
	}
	stored, _, err := loadOrCreateBLEPSK(dir)
	if err != nil || !bytes.Equal(stored, p.psk) {
		t.Fatalf("the file does not hold the new key: %x %v", stored, err)
	}
	// currentPSK hands out a copy: changing it must not change the key.
	got := srv.currentPSK()
	got[0] ^= 0xff
	if !bytes.Equal(srv.currentPSK(), p.psk) {
		t.Fatal("currentPSK returned the live slice")
	}
}

func TestPairingPacketsAreRefusedWithoutAHub(t *testing.T) {
	var link watchLink
	reply, err := link.reply(bytes.Repeat([]byte{1}, 32), newTestPhone(t).req(), &testWatch{})
	if err != nil || len(reply) != 2 || reply[0] != wirePairAbort || reply[1] != pairAbortClosed {
		t.Fatalf("%x %v", reply, err)
	}
}
