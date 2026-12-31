//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeNCI is a controller with a terminal in front of it. It checks the order
// of the start-up commands and gives one credit at a time.
type fakeNCI struct {
	mu      sync.Mutex
	power   bool
	closed  bool
	started []string
	out     [][]byte
	in      []byte // the card's answer so far
	script  func(f *fakeNCI)
	answer  chan []byte
	maxData byte
	refuse  string // command to refuse, "gid/oid"
	mute    bool
}

func (f *fakeNCI) Power(on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.power = on
	f.out, f.in = nil, nil // a chip without power forgets everything
	return nil
}
func (f *fakeNCI) Close() error { f.mu.Lock(); f.closed = true; f.mu.Unlock(); return nil }
func (f *fakeNCI) push(p ...byte) {
	f.mu.Lock()
	f.out = append(f.out, p)
	f.mu.Unlock()
}
func (f *fakeNCI) Read() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.out) == 0 {
		return nil, nil
	}
	p := f.out[0]
	f.out = f.out[1:]
	return p, nil
}

func (f *fakeNCI) Write(p []byte) error {
	if !f.power {
		return errors.New("no power")
	}
	if len(p) != 3+int(p[2]) {
		return errors.New("bad length")
	}
	if p[0]&0xE0 == nciData {
		f.in = append(f.in, p[3:]...)
		if int(p[2]) > int(f.maxData) {
			return errors.New("packet over the limit")
		}
		f.push(nciNtf, 0x06, 3, 1, 0, 1)
		if p[0]&0x10 == 0 {
			f.answer <- f.in
			f.in = nil
		}
		return nil
	}
	if f.mute {
		return nil
	}
	id := hex.EncodeToString([]byte{p[0] & 0x0F}) + "/" + hex.EncodeToString(p[1:2])
	f.started = append(f.started, id)
	if id == f.refuse {
		f.push(nciRsp|p[0]&0x0F, p[1], 1, 0x05)
		return nil
	}
	f.push(nciRsp|p[0]&0x0F, p[1], 1, 0)
	switch id {
	case "00/00":
		f.push(nciNtf, 0x00, 5, 0x02, 0x00, 0x20, 0x04, 0x00)
	case "01/03":
		if f.script != nil {
			go f.script(f)
		}
	}
	return nil
}

func (f *fakeNCI) activate() {
	f.push(nciNtf|1, 0x05, 7, 0x01, 0x02, 0x04, 0x80, f.maxData, 1, 0)
}

// ask sends one command as a terminal does, in two pieces.
func (f *fakeNCI) ask(cmd []byte) []byte {
	half := len(cmd) / 2
	f.push(append([]byte{nciData | 0x10, 0, byte(half)}, cmd[:half]...)...)
	f.push(append([]byte{nciData, 0, byte(len(cmd) - half)}, cmd[half:]...)...)
	select {
	case a := <-f.answer:
		return a
	case <-time.After(3 * time.Second):
		return nil
	}
}

func testPay(t *testing.T, port *fakeNCI) (*payManager, chan payPhase) {
	t.Helper()
	port.answer = make(chan []byte, 4)
	if port.maxData == 0 {
		port.maxData = 200
	}
	p := newPayManager(t.TempDir(), nil)
	p.prepare = func() error { return nil }
	p.open = func() (nciPort, error) { return port, nil }
	events := make(chan payPhase, 16)
	p.onEvent = func(ph payPhase) { events <- ph }
	card := testBoltCard()
	if err := p.setCard(&card); err != nil {
		t.Fatal(err)
	}
	return p, events
}

func waitPhase(t *testing.T, ch chan payPhase, want payPhase) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("phase %d, want %d", got, want)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("phase %d never came", want)
	}
}

func TestPayOneContactGivesOneValidLink(t *testing.T) {
	links := make(chan string, 1)
	port := &fakeNCI{maxData: 60} // answers must be cut
	port.script = func(f *fakeNCI) {
		f.activate()
		links <- terminal(t, f.ask, 200)
		f.push(nciNtf|1, 0x06, 2, 0x03, 0x02)
	}
	p, events := testPay(t, port)
	p.Start(context.Background())
	waitPhase(t, events, payReady)
	waitPhase(t, events, payRead)
	if n := verifyTap(t, <-links); n != 1 {
		t.Fatalf("counter %d", n)
	}
	if port.power || !port.closed {
		t.Fatal("the controller stayed on")
	}
	if want := []string{"00/00", "00/01", "01/00", "00/02", "01/01", "01/03"}; len(port.started) != len(want) {
		t.Fatalf("commands %v", port.started)
	}
	if card, _ := p.store.Load(); card.Counter != 1 {
		t.Fatalf("stored counter %d", card.Counter)
	}
}

// A terminal that only looks, or a contact lost half way, does not end the
// window: the next contact pays.
func TestPayLostContactThenAnother(t *testing.T) {
	links := make(chan string, 1)
	port := &fakeNCI{}
	port.script = func(f *fakeNCI) {
		f.activate()
		f.ask([]byte{0x00, 0xA4, 0x04, 0x00, 0x07, 0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01})
		f.push(nciNtf|1, 0x06, 2, 0x03, 0x02)
		time.Sleep(50 * time.Millisecond)
		f.activate()
		links <- terminal(t, f.ask, 100)
		f.push(nciNtf|1, 0x06, 2, 0x03, 0x02)
	}
	p, events := testPay(t, port)
	p.Start(context.Background())
	waitPhase(t, events, payReady)
	waitPhase(t, events, payRead)
	verifyTap(t, <-links)
}

