//go:build linux

package main

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The payment card. A Bolt Card is an NFC card (NXP NTAG 424 DNA) that signs
// each tap: the terminal reads a link
//
//	lnurlw://wallet.example/...?p=<card id and counter, encrypted with K1>&c=<MAC under K2>
//
// and asks the owner's own wallet service (LNbits, BTCPay Server, Bolt Card
// Hub) to pay. The service checks both values and its own limits, and refuses
// a counter it has seen. The watch plays the card: it holds K1 and K2 and
// signs, it never holds money and never learns whether the payment went
// through. Formats: github.com/boltcard/boltcard (docs/SPEC.md,
// docs/TEST_VECTORS.md) and NXP AN12196.

const (
	boltCardFile   = "payment-card.json"
	boltMaxCounter = 1<<24 - 1
	boltMaxURL     = 190
	boltMaxName    = 24
)

// aesCMAC is RFC 4493.
func aesCMAC(key, msg []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	double := func(in []byte) []byte {
		out := make([]byte, aes.BlockSize)
		var carry byte
		for i := len(in) - 1; i >= 0; i-- {
			out[i] = in[i]<<1 | carry
			carry = in[i] >> 7
		}
		out[len(out)-1] ^= 0x87 * carry
		return out
	}
	zero := make([]byte, aes.BlockSize)
	block.Encrypt(zero, zero)
	k1 := double(zero)
	last := make([]byte, aes.BlockSize)
	full := (len(msg) - 1) / aes.BlockSize * aes.BlockSize
	if len(msg) == 0 {
		full = 0
	}
	copy(last, msg[full:])
	sub := k1
	if n := len(msg) - full; n < aes.BlockSize {
		last[n] = 0x80
		sub = double(k1)
	}
	mac := make([]byte, aes.BlockSize)
	step := func(in []byte) {
		for i := range mac {
			mac[i] ^= in[i]
		}
		block.Encrypt(mac, mac)
	}
	for off := 0; off < full; off += aes.BlockSize {
		step(msg[off : off+aes.BlockSize])
	}
	for i := range last {
		last[i] ^= sub[i]
	}
	step(last)
	return mac, nil
}

// boltSign makes the p and c values of one tap. pad fills the five bytes the
// format leaves free: random, so that equal counters never look alike.
func boltSign(k1, k2 []byte, uid [7]byte, counter uint32, pad [5]byte) (p, c string, err error) {
	if counter == 0 || counter > boltMaxCounter {
		return "", "", errors.New("card counter out of range")
	}
	ctr := []byte{byte(counter), byte(counter >> 8), byte(counter >> 16)}
	plain := append([]byte{0xC7}, uid[:]...)
	plain = append(append(plain, ctr...), pad[:]...)
	block, err := aes.NewCipher(k1)
	if err != nil {
		return "", "", err
	}
	enc := make([]byte, aes.BlockSize)
	block.Encrypt(enc, plain) // CBC with a zero IV over one block

	sv2 := append([]byte{0x3C, 0xC3, 0x00, 0x01, 0x00, 0x80}, uid[:]...)
	session, err := aesCMAC(k2, append(sv2, ctr...))
	if err != nil {
		return "", "", err
	}
	full, err := aesCMAC(session, nil)
	if err != nil {
		return "", "", err
	}
	mac := make([]byte, 0, 8)
	for i := 1; i < len(full); i += 2 {
		mac = append(mac, full[i])
	}
	return strings.ToUpper(hex.EncodeToString(enc)), strings.ToUpper(hex.EncodeToString(mac)), nil
}

// boltCard is what the wallet service gave the watch, and the tap counter.
type boltCard struct {
	Name    string `json:"name,omitempty"`
	URL     string `json:"url"` // lnurlw://host/path, without p and c
	UID     string `json:"uid"`
	K1      string `json:"k1"`
	K2      string `json:"k2"`
	Counter uint32 `json:"counter"` // the last one used
}

