//go:build linux

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func hexBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 4493, section 4.
func TestAESCMACVectors(t *testing.T) {
	key := hexBytes(t, "2b7e151628aed2a6abf7158809cf4f3c")
	msg := hexBytes(t, "6bc1bee22e409f96e93d7e117393172aae2d8a571e03ac9c9eb76fac45af8e5130c81c46a35ce411e5fbc1191a0a52eff69f2445df4f9b17ad2b417be66c3710")
	for n, want := range map[int]string{
		0:  "bb1d6929e95937287fa37d129b756746",
		16: "070a16b46b4d4144f79bdd9dd04a287c",
		40: "dfa66747de9ae63030ca32611497c827",
		64: "51f0bebf7e3b9d92fc49741779363cfe",
	} {
		if got, err := aesCMAC(key, msg[:n]); err != nil || hex.EncodeToString(got) != want {
			t.Errorf("%d bytes: %x %v, want %s", n, got, err, want)
		}
	}
}

const (
	boltK1  = "0c3b25d92b38ae443229dd59ad34b85d"
	boltK2  = "b45775776cb224c75bcde7ca3704e933"
	boltUID = "04996c6a926980"
)

// The vectors published by the Bolt Card project, made with a real card. The
// free bytes of p are what that card put there: read them back and sign again.
func TestBoltSignMatchesARealCard(t *testing.T) {
	block, _ := aes.NewCipher(hexBytes(t, boltK1))
	for _, v := range []struct {
		p, c    string
		counter uint32
	}{
		{"4E2E289D945A66BB13377A728884E867", "E19CCB1FED8892CE", 3},
		{"00F48C4F8E386DED06BCDC78FA92E2FE", "66B4826EA4C155B4", 5},
		{"0DBF3C59B59B0638D60B5842A997D4D1", "CC61660C020B4D96", 7},
	} {
		plain := make([]byte, 16)
		block.Decrypt(plain, hexBytes(t, v.p))
		var uid [7]byte
		var pad [5]byte
		copy(uid[:], hexBytes(t, boltUID))
		copy(pad[:], plain[11:])
		p, c, err := boltSign(hexBytes(t, boltK1), hexBytes(t, boltK2), uid, v.counter, pad)
		if err != nil || p != v.p || c != v.c {
			t.Errorf("counter %d: p=%s c=%s %v, want %s %s", v.counter, p, c, err, v.p, v.c)
		}
	}
	if _, _, err := boltSign(hexBytes(t, boltK1), hexBytes(t, boltK2), [7]byte{}, boltMaxCounter+1, [5]byte{}); err == nil {
		t.Error("a counter that does not fit was signed")
	}
}

func testBoltCard() boltCard {
	return boltCard{Name: "Daily", URL: "lnurlw://wallet.example/boltcards/api/v1/scan/abc", UID: boltUID, K1: boltK1, K2: boltK2}
}

func testBoltStore(t *testing.T) *boltCardStore {
	return &boltCardStore{dir: t.TempDir(), rand: func(b []byte) error { _, err := rand.Read(b); return err }}
}

// verifyTap does what a wallet service does with a link.
func verifyTap(t *testing.T, link string) uint32 {
	t.Helper()
	m := regexp.MustCompile(`[?&]p=([0-9A-F]{32})&c=([0-9A-F]{16})$`).FindStringSubmatch(link)
	if m == nil {
		t.Fatalf("link %q", link)
	}
	block, _ := aes.NewCipher(hexBytes(t, boltK1))
	plain := make([]byte, 16)
	block.Decrypt(plain, hexBytes(t, m[1]))
	if plain[0] != 0xC7 || hex.EncodeToString(plain[1:8]) != boltUID {
		t.Fatalf("card data %x", plain)
	}
	session, _ := aesCMAC(hexBytes(t, boltK2), append(hexBytes(t, "3cc300010080"), plain[1:11]...))
	full, _ := aesCMAC(session, nil)
	for i, b := range hexBytes(t, m[2]) {
		if b != full[2*i+1] {
			t.Fatal("the wallet would refuse this MAC")
		}
	}
	return uint32(plain[8]) | uint32(plain[9])<<8 | uint32(plain[10])<<16
}

func TestBoltCounterNeverRepeats(t *testing.T) {
	s := testBoltStore(t)
	if _, err := s.Tap(); err == nil {
		t.Fatal("signed without a card")
	}
	if err := s.Set(testBoltCard()); err != nil {
		t.Fatal(err)
	}
	for want := uint32(1); want <= 3; want++ {
		link, err := (&boltCardStore{dir: s.dir, rand: s.rand}).Tap() // as after a restart
		if err != nil || verifyTap(t, link) != want {
			t.Fatalf("tap %d: %s %v", want, link, err)
		}
	}
	// The same card given again goes on counting; another one starts over.
	if err := s.Set(testBoltCard()); err != nil {
		t.Fatal(err)
	}
	if card, _ := s.Load(); card.Counter != 3 {
		t.Fatalf("counter %d after the same card", card.Counter)
	}
	raw, _ := os.ReadFile(filepath.Join(s.dir, boltCardFile))
	if bytes.Contains(raw, []byte(boltK1)) || bytes.Contains(raw, []byte("wallet.example")) {
		t.Fatal("the card is on the disk in the clear")
	}
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tap(); err == nil {
		t.Fatal("signed with a removed card")
	}
}

func TestBoltNothingIsSignedIfTheCounterCannotBeSaved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	s := testBoltStore(t)
	if err := s.Set(testBoltCard()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(s.dir, 0o700)
	if link, err := s.Tap(); err == nil || link != "" {
		t.Fatalf("signed %q with a counter that is not on the disk", link)
	}
}

