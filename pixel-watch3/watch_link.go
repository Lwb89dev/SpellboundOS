package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/fips140"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	wireHello     = 1
	wireProof     = 2
	wireData      = 3
	wireHelloV2   = 0x11
	wireProofV2   = 0x12
	wireHelloV3   = 0x21 // FIPS 140-3: ECDH P-256 + HKDF-SHA256 + AES-256-GCM
	wireProofV3   = 0x22
	wireHeader    = 9
	linkNonceSize = 12
	linkOverhead  = 16
	frameOverhead = 12
	maxPayload    = 256
	maxPacket     = frameOverhead + maxPayload + wireHeader + linkOverhead
)

type watchLink struct {
	send, receive cipher.AEAD
	tx, rx        uint64
	authenticated bool
	version       int
	fipsOnly      bool
	hub           *pairingHub // answers the pairing messages; nil: the watch never pairs
}

func protocolSuiteName(version int) string {
	switch version {
	case 3:
		return "v3-FIPS-140-3 (ECDH-P256+HKDF-SHA256+AES-256-GCM)"
	case 2:
		return "v2-X25519 (ChaCha20-Poly1305)"
	case 1:
		return "v1-PSK (ChaCha20-Poly1305)"
	default:
		return "unauthenticated"
	}
}

func fipsModuleSummary() string {
	if fips140.Enabled() {
		return "enabled=true (Go Cryptographic Module FIPS 140-3)"
	}
	return "enabled=false"
}

// verifyFIPSSelfTest runs NIST SP 800-38D (AES-256-GCM) and FIPS 198-1 (HMAC-SHA256)
// known-answer tests plus an ECDH P-256 key-agreement check.
func verifyFIPSSelfTest() error {
	// NIST GCM test vector (256-bit key, 96-bit IV, 0-byte PT, 0-byte AAD):
	// expected tag = 530f8afbc74536b9a963b4f1c4cb738b
	key := make([]byte, 32)
	iv := make([]byte, 12)
	blk, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("FIPS KAT aes-256: %w", err)
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return fmt.Errorf("FIPS KAT gcm: %w", err)
	}
	wantTag, _ := hex.DecodeString("530f8afbc74536b9a963b4f1c4cb738b")
	gotTag := gcm.Seal(nil, iv, nil, nil)
	if !bytes.Equal(gotTag, wantTag) {
		return errors.New("FIPS KAT AES-256-GCM tag mismatch")
	}
	if _, err := gcm.Open(nil, iv, gotTag, nil); err != nil {
		return fmt.Errorf("FIPS KAT AES-256-GCM open failed: %w", err)
	}
	// RFC 4231 Test Case 2 (HMAC-SHA256("Jefe", "what do ya want for nothing?"))
	mac := hmac.New(sha256.New, []byte("Jefe"))
	mac.Write([]byte("what do ya want for nothing?"))
	wantMac, _ := hex.DecodeString("5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843")
	if !bytes.Equal(mac.Sum(nil), wantMac) {
		return errors.New("FIPS KAT HMAC-SHA256 mismatch")
	}
	// NIST P-256 ephemeral ECDH pairwise consistency test
	a, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("FIPS KAT P-256 keygen: %w", err)
	}
	b, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("FIPS KAT P-256 keygen: %w", err)
	}
	s1, err := a.ECDH(b.PublicKey())
	if err != nil {
		return fmt.Errorf("FIPS KAT P-256 ECDH: %w", err)
	}
	s2, err := b.ECDH(a.PublicKey())
	if err != nil || !bytes.Equal(s1, s2) || len(s1) != 32 {
		return errors.New("FIPS KAT P-256 shared secret mismatch")
	}
	return nil
}

func (session *watchLink) hello(psk, packet []byte) ([]byte, error) {
	if session.receive != nil || len(packet) < 1 {
		return nil, errors.New("invalid pairing hello")
	}
	if packet[0] == wireHelloV3 {
		return session.helloV3(psk, packet)
	}
	if session.fipsOnly {
		return nil, errors.New("non-FIPS handshake rejected (protocol v3 FIPS-140-3 required)")
	}
	if packet[0] == wireHelloV2 {
		return session.helloV2(psk, packet)
	}
	if len(packet) != 17 || packet[0] != wireHello {
		return nil, errors.New("invalid pairing hello")
	}
	var salt [32]byte
	copy(salt[:16], packet[1:])
	if _, err := io.ReadFull(rand.Reader, salt[16:]); err != nil {
		return nil, err
	}
	keys, err := hkdf.Key(sha256.New, psk, salt[:], "SpellboundFit-v1-session", 64)
	if err != nil {
		return nil, err
	}
	defer clear(keys)
	session.receive, err = chacha20poly1305.New(keys[:32])
	if err != nil {
		return nil, err
	}
	session.send, err = chacha20poly1305.New(keys[32:])
	if err != nil {
		return nil, err
	}
	session.version = 1
	proof := hmac.New(sha256.New, keys[32:])
	proof.Write([]byte("WATCH-OK"))
	proof.Write(salt[:])
	reply := append([]byte{wireProof}, salt[16:]...)
	return proof.Sum(reply), nil
}