func (b boltCard) decode() (uid [7]byte, k1, k2 []byte, err error) {
	id, err := hex.DecodeString(b.UID)
	if err != nil || len(id) != len(uid) {
		return uid, nil, nil, errors.New("payment card: bad id")
	}
	copy(uid[:], id)
	k1, err1 := hex.DecodeString(b.K1)
	k2, err2 := hex.DecodeString(b.K2)
	if err1 != nil || err2 != nil || len(k1) != 16 || len(k2) != 16 {
		return uid, nil, nil, errors.New("payment card: bad key")
	}
	return uid, k1, k2, nil
}

// checkBoltURL accepts the link of a wallet service: lnurlw:// to a real host.
func checkBoltURL(raw string) error {
	if len(raw) > boltMaxURL {
		return errors.New("payment card: link too long")
	}
	for _, r := range raw {
		if r <= ' ' || r > '~' {
			return errors.New("payment card: link has odd characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "lnurlw") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return errors.New("payment card: not an lnurlw link")
	}
	if q := u.Query(); q.Has("p") || q.Has("c") {
		return errors.New("payment card: the link already carries p or c")
	}
	return nil
}

// Host is the wallet service, shown to the owner.
func (b boltCard) Host() string {
	if u, err := url.Parse(b.URL); err == nil {
		return u.Hostname()
	}
	return ""
}

func (b boltCard) validate() error {
	if err := checkBoltURL(b.URL); err != nil {
		return err
	}
	_, k1, k2, err := b.decode()
	if err != nil {
		return err
	}
	// The factory keys are all zeros: anybody could sign with them.
	if bytes.Equal(k1, make([]byte, 16)) || bytes.Equal(k2, make([]byte, 16)) {
		return errors.New("payment card: the wallet left the factory keys")
	}
	return nil
}

// boltCardStore keeps the card sealed on userdata (secret_store.go).
type boltCardStore struct {
	mu   sync.Mutex
	dir  string
	rand func([]byte) error
}

func (s *boltCardStore) loadLocked() (boltCard, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, boltCardFile))
	if err != nil {
		return boltCard{}, err
	}
	plain, _, err := openSecret(s.dir, boltCardFile, raw)
	if err != nil {
		return boltCard{}, err
	}
	var card boltCard
	if err := json.Unmarshal(plain, &card); err != nil {
		return boltCard{}, err
	}
	return card, card.validate()
}

func (s *boltCardStore) saveLocked(card boltCard) error {
	plain, err := json.Marshal(card)
	if err != nil {
		return err
	}
	return writeSecretFile(s.dir, boltCardFile, plain)
}

func (s *boltCardStore) Load() (boltCard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// Set replaces the card. The same card given again keeps its counter: the
// wallet refuses numbers it has seen.
func (s *boltCardStore) Set(card boltCard) error {
	if err := card.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	card.Counter = 0
	if old, err := s.loadLocked(); err == nil && strings.EqualFold(old.UID, card.UID) {
		card.Counter = old.Counter
	}
	return s.saveLocked(card)
}

func (s *boltCardStore) Remove() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.dir, boltCardFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Tap signs one tap and returns the link the terminal reads. The new counter
// is on the disk before the link leaves: a number is never used twice, not
// even across a crash.
func (s *boltCardStore) Tap() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.loadLocked()
	if err != nil {
		return "", err
	}
	uid, k1, k2, err := card.decode()
	if err != nil {
		return "", err
	}
	card.Counter++
	var pad [5]byte
	if err := s.rand(pad[:]); err != nil {
		return "", err
	}
	p, c, err := boltSign(k1, k2, uid, card.Counter, pad)
	if err != nil {
		return "", err
	}
	if err := s.saveLocked(card); err != nil {
		return "", fmt.Errorf("payment card: counter not saved, nothing signed: %w", err)
	}
	sep := "?"
	if strings.Contains(card.URL, "?") {
		sep = "&"
	}
	return card.URL + sep + "p=" + p + "&c=" + c, nil
}

