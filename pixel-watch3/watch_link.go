package main

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	wireHello     = 1
	wireProof     = 2
	wireData      = 3
	wireHeader    = 9
	frameOverhead = 12
	maxPayload    = 256
	maxPacket     = frameOverhead + maxPayload + wireHeader + chacha20poly1305.Overhead
)

type watchLink struct {
	send, receive cipher.AEAD
	tx, rx        uint64
	authenticated bool
}

func (session *watchLink) hello(psk, packet []byte) ([]byte, error) {
	if len(packet) != 17 || packet[0] != wireHello || session.receive != nil {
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
	proof := hmac.New(sha256.New, keys[32:])
	proof.Write([]byte("WATCH-OK"))
	proof.Write(salt[:])
	reply := append([]byte{wireProof}, salt[16:]...)
	return proof.Sum(reply), nil
}

func (session *watchLink) open(packet []byte) ([]byte, error) {
	if session.receive == nil || len(packet) < wireHeader+chacha20poly1305.Overhead || packet[0] != wireData {
		return nil, errors.New("invalid secure packet")
	}
	count := binary.LittleEndian.Uint64(packet[1:wireHeader])
	if count < session.rx || count == math.MaxUint64 {
		return nil, errors.New("invalid secure counter")
	}
	var nonce [chacha20poly1305.NonceSize]byte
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
	var nonce [chacha20poly1305.NonceSize]byte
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
	return session.seal(dispatchControl(device, frame).encode())
}
