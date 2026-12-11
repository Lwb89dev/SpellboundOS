//go:build linux

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Every unit used to advertise the same Bluetooth address, so anyone with a
// scanner could tell a SpellboundOS watch from any other device and follow
// its wearer. Each watch now draws its own address once and keeps it next to
// the pairing key (they share a lifetime: with no userdata both are new on
// every boot).
//
// It stays a fixed address per watch rather than a rotating one because the
// Android companion reconnects with getRemoteDevice(savedAddress).
const bleAddrFile = "ble/addr"

// bleAddress is a Bluetooth device address in display order (most significant
// octet first).
type bleAddress [6]byte

func (a bleAddress) String() string {
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", a[0], a[1], a[2], a[3], a[4], a[5])
}

// controllerBytes is the order the controller's vendor command takes: least
// significant octet first.
func (a bleAddress) controllerBytes() []byte {
	return []byte{a[5], a[4], a[3], a[2], a[1], a[0]}
}

// valid reports whether the address is one this code would have generated: a
// locally administered, unicast address. A public address carries an
// IEEE-assigned prefix; a made-up one must not pose as somebody's.
func (a bleAddress) valid() bool {
	return a[0]&0x03 == 0x02
}

func newBLEAddress() (bleAddress, error) {
	var a bleAddress
	if _, err := io.ReadFull(rand.Reader, a[:]); err != nil {
		return bleAddress{}, err
	}
	a[0] = a[0]&^0x01 | 0x02
	return a, nil
}

func parseBLEAddress(text string) (bleAddress, error) {
	var a bleAddress
	parts := strings.Split(strings.TrimSpace(text), ":")
	if len(parts) != 6 {
		return a, errors.New("expected six colon-separated octets")
	}
	for i, part := range parts {
		if len(part) != 2 {
			return a, errors.New("each octet needs two hex digits")
		}
		var v byte
		for _, ch := range strings.ToLower(part) {
			switch {
			case ch >= '0' && ch <= '9':
				v = v<<4 | byte(ch-'0')
			case ch >= 'a' && ch <= 'f':
				v = v<<4 | byte(ch-'a'+10)
			default:
				return a, errors.New("octets are hexadecimal")
			}
		}
		a[i] = v
	}
	if !a.valid() {
		return a, errors.New("not a locally administered unicast address")
	}
	return a, nil
}

// loadOrCreateBLEAddress returns this watch's address, drawing and storing one
// the first time. A missing or damaged record is replaced: unlike the pairing
// key it holds no secret, and the phone simply scans again.
func loadOrCreateBLEAddress(stateDir string) (addr bleAddress, created bool, err error) {
	path := filepath.Join(stateDir, bleAddrFile)
	if raw, readErr := os.ReadFile(path); readErr == nil {
		if a, parseErr := parseBLEAddress(string(raw)); parseErr == nil {
			return a, false, nil
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return bleAddress{}, false, readErr
	}
	addr, err = writeNewBLEAddress(path)
	return addr, err == nil, err
}

// rotateBLEAddress replaces the stored address with a fresh one.
func rotateBLEAddress(stateDir string) (bleAddress, error) {
	return writeNewBLEAddress(filepath.Join(stateDir, bleAddrFile))
}

func writeNewBLEAddress(path string) (bleAddress, error) {
	addr, err := newBLEAddress()
	if err != nil {
		return bleAddress{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return bleAddress{}, err
	}
	if err := atomicWriteFile(path, []byte(addr.String()+"\n"), 0o600); err != nil {
		return bleAddress{}, err
	}
	return addr, nil
}
