package main

// Pairing by comparing a six-digit number.
//
// The 64-hex-character key used to be typed into the phone from the USB
// console. Now the watch and the phone make the key together:
//
//  1. The owner opens "Pair phone" on the watch (a window of two minutes) and
//     "Pair watch" in the app.
//  2. Both run an ECDH P-256 exchange with commit-and-reveal, as Bluetooth LE
//     Secure Connections does, so neither side can pick its share after seeing
//     the other's. Both derive the same six-digit number from the whole
//     transcript and show it.
//  3. The owner confirms that the numbers match on both screens. Each side then
//     proves it holds the same key with an HMAC over the transcript, and only
//     then does the watch keep it.
//
// A device in the middle would have two different exchanges, so the numbers
// would differ (one chance in a million per try, and the window allows three).
// The key that comes out is the 32-byte key the v3 link already mixes into its
// handshake, so everything after pairing is unchanged.
//
// Messages (all one packet; the first byte tells them apart from the hellos):
//
//	0x31 REQ     phone → watch  PKa (65-byte uncompressed P-256 point)
//	0x32 COMMIT  watch → phone  PKb (65) || Cb (32) = SHA-256(label || PKb || PKa || Nb)
//	0x33 NONCE   phone → watch  Na (16)
//	0x34 REVEAL  watch → phone  Nb (16)             (the phone checks Cb)
//	0x35 CONFIRM phone → watch  HMAC(kPhone, label || transcript)   once the owner agrees
//	0x36 DONE    watch → phone  HMAC(kWatch, label || transcript)   once both agreed
//	0x37 ABORT   either way     reason (1 byte)
//
// transcript = PKa || PKb || Na || Nb

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	wirePairReq     = 0x31
	wirePairCommit  = 0x32
	wirePairNonce   = 0x33
	wirePairReveal  = 0x34
	wirePairConfirm = 0x35
	wirePairDone    = 0x36
	wirePairAbort   = 0x37
)

// Reasons carried by an ABORT.
const (
	pairAbortClosed   = 1 // the watch is not in pairing mode
	pairAbortRejected = 2 // the owner said the numbers differ
	pairAbortInvalid  = 3 // a message was wrong: bad commitment, bad proof, wrong order
	pairAbortTimeout  = 4 // the window ran out
	pairAbortBusy     = 5 // another pairing is in progress
	pairAbortTries    = 6 // too many attempts in this window
)

const (
	pairPubLen   = 65
	pairNonceLen = 16
	pairMACLen   = 32

	pairWindow      = 2 * time.Minute
	pairMaxAttempts = 3
)

var (
	pairLabelCommit  = []byte("SB-PAIR-COMMIT-v1")
	pairLabelSAS     = []byte("SB-PAIR-SAS-v1")
	pairLabelKeys    = "SB-PAIR-KEYS-v1"
	pairLabelPhone   = []byte("SB-PAIR-PHONE-v1")
	pairLabelWatch   = []byte("SB-PAIR-WATCH-v1")
	errPairMalformed = errors.New("malformed pairing message")
)

// pairCommitment is what the responder sends before it learns the other nonce.
func pairCommitment(pkb, pka, nb []byte) []byte {
	h := sha256.New()
	h.Write(pairLabelCommit)
	h.Write(pkb)
	h.Write(pka)
	h.Write(nb)
	return h.Sum(nil)
}

func pairTranscript(pka, pkb, na, nb []byte) []byte {
	t := make([]byte, 0, 2*pairPubLen+2*pairNonceLen)
	t = append(t, pka...)
	t = append(t, pkb...)
	t = append(t, na...)
	return append(t, nb...)
}

// pairCode is the number both screens show: six digits from the transcript.
func pairCode(transcript []byte) string {
	h := sha256.New()
	h.Write(pairLabelSAS)
	h.Write(transcript)
	sum := h.Sum(nil)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[:4])%1000000)
}

