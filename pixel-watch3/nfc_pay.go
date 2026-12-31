//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Paying: the wearer opens the Pay screen, the NFC controller is powered and
// answers as the payment card for one contact or one minute, then it is
// powered off again. Closed, the watch cannot be read by anybody walking past,
// and NFC costs no battery.

const (
	payWindow     = 60 * time.Second
	paySN220      = "sn220_i2c.ko"
	payDonePeriod = 4 * time.Second // how long the result stays up
	payCardRetry  = 5 * time.Second
)

type payPhase int

const (
	payIdle     payPhase = iota
	payStarting          // the controller is coming up
	payReady             // hold the watch to the terminal
	payRead              // the terminal has the signed link
	payTimeout
	payFailed
)

type payView struct {
	Phase payPhase
	Until time.Time // end of the window, while ready
	Since time.Time
	Card  string
}

type payManager struct {
	store *boltCardStore
	logs  func(level, format string, args ...any)
	open  func() (nciPort, error)
	// prepare hands the enable pin to the driver, and loads it the first time.
	prepare func() error
	onEvent func(payPhase)

	mu             sync.Mutex
	view           payView
	card           boltCard // without its keys
	hasCard, known bool
	retryCard      time.Time // no card found: when to look again
	cancel         context.CancelFunc
	closing        bool // cancel has been called
	done           chan struct{}
}

func newPayManager(dir string, logs *RingLog) *payManager {
	return &payManager{
		store: &boltCardStore{dir: dir, rand: func(b []byte) error { _, err := rand.Read(b); return err }},
		logs: func(level, format string, args ...any) {
			if logs != nil {
				logs.Log(level, "nfc", format, args...)
			}
		},
		open:    openSN220,
		prepare: prepareSN220,
	}
}

func sn220Loaded() bool {
	_, err := os.Stat(sn220Device)
	return err == nil
}

// prepareSN220 loads the stock NFC driver the first time it is needed. The
// driver wants the enable pin that `power nfc boot` holds low.
func prepareSN220() error {
	if sn220Loaded() {
		return nil
	}
	watchNFC.release()
	var out bytes.Buffer
	if err := runDiagCommand(&out, []string{"insmod-vendor", paySN220}); err != nil {
		_, _ = watchNFC.set(false) // without a driver the chip must not stay on
		return err
	}
	for i := 0; i < 50; i++ {
		if sn220Loaded() {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("the NFC driver made no device")
}

func (p *payManager) View() payView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.view
}

// Card returns the card without touching the disk every time the UI draws. Only
// a card that was read is kept: early in the boot the storage or the hardware
// identifiers that open it are not there yet, so "no card" is asked again.
func (p *payManager) Card() (boltCard, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := time.Now(); !p.known && !now.Before(p.retryCard) {
		card, err := p.store.Load()
		p.card, p.hasCard, p.known = card, err == nil, err == nil
		p.retryCard = now.Add(payCardRetry)
		p.card.K1, p.card.K2 = "", ""
	}
	return p.card, p.hasCard
}

// setCard stores the card from the phone; a nil one removes it.
func (p *payManager) setCard(card *boltCard) error {
	p.Stop()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.known, p.hasCard, p.retryCard = false, false, time.Time{}
	if card == nil {
		return p.store.Remove()
	}
	return p.store.Set(*card)
}

func (p *payManager) setPhase(phase payPhase, until time.Time) {
	p.mu.Lock()
	p.view.Phase, p.view.Until, p.view.Since = phase, until, time.Now()
	fn := p.onEvent
	p.mu.Unlock()
	if fn != nil {
		fn(phase)
	}
}

// Start opens a payment window. It does nothing if one is open; one that is
// still closing is waited for first, there is only one controller.
func (p *payManager) Start(parent context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil && !p.closing {
		return
	}
	before := p.done
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	p.cancel, p.done, p.closing = cancel, done, false
	p.view = payView{Phase: payStarting, Since: time.Now()}
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		window, end := context.WithTimeout(ctx, payWindow)
		phase, err := p.run(window)
		end()
		cancel()
		if err != nil {
			p.logs("warn", "payment window: %v", err)
		}
		p.mu.Lock()
		current := p.done == done
		if current {
			p.cancel, p.done, p.closing = nil, nil, false
		}
		p.mu.Unlock()
		if current { // a newer window tells its own story
			p.setPhase(phase, time.Time{})
		}
	}()
}

// Close ends the window without waiting for it.
func (p *payManager) Close() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel == nil {
		none := make(chan struct{})
		close(none)
		return none
	}
	p.closing = true
	p.cancel()
	return p.done
}

// Stop closes the window and waits until the controller is off.
func (p *payManager) Stop() { <-p.Close() }