func TestPayStopPowersOff(t *testing.T) {
	port := &fakeNCI{}
	p, events := testPay(t, port)
	p.Start(context.Background())
	p.Start(context.Background()) // a second one changes nothing
	waitPhase(t, events, payReady)
	p.Stop()
	waitPhase(t, events, payIdle)
	if port.power || !port.closed {
		t.Fatal("the controller stayed on")
	}
	p.Stop()
}

// Leaving the screen and coming straight back opens a new window, after the
// old one has let go of the controller.
func TestPayCloseThenStartAtOnce(t *testing.T) {
	port := &fakeNCI{}
	p, events := testPay(t, port)
	p.Start(context.Background())
	waitPhase(t, events, payReady)
	for i := 0; i < 5; i++ {
		p.Close()
		p.Start(context.Background())
	}
	waitPhase(t, events, payReady)
	if v := p.View(); v.Phase != payReady || !port.power {
		t.Fatalf("phase %d, power %v", v.Phase, port.power)
	}
	p.Stop()
	waitPhase(t, events, payIdle)
	if port.power {
		t.Fatal("the controller stayed on")
	}
}

func TestPayFailuresPowerOff(t *testing.T) {
	for name, port := range map[string]*fakeNCI{
		"refused command": {refuse: "01/01"},
		"silent chip":     {mute: true},
	} {
		p, events := testPay(t, port)
		p.Start(context.Background())
		waitPhase(t, events, payFailed)
		if port.power || !port.closed {
			t.Errorf("%s: the controller stayed on", name)
		}
	}
	p, events := testPay(t, &fakeNCI{})
	if err := p.setCard(nil); err != nil {
		t.Fatal(err)
	}
	opened := false
	p.open = func() (nciPort, error) { opened = true; return nil, errors.New("no") }
	p.Start(context.Background())
	waitPhase(t, events, payFailed)
	if opened {
		t.Error("the controller was opened without a card")
	}
}

func cardSetMessage(t *testing.T, name, link string) []byte {
	msg := append(hexBytes(t, boltUID+boltK1+boltK2), byte(len(name)))
	return append(append(append(msg, name...), byte(len(link))), link...)
}

func TestPaymentCardFromThePhone(t *testing.T) {
	fx := newUIFixture(t, 456)
	fx.rt.pay = newPayManager(t.TempDir(), nil)
	bridge := &osWatchBridge{rt: fx.rt}
	if got := bridge.paymentCardInfo(); !bytes.Equal(got, []byte{0}) {
		t.Fatalf("no card: %x", got)
	}
	if err := bridge.setPaymentCard(cardSetMessage(t, "Daily", testBoltCard().URL)); err != nil {
		t.Fatal(err)
	}
	info := bridge.paymentCardInfo()
	if !bytes.Contains(info, []byte("Daily")) || !bytes.Contains(info, []byte("wallet.example")) || !bytes.Contains(info, []byte(boltUID)) {
		t.Fatalf("info %q", info)
	}
	if bytes.Contains(info, hexBytes(t, boltK1)) || bytes.Contains(info, []byte(boltK1)) {
		t.Fatal("a key went back out")
	}
	good := cardSetMessage(t, "Daily", testBoltCard().URL)
	for i := 1; i < len(good); i++ {
		if bridge.setPaymentCard(good[:i]) == nil {
			t.Fatalf("a message cut at %d was accepted", i)
		}
	}
	if bridge.setPaymentCard(append(good, 0)) == nil {
		t.Fatal("trailing bytes accepted")
	}
	if _, ok := fx.rt.pay.Card(); !ok {
		t.Fatal("a refused message removed the card")
	}
	if err := bridge.setPaymentCard(nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := fx.rt.pay.Card(); ok {
		t.Fatal("the card is still there")
	}
}

// At boot the card can be asked for before it can be read.
func TestPaymentCardReadAgainAfterAFailure(t *testing.T) {
	p := newPayManager(t.TempDir(), nil)
	if _, ok := p.Card(); ok {
		t.Fatal("a card out of nothing")
	}
	if err := p.store.Set(testBoltCard()); err != nil { // appears later, not through setCard
		t.Fatal(err)
	}
	if _, ok := p.Card(); ok {
		t.Fatal("the disk was read again at once")
	}
	p.retryCard = time.Now()
	if card, ok := p.Card(); !ok || card.K1 != "" {
		t.Fatalf("card not found again: %v", ok)
	}
}

func TestPayScreenFollowsTheSetting(t *testing.T) {
	fx := newUIFixture(t, 456)
	port := &fakeNCI{}
	p, events := testPay(t, port)
	fx.rt.pay = p
	open := func() {
		fx.ui.mu.Lock()
		fx.ui.openNamedLocked("pay", false)
		fx.ui.trackRouteLocked()
		work := fx.ui.takePostLocked()
		fx.ui.mu.Unlock()
		for _, fn := range work {
			fn()
		}
	}
	open() // setting off
	if p.View().Phase != payIdle || port.power {
		t.Fatal("NFC powered with the setting off")
	}
	if _, err := fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.NFC = true; return nil }); err != nil {
		t.Fatal(err)
	}
	fx.ui.mu.Lock()
	fx.ui.goHomeLocked()
	fx.ui.trackRouteLocked()
	fx.ui.mu.Unlock()
	open()
	waitPhase(t, events, payReady)
	fx.ui.mu.Lock()
	lit := fx.ui.payLitLocked()
	fx.ui.goHomeLocked()
	fx.ui.trackRouteLocked()
	work := fx.ui.takePostLocked()
	fx.ui.mu.Unlock()
	if !lit {
		t.Error("the screen may go dark while the card is being offered")
	}
	for _, fn := range work {
		fn()
	}
	waitPhase(t, events, payIdle)
	if port.power {
		t.Fatal("leaving the screen left NFC on")
	}
}