// pairKeys derives the long-term key and the two proof keys from the shared
// secret. The salt carries both nonces, the info both public keys.
func pairKeys(shared, pka, pkb, na, nb []byte) (psk, kPhone, kWatch []byte, err error) {
	salt := append(append([]byte(nil), na...), nb...)
	info := pairLabelKeys + string(pka) + string(pkb)
	out, err := hkdf.Key(sha256.New, shared, salt, info, 96)
	if err != nil {
		return nil, nil, nil, err
	}
	return out[:32], out[32:64], out[64:], nil
}

func pairProof(key, label, transcript []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(label)
	m.Write(transcript)
	return m.Sum(nil)
}

func pairAbort(reason byte) []byte { return []byte{wirePairAbort, reason} }

// pairSession is the watch's side of one attempt.
type pairSession struct {
	priv       *ecdh.PrivateKey
	pka, pkb   []byte
	na, nb     []byte
	stage      int // 0 new, 1 committed, 2 revealed (the code is known), 3 phone proved
	psk        []byte
	kPhone     []byte
	kWatch     []byte
	transcript []byte
	code       string
}

func (s *pairSession) wipe() {
	clear(s.psk)
	clear(s.kPhone)
	clear(s.kWatch)
}

// onReq takes the phone's public key and answers with the watch's key and
// its commitment to a fresh nonce.
func (s *pairSession) onReq(packet []byte) ([]byte, error) {
	if s.stage != 0 || len(packet) != 1+pairPubLen || packet[0] != wirePairReq {
		return nil, errPairMalformed
	}
	pka, err := ecdh.P256().NewPublicKey(packet[1:])
	if err != nil {
		return nil, errPairMalformed
	}
	s.pka = append([]byte(nil), pka.Bytes()...)
	if s.priv, err = ecdh.P256().GenerateKey(rand.Reader); err != nil {
		return nil, err
	}
	s.pkb = s.priv.PublicKey().Bytes()
	s.nb = make([]byte, pairNonceLen)
	if _, err := rand.Read(s.nb); err != nil {
		return nil, err
	}
	reply := append([]byte{wirePairCommit}, s.pkb...)
	reply = append(reply, pairCommitment(s.pkb, s.pka, s.nb)...)
	s.stage = 1
	return reply, nil
}

// onNonce takes the phone's nonce, derives everything and reveals ours.
func (s *pairSession) onNonce(packet []byte) ([]byte, error) {
	if s.stage != 1 || len(packet) != 1+pairNonceLen || packet[0] != wirePairNonce {
		return nil, errPairMalformed
	}
	s.na = append([]byte(nil), packet[1:]...)
	pka, err := ecdh.P256().NewPublicKey(s.pka)
	if err != nil {
		return nil, errPairMalformed
	}
	shared, err := s.priv.ECDH(pka)
	if err != nil {
		return nil, errPairMalformed
	}
	defer clear(shared)
	if s.psk, s.kPhone, s.kWatch, err = pairKeys(shared, s.pka, s.pkb, s.na, s.nb); err != nil {
		return nil, err
	}
	s.transcript = pairTranscript(s.pka, s.pkb, s.na, s.nb)
	s.code = pairCode(s.transcript)
	s.stage = 2
	return append([]byte{wirePairReveal}, s.nb...), nil
}

// onConfirm checks the phone's proof that it derived the same keys.
func (s *pairSession) onConfirm(packet []byte) error {
	if s.stage != 2 || len(packet) != 1+pairMACLen || packet[0] != wirePairConfirm {
		return errPairMalformed
	}
	want := pairProof(s.kPhone, pairLabelPhone, s.transcript)
	if subtle.ConstantTimeCompare(want, packet[1:]) != 1 {
		return errors.New("the phone's proof does not match")
	}
	s.stage = 3
	return nil
}

func (s *pairSession) doneMessage() []byte {
	return append([]byte{wirePairDone}, pairProof(s.kWatch, pairLabelWatch, s.transcript)...)
}

// ---- the hub: window, attempts, the owner's answer, keeping the key ---------