func (p *payManager) run(ctx context.Context) (phase payPhase, err error) {
	card, err := p.store.Load()
	if err != nil {
		return payFailed, err
	}
	p.mu.Lock()
	p.view.Card = card.Name
	p.mu.Unlock()
	if err := p.prepare(); err != nil {
		return payFailed, err
	}
	port, err := p.open()
	if err != nil {
		return payFailed, err
	}
	defer func() {
		// Off, whatever happened: this is the promise of the setting.
		if offErr := port.Power(false); offErr != nil && err == nil {
			err = offErr
		}
		_ = port.Close()
	}()
	nci := newNCICard(port)
	if err := nci.start(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			return payIdle, nil
		}
		return payFailed, err
	}
	deadline, _ := ctx.Deadline()
	p.setPhase(payReady, deadline)
	switch err := nci.serve(ctx, func() *type4Card { return &type4Card{sign: p.store.Tap} }); {
	case err == nil:
		p.logs("info", "a terminal has read the payment card")
		return payRead, nil
	case errors.Is(err, context.DeadlineExceeded):
		return payTimeout, nil
	case errors.Is(err, context.Canceled):
		return payIdle, nil
	default:
		return payFailed, err
	}
}

// ---- the card from the phone -------------------------------------------------

const (
	// msgCardSet (phone to watch): id (7), K1 (16), K2 (16), then the name and
	// the link, each with its length in front (u8). With no payload it removes
	// the card. Answered with an ack, or a nack if the card is refused.
	msgCardSet = 0x59
	// msgCardQuery asks which card there is; msgCardInfo answers: u8 1 or 0,
	// then name, host and id. The keys never go back out.
	msgCardQuery = 0x5A
	msgCardInfo  = 0x5B
)

type watchCardSink interface {
	setPaymentCard(payload []byte) error
	paymentCardInfo() []byte
}

func takeShort(b []byte) (string, []byte, bool) {
	if len(b) < 1 || len(b) < 1+int(b[0]) {
		return "", nil, false
	}
	return string(b[1 : 1+int(b[0])]), b[1+int(b[0]):], true
}

func decodeCardSet(b []byte) (boltCard, error) {
	bad := errors.New("payment card: malformed message")
	if len(b) < 39 {
		return boltCard{}, bad
	}
	card := boltCard{UID: fmt.Sprintf("%x", b[:7]), K1: fmt.Sprintf("%x", b[7:23]), K2: fmt.Sprintf("%x", b[23:39])}
	var ok bool
	rest := b[39:]
	if card.Name, rest, ok = takeShort(rest); !ok {
		return boltCard{}, bad
	}
	if card.URL, rest, ok = takeShort(rest); !ok || len(rest) != 0 {
		return boltCard{}, bad
	}
	card.Name = truncateUTF8(strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7F {
			return -1
		}
		return r
	}, strings.ToValidUTF8(card.Name, ""))), boltMaxName)
	return card, card.validate()
}

func (b *osWatchBridge) setPaymentCard(payload []byte) error {
	if b.rt == nil || b.rt.pay == nil {
		return errors.New("payments unavailable")
	}
	var card *boltCard
	if len(payload) > 0 {
		c, err := decodeCardSet(payload)
		if err != nil {
			return err
		}
		card = &c
	}
	if err := b.rt.pay.setCard(card); err != nil {
		return err
	}
	b.rt.pay.logs("info", "payment card changed from the phone (present: %v)", card != nil)
	if b.rt.ui != nil {
		b.rt.ui.requestDirty()
	}
	return nil
}

func (b *osWatchBridge) paymentCardInfo() []byte {
	if b.rt == nil || b.rt.pay == nil {
		return []byte{0}
	}
	card, ok := b.rt.pay.Card()
	if !ok {
		return []byte{0}
	}
	out := []byte{1}
	for _, s := range []string{card.Name, truncateUTF8(card.Host(), 100), card.UID} {
		out = append(append(out, byte(len(s))), s...)
	}
	return out
}

func runPayCommand(out io.Writer, args []string, p *payManager) error {
	const usage = "usage: pay status | start | stop | remove"
	if p == nil || len(args) != 1 {
		return errors.New(usage)
	}
	switch args[0] {
	case "status":
		card, err := p.store.Load()
		if err != nil {
			fmt.Fprintln(out, "Payment card: none")
		} else {
			fmt.Fprintf(out, "Payment card: %q at %s, %d taps\n", card.Name, card.Host(), card.Counter)
		}
		fmt.Fprintf(out, "Window: phase %d, driver %v\n", p.View().Phase, sn220Loaded())
	case "start":
		p.Start(context.Background())
		fmt.Fprintln(out, "payment window open for one minute")
	case "stop":
		p.Stop()
		fmt.Fprintln(out, "closed")
	case "remove":
		return p.setCard(nil)
	default:
		return errors.New(usage)
	}
	return nil
}