// The longest link the store accepts still fits the message a terminal reads.
func TestBoltLongestLinkFits(t *testing.T) {
	s := testBoltStore(t)
	card := testBoltCard()
	card.URL += strings.Repeat("a", boltMaxURL-len(card.URL))
	if err := s.Set(card); err != nil {
		t.Fatal(err)
	}
	link, err := s.Tap()
	if err != nil {
		t.Fatal(err)
	}
	if file, err := ndefURIFile(link); err != nil || len(file) > t4NDEFSize {
		t.Fatalf("%d bytes: %v", len(file), err)
	}
}

func TestBoltCardRefusesBadData(t *testing.T) {
	bad := map[string]func(*boltCard){
		"web link":      func(b *boltCard) { b.URL = "https://wallet.example/x" },
		"no host":       func(b *boltCard) { b.URL = "lnurlw:///x" },
		"login in link": func(b *boltCard) { b.URL = "lnurlw://a:b@wallet.example/x" },
		"p in link":     func(b *boltCard) { b.URL += "?p=1" },
		"control chars": func(b *boltCard) { b.URL += "\n" },
		"long link":     func(b *boltCard) { b.URL += strings.Repeat("a", boltMaxURL) },
		"factory key 1": func(b *boltCard) { b.K1 = strings.Repeat("0", 32) },
		"factory key 2": func(b *boltCard) { b.K2 = strings.Repeat("0", 32) },
		"short key":     func(b *boltCard) { b.K1 = "00ff" },
		"short id":      func(b *boltCard) { b.UID = "0499" },
	}
	for name, change := range bad {
		card := testBoltCard()
		change(&card)
		if testBoltStore(t).Set(card) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// terminal reads the card the way a point of sale does (NFC Forum Type 4 Tag).
func terminal(t *testing.T, answer func([]byte) []byte, step int) string {
	t.Helper()
	ask := func(cmd string) []byte {
		out := answer(hexBytes(t, cmd))
		if len(out) < 2 || !bytes.Equal(out[len(out)-2:], apduOK) {
			t.Fatalf("%s: %x", cmd, out)
		}
		return out[:len(out)-2]
	}
	ask("00A4040007D276000085010100")
	ask("00A4000C02E103")
	if cc := ask("00B000000F"); len(cc) != 15 || cc[2] != 0x20 || !bytes.Equal(cc[9:11], []byte{0xE1, 0x04}) {
		t.Fatalf("capability container %x", cc)
	}
	ask("00A4000C02E104")
	size := ask("00B0000002")
	n := int(size[0])<<8 | int(size[1])
	var msg []byte
	for len(msg) < n {
		off := 2 + len(msg)
		msg = append(msg, ask(hex.EncodeToString([]byte{0x00, 0xB0, byte(off >> 8), byte(off), byte(min(step, n-len(msg)))}))...)
	}
	if msg[0] != 0xD1 || int(msg[2]) != len(msg)-4 || msg[3] != 'U' || msg[4] != 0 {
		t.Fatalf("NDEF %x", msg)
	}
	return string(msg[5:])
}

func TestType4CardGivesOneLinkPerContact(t *testing.T) {
	for _, step := range []int{7, 59, 128, 255} {
		signed := 0
		card := &type4Card{sign: func() (string, error) { signed++; return "lnurlw://wallet.example/x?p=00&c=11", nil }}
		if card.Done() {
			t.Fatal("done before the terminal came")
		}
		if got := terminal(t, card.Handle, step); got != "lnurlw://wallet.example/x?p=00&c=11" {
			t.Fatalf("read %q", got)
		}
		if signed != 1 || !card.Done() {
			t.Fatalf("step %d: signed %d times, done %v", step, signed, card.Done())
		}
		terminal(t, card.Handle, step) // some terminals read twice
		if signed != 1 {
			t.Fatal("a second read used another counter")
		}
	}
}

func TestType4CardRefusals(t *testing.T) {
	card := &type4Card{sign: func() (string, error) { return "", errors.New("no card") }}
	for cmd, want := range map[string][]byte{
		"":                         apduWrongLen,
		"00A40400":                 apduWrongLen,
		"00A40400FFD2":             apduWrongLen,
		"00A4040007A0000000041010": apduNotFound, // a bank card
		"00A4000C02E104":           apduNotFound, // file before application
		"00B0000002":               apduNotAllowed,
		"00D6000002ABCD":           apduDenied,
		"0060000000":               apduUnknown,
		"9060000000":               {0x6E, 0x00},
	} {
		if got := card.Handle(hexBytes(t, cmd)); !bytes.Equal(got, want) {
			t.Errorf("%s: %x, want %x", cmd, got, want)
		}
	}
	card.Handle(hexBytes(t, "00A4040007D2760000850101"))
	if got := card.Handle(hexBytes(t, "00A4000C02E104")); !bytes.Equal(got, apduNotFound) || card.Done() {
		t.Errorf("without a signature: %x done=%v", got, card.Done())
	}
}

func FuzzType4Card(f *testing.F) {
	f.Add([]byte{0x00, 0xA4, 0x04, 0x00, 0x07, 0xD2, 0x76, 0, 0, 0x85, 1, 1}, []byte{0, 0xB0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		card := &type4Card{sign: func() (string, error) { return "lnurlw://x/?p=1&c=2", nil }}
		for _, cmd := range [][]byte{a, b, a} {
			if out := card.Handle(cmd); len(out) < 2 || len(out) > 258 {
				t.Fatalf("%x -> %d bytes", cmd, len(out))
			}
		}
	})
}