// helloV2 performs an authenticated X25519 + PSK ephemeral handshake with forward secrecy.
func (session *watchLink) helloV2(psk, packet []byte) ([]byte, error) {
	if len(packet) != 49 || packet[0] != wireHelloV2 {
		return nil, errors.New("invalid pairing hello v2")
	}
	peerPub, err := ecdh.X25519().NewPublicKey(packet[17:49])
	if err != nil {
		return nil, errors.New("invalid X25519 peer public key")
	}
	watchPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := watchPriv.ECDH(peerPub)
	if err != nil {
		return nil, errors.New("X25519 key agreement failed")
	}
	defer clear(shared)

	var salt [32]byte
	copy(salt[:16], packet[1:17])
	if _, err := io.ReadFull(rand.Reader, salt[16:]); err != nil {
		return nil, err
	}
	watchPub := watchPriv.PublicKey().Bytes()

	ikm := make([]byte, 64)
	copy(ikm[:32], psk)
	copy(ikm[32:], shared)
	defer clear(ikm)

	var transcript [96]byte
	copy(transcript[0:16], salt[:16])
	copy(transcript[16:32], salt[16:])
	copy(transcript[32:64], packet[17:49])
	copy(transcript[64:96], watchPub)

	info := make([]byte, 0, len("SpellboundFit-v2-session")+len(transcript))
	info = append(info, "SpellboundFit-v2-session"...)
	info = append(info, transcript[:]...)

	keys, err := hkdf.Key(sha256.New, ikm, salt[:], string(info), 64)
	if err != nil {
		return nil, err
	}
	defer clear(keys)
	session.receive, err = chacha20poly1305.New(keys[:32])
	if err != nil {
		return nil, err
	}
	session.send, err = chacha20poly1305.New(keys[32:])
	if err != nil {
		return nil, err
	}
	session.version = 2

	proof := hmac.New(sha256.New, keys[32:])
	proof.Write([]byte("WATCH-OK-V2"))
	proof.Write(transcript[:])

	reply := make([]byte, 0, 81)
	reply = append(reply, wireProofV2)
	reply = append(reply, salt[16:]...)
	reply = append(reply, watchPub...)
	return proof.Sum(reply), nil
}

// helloV3 performs a FIPS 140-3 compliant authenticated handshake using
// NIST P-256 ECDH (SP 800-56A) + PSK + HKDF-SHA256 (SP 800-56C) + AES-256-GCM (SP 800-38D).
func (session *watchLink) helloV3(psk, packet []byte) ([]byte, error) {
	if len(packet) != 82 || packet[0] != wireHelloV3 || packet[17] != 0x04 {
		return nil, errors.New("invalid pairing hello v3")
	}
	peerPub, err := ecdh.P256().NewPublicKey(packet[17:82])
	if err != nil {
		return nil, errors.New("invalid P-256 peer public key")
	}
	watchPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := watchPriv.ECDH(peerPub)
	if err != nil {
		return nil, errors.New("P-256 key agreement failed")
	}
	defer clear(shared)

	var salt [32]byte
	copy(salt[:16], packet[1:17])
	if _, err := io.ReadFull(rand.Reader, salt[16:]); err != nil {
		return nil, err
	}
	watchPub := watchPriv.PublicKey().Bytes()
	if len(watchPub) != 65 {
		return nil, errors.New("unexpected P-256 public key size")
	}

	ikm := make([]byte, 64)
	copy(ikm[:32], psk)
	copy(ikm[32:], shared)
	defer clear(ikm)

	var transcript [162]byte
	copy(transcript[0:16], salt[:16])
	copy(transcript[16:32], salt[16:])
	copy(transcript[32:97], packet[17:82])
	copy(transcript[97:162], watchPub)

	info := make([]byte, 0, len("SpellboundFit-v3-FIPS-session")+len(transcript))
	info = append(info, "SpellboundFit-v3-FIPS-session"...)
	info = append(info, transcript[:]...)

	keys, err := hkdf.Key(sha256.New, ikm, salt[:], string(info), 64)
	if err != nil {
		return nil, err
	}
	defer clear(keys)

	rxBlock, err := aes.NewCipher(keys[:32])
	if err != nil {
		return nil, err
	}
	session.receive, err = cipher.NewGCM(rxBlock)
	if err != nil {
		return nil, err
	}
	txBlock, err := aes.NewCipher(keys[32:])
	if err != nil {
		return nil, err
	}
	session.send, err = cipher.NewGCM(txBlock)
	if err != nil {
		return nil, err
	}
	session.version = 3

	proof := hmac.New(sha256.New, keys[32:])
	proof.Write([]byte("WATCH-OK-V3-FIPS"))
	proof.Write(transcript[:])

	reply := make([]byte, 0, 114)
	reply = append(reply, wireProofV3)
	reply = append(reply, salt[16:]...)
	reply = append(reply, watchPub...)
	return proof.Sum(reply), nil
}