type pairPhase int

const (
	pairIdle      pairPhase = iota // not pairing
	pairWaiting                    // window open, no phone yet
	pairComparing                  // the code is on screen, waiting for the owner
	pairAccepted                   // the owner agreed; waiting for the phone
	pairSucceeded                  // the key is kept
	pairFailed                     // ended without a key; Reason says why
)

// pairStatus is what the screen needs.
type pairStatus struct {
	Phase     pairPhase
	Code      string
	Remaining time.Duration
	Reason    string
}

// pairingHub is the one place that knows whether the watch may pair.
type pairingHub struct {
	mu       sync.Mutex
	now      func() time.Time
	deadline time.Time
	phase    pairPhase
	sess     *pairSession
	code     string
	watchOK  bool
	attempts int
	reason   string

	// commit keeps the new key (file and running link); push sends one packet
	// to the connected phone outside the request path; changed wakes the UI.
	commit  func(psk []byte) error
	push    func(msg []byte) error
	changed func()
}

func newPairingHub() *pairingHub { return &pairingHub{now: time.Now} }

func (h *pairingHub) notifyChanged() {
	if h.changed != nil {
		h.changed()
	}
}

// Open starts a window of d (the default when zero): the watch will accept a
// phone for that long.
func (h *pairingHub) Open(d time.Duration) {
	if d <= 0 {
		d = pairWindow
	}
	h.mu.Lock()
	h.endSessionLocked()
	h.phase, h.deadline, h.attempts, h.reason = pairWaiting, h.now().Add(d), 0, ""
	h.mu.Unlock()
	h.notifyChanged()
	// The screen has to learn that the window closed even if nothing else moves.
	time.AfterFunc(d+100*time.Millisecond, h.notifyChanged)
}

// Cancel closes the window.
func (h *pairingHub) Cancel() {
	h.mu.Lock()
	phase := h.phase
	var msg []byte
	if phase == pairComparing || phase == pairAccepted {
		msg = pairAbort(pairAbortRejected)
	}
	h.endSessionLocked()
	h.phase, h.reason = pairIdle, ""
	h.mu.Unlock()
	if msg != nil && h.push != nil {
		_ = h.push(msg)
	}
	h.notifyChanged()
}

func (h *pairingHub) endSessionLocked() {
	if h.sess != nil {
		h.sess.wipe()
	}
	h.sess, h.code, h.watchOK = nil, "", false
}

func (h *pairingHub) failLocked(reason string) {
	h.endSessionLocked()
	h.phase, h.reason = pairFailed, reason
}

// expireLocked closes the window when its time is up.
func (h *pairingHub) expireLocked() {
	switch h.phase {
	case pairWaiting, pairComparing, pairAccepted:
		if h.now().After(h.deadline) {
			h.failLocked("timeout")
		}
	}
}

// Active reports whether a pairing is under way (a phone connected for it must
// not be dropped as unauthenticated).
func (h *pairingHub) Active() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expireLocked()
	return h.phase == pairWaiting || h.phase == pairComparing || h.phase == pairAccepted
}

func (h *pairingHub) Status() pairStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expireLocked()
	st := pairStatus{Phase: h.phase, Code: h.code, Reason: h.reason}
	if h.phase == pairWaiting || h.phase == pairComparing || h.phase == pairAccepted {
		st.Remaining = max(0, h.deadline.Sub(h.now()))
	}
	return st
}

// Accept is the owner saying the numbers match. When the phone has already
// said so the key is kept now and the phone is told.
func (h *pairingHub) Accept() {
	h.mu.Lock()
	h.expireLocked()
	if h.phase != pairComparing || h.sess == nil {
		h.mu.Unlock()
		return
	}
	h.watchOK = true
	h.phase = pairAccepted
	var msg []byte
	if h.sess.stage == 3 {
		msg = h.finishLocked()
	}
	h.mu.Unlock()
	if msg != nil && h.push != nil {
		_ = h.push(msg)
	}
	h.notifyChanged()
}