// ---- the card as a terminal sees it (NFC Forum Type 4 Tag) -------------------

var (
	apduOK         = []byte{0x90, 0x00}
	apduNotFound   = []byte{0x6A, 0x82}
	apduWrongP1P2  = []byte{0x6B, 0x00}
	apduNotAllowed = []byte{0x69, 0x86}
	apduUnknown    = []byte{0x6D, 0x00}
	apduDenied     = []byte{0x69, 0x82}
	apduWrongLen   = []byte{0x67, 0x00}
	ndefAppID      = []byte{0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01}
)

const (
	t4CCFile   = 0xE103
	t4NDEFFile = 0xE104
	t4NDEFSize = 256
)

// The capability container: version 2.0, 256-byte reads, one NDEF file that
// anybody may read and nobody may write.
var t4CC = []byte{0x00, 0x0F, 0x20, 0x01, 0x00, 0x00, 0xFF, 0x04, 0x06, 0xE1, 0x04,
	t4NDEFSize >> 8, t4NDEFSize & 0xFF, 0x00, 0xFF}

// type4Card answers the commands of one terminal. sign is called once per
// contact, when the terminal first asks for the message.
type type4Card struct {
	sign     func() (string, error)
	selected bool
	file     uint16
	ndef     []byte
	read     int // how far into the message the terminal has read
}

// Done says that the terminal has read the whole message.
func (t *type4Card) Done() bool { return len(t.ndef) > 0 && t.read >= len(t.ndef) }

func ndefURIFile(link string) ([]byte, error) {
	// One short well-known record of type "U", no prefix abbreviation.
	if len(link)+1 > 255 {
		return nil, errors.New("link too long for one record")
	}
	msg := append([]byte{0xD1, 0x01, byte(len(link) + 1), 'U', 0x00}, link...)
	if len(msg)+2 > t4NDEFSize {
		return nil, errors.New("link too long for the card")
	}
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...), nil
}

func (t *type4Card) Handle(cmd []byte) []byte {
	if len(cmd) < 4 {
		return apduWrongLen
	}
	if cmd[0] != 0x00 {
		return []byte{0x6E, 0x00} // class not supported
	}
	switch cmd[1] {
	case 0xA4:
		if len(cmd) < 5 || len(cmd) < 5+int(cmd[4]) {
			return apduWrongLen
		}
		data := cmd[5 : 5+int(cmd[4])]
		if cmd[2] == 0x04 { // by application name
			t.selected, t.file = bytes.Equal(data, ndefAppID), 0
			if !t.selected {
				return apduNotFound
			}
			return apduOK
		}
		if cmd[2] != 0x00 || len(data) != 2 {
			return apduWrongP1P2
		}
		id := binary.BigEndian.Uint16(data)
		if !t.selected || (id != t4CCFile && id != t4NDEFFile) {
			return apduNotFound
		}
		if id == t4NDEFFile && t.ndef == nil {
			link, err := t.sign()
			if err != nil {
				return apduNotFound
			}
			if t.ndef, err = ndefURIFile(link); err != nil {
				return apduNotFound
			}
		}
		t.file = id
		return apduOK
	case 0xB0:
		var content []byte
		switch t.file {
		case t4CCFile:
			content = t4CC
		case t4NDEFFile:
			content = t.ndef
		default:
			return apduNotAllowed
		}
		if cmd[2]&0x80 != 0 {
			return apduWrongP1P2
		}
		off, want := int(cmd[2])<<8|int(cmd[3]), 256
		if len(cmd) >= 5 && cmd[4] != 0 {
			want = int(cmd[4])
		}
		if off >= len(content) {
			return apduWrongP1P2
		}
		end := min(off+want, len(content))
		if t.file == t4NDEFFile {
			t.read = max(t.read, end)
		}
		return append(append([]byte(nil), content[off:end]...), apduOK...)
	case 0xD6: // UPDATE BINARY: this card is read-only
		return apduDenied
	}
	return apduUnknown
}