func (session *watchLink) open(packet []byte) ([]byte, error) {
	if session.receive == nil || len(packet) < wireHeader+linkOverhead || packet[0] != wireData {
		return nil, errors.New("invalid secure packet")
	}
	count := binary.LittleEndian.Uint64(packet[1:wireHeader])
	if count < session.rx || count == math.MaxUint64 {
		return nil, errors.New("invalid secure counter")
	}
	var nonce [linkNonceSize]byte
	copy(nonce[4:], packet[1:wireHeader])
	plain, err := session.receive.Open(nil, nonce[:], packet[wireHeader:], packet[:wireHeader])
	if err == nil {
		session.rx = count + 1
	}
	return plain, err
}

func (session *watchLink) seal(frame []byte) ([]byte, error) {
	if !session.authenticated || session.tx == math.MaxUint64 {
		return nil, errors.New("session unavailable")
	}
	var header [wireHeader]byte
	header[0] = wireData
	binary.LittleEndian.PutUint64(header[1:], session.tx)
	session.tx++
	var nonce [linkNonceSize]byte
	copy(nonce[4:], header[1:])
	return session.send.Seal(append([]byte(nil), header[:]...), nonce[:], frame, header[:]), nil
}

type controlFrame struct {
	kind    byte
	seq     uint16
	payload []byte
}

func readControlFrame(raw []byte) (controlFrame, error) {
	if len(raw) < frameOverhead || raw[0] != 'S' || raw[1] != 'B' || raw[2] != 1 {
		return controlFrame{}, errors.New("invalid control frame")
	}
	length := int(binary.LittleEndian.Uint16(raw[6:8]))
	if length > maxPayload || len(raw) != frameOverhead+length ||
		binary.LittleEndian.Uint32(raw[len(raw)-4:]) != crc32.ChecksumIEEE(raw[:len(raw)-4]) {
		return controlFrame{}, errors.New("invalid control frame integrity")
	}
	return controlFrame{kind: raw[3], seq: binary.LittleEndian.Uint16(raw[4:6]), payload: raw[8 : len(raw)-4]}, nil
}

func (frame controlFrame) encode() []byte {
	out := []byte{'S', 'B', 1, frame.kind}
	out = binary.LittleEndian.AppendUint16(out, frame.seq)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(frame.payload)))
	out = append(out, frame.payload...)
	return binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(out))
}

func (session *watchLink) reply(psk, packet []byte, device watchDevice) ([]byte, error) {
	if session.receive == nil {
		if len(packet) > 0 && packet[0] >= wirePairReq && packet[0] <= wirePairAbort {
			if session.hub == nil {
				return pairAbort(pairAbortClosed), nil
			}
			return session.hub.handle(packet)
		}
		return session.hello(psk, packet)
	}
	plain, err := session.open(packet)
	if err != nil {
		return nil, err
	}
	frame, err := readControlFrame(plain)
	if err != nil {
		return nil, err
	}
	if !session.authenticated {
		if frame.kind != msgPing || len(frame.payload) != 0 {
			return nil, errors.New("expected authenticated ping")
		}
		session.authenticated = true
	}
	if session.version < 2 && frame.kind == msgChunk && len(frame.payload) >= chunkHeaderLen &&
		(frame.payload[2] == chunkKindFace || frame.payload[2] == chunkKindApp) {
		return session.seal((controlFrame{kind: msgNack, seq: frame.seq}).encode())
	}
	// The keys of a payment card and a new system need a session with keys of its own.
	if session.version < 2 && (frame.kind == msgCardSet || (frame.kind >= msgUpdateQuery && frame.kind <= msgUpdateCancel)) {
		return session.seal((controlFrame{kind: msgNack, seq: frame.seq}).encode())
	}
	answer := dispatchControl(device, frame)
	if answer.kind == 0 {
		return nil, nil // a piece of an update that wants no answer
	}
	return session.seal(answer.encode())
}