// Reject is the owner saying the numbers differ.
func (h *pairingHub) Reject() {
	h.mu.Lock()
	h.expireLocked()
	if h.phase != pairComparing && h.phase != pairAccepted {
		h.mu.Unlock()
		return
	}
	h.failLocked("rejected")
	h.mu.Unlock()
	if h.push != nil {
		_ = h.push(pairAbort(pairAbortRejected))
	}
	h.notifyChanged()
}

// finishLocked keeps the key and returns the DONE message (nil on failure).
func (h *pairingHub) finishLocked() []byte {
	s := h.sess
	if h.commit != nil {
		if err := h.commit(s.psk); err != nil {
			h.failLocked("storage")
			return pairAbort(pairAbortInvalid)
		}
	}
	msg := s.doneMessage()
	h.endSessionLocked()
	h.phase, h.reason = pairSucceeded, ""
	return msg
}

// LinkClosed is called when the phone's connection drops: a half-done attempt
// goes back to waiting, inside what is left of the window.
func (h *pairingHub) LinkClosed() {
	h.mu.Lock()
	h.expireLocked()
	changed := false
	if h.phase == pairComparing || h.phase == pairAccepted || (h.phase == pairWaiting && h.sess != nil) {
		h.endSessionLocked()
		h.phase = pairWaiting
		changed = true
	}
	h.mu.Unlock()
	if changed {
		h.notifyChanged()
	}
}

// handle answers one pairing packet from the phone. An error means the packet
// was malformed (the caller counts it against the peer); a nil reply means
// nothing is sent back yet.
func (h *pairingHub) handle(packet []byte) ([]byte, error) {
	if len(packet) == 0 {
		return nil, errPairMalformed
	}
	h.mu.Lock()
	h.expireLocked()
	reply, err := h.handleLocked(packet)
	h.mu.Unlock()
	h.notifyChanged()
	return reply, err
}

func (h *pairingHub) handleLocked(packet []byte) ([]byte, error) {
	if packet[0] == wirePairAbort {
		if h.phase == pairComparing || h.phase == pairAccepted {
			h.failLocked("phone")
		}
		return nil, nil
	}
	if h.phase == pairIdle || h.phase == pairSucceeded || h.phase == pairFailed {
		return pairAbort(pairAbortClosed), nil
	}
	switch packet[0] {
	case wirePairReq:
		if h.phase != pairWaiting {
			return pairAbort(pairAbortBusy), nil
		}
		if h.attempts >= pairMaxAttempts {
			h.failLocked("attempts")
			return pairAbort(pairAbortTries), nil
		}
		h.attempts++
		s := &pairSession{}
		reply, err := s.onReq(packet)
		if err != nil {
			return nil, err
		}
		h.endSessionLocked() // a second REQ replaces a half-done attempt
		h.sess = s
		return reply, nil
	case wirePairNonce:
		if h.sess == nil || h.phase != pairWaiting {
			return pairAbort(pairAbortInvalid), nil
		}
		reply, err := h.sess.onNonce(packet)
		if err != nil {
			return nil, err
		}
		h.phase, h.code = pairComparing, h.sess.code
		return reply, nil
	case wirePairConfirm:
		if h.sess == nil || (h.phase != pairComparing && h.phase != pairAccepted) {
			return pairAbort(pairAbortInvalid), nil
		}
		if err := h.sess.onConfirm(packet); err != nil {
			if errors.Is(err, errPairMalformed) {
				return nil, err
			}
			h.failLocked("proof")
			return pairAbort(pairAbortInvalid), nil
		}
		if h.watchOK {
			return h.finishLocked(), nil
		}
		return nil, nil // the owner has not agreed yet: DONE follows Accept
	}
	return nil, errPairMalformed
}

// verifyCommitment is what the phone checks when the nonce is revealed.
func verifyPairCommitment(commit, pkb, pka, nb []byte) bool {
	return bytes.Equal(commit, pairCommitment(pkb, pka, nb))
}
