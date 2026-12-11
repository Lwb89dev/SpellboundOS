//go:build linux

package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// The USB diagnostic console is a root shell: it can print the BLE pairing
// key, rewrite settings and reboot the watch. Anyone who can enumerate the
// watch as a USB device (a charging cradle, a public charger, a laptop) reaches
// it, so it can be locked with a passphrase kept only as an Argon2id hash.
//
// Without a passphrase the console stays open, exactly as before, so a fresh
// install and the RAM-boot development loop keep working. `console status`
// reports which of the two applies.
const (
	consolePINFile     = "console/pin"
	consoleSetupFile   = "console/setup_done"
	consolePINMinLen   = 6
	consolePINMaxLen   = 128
	consoleIdleLock    = 10 * time.Minute
	consoleFailFree    = 3                // wrong attempts before delays start
	consoleMaxDelay    = 10 * time.Minute // ceiling of the lockout between attempts
	consoleArgonTime   = 3
	consoleArgonMemKiB = 16 * 1024
	consoleArgonLanes  = 1
	consoleArgonKeyLen = 32
)

type consolePINRecord struct {
	Version int    `json:"v"`
	Salt    string `json:"salt"`
	Time    uint32 `json:"t"`
	MemKiB  uint32 `json:"m"`
	Lanes   uint8  `json:"p"`
	Hash    string `json:"hash"`
}

func hashConsolePIN(pin string, salt []byte, t, memKiB uint32, lanes uint8) []byte {
	return argon2.IDKey([]byte(pin), salt, t, memKiB, lanes, consoleArgonKeyLen)
}

func newConsolePINRecord(pin string) (consolePINRecord, error) {
	if n := len(pin); n < consolePINMinLen || n > consolePINMaxLen {
		return consolePINRecord{}, fmt.Errorf("the console passphrase must be %d-%d characters", consolePINMinLen, consolePINMaxLen)
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return consolePINRecord{}, err
	}
	hash := hashConsolePIN(pin, salt, consoleArgonTime, consoleArgonMemKiB, consoleArgonLanes)
	return consolePINRecord{
		Version: 1,
		Salt:    hex.EncodeToString(salt),
		Time:    consoleArgonTime,
		MemKiB:  consoleArgonMemKiB,
		Lanes:   consoleArgonLanes,
		Hash:    hex.EncodeToString(hash),
	}, nil
}

func (r consolePINRecord) matches(pin string) bool {
	salt, err := hex.DecodeString(r.Salt)
	if err != nil || len(salt) < 8 {
		return false
	}
	want, err := hex.DecodeString(r.Hash)
	if err != nil || len(want) != consoleArgonKeyLen {
		return false
	}
	// Bound what a record on disk can make the watch spend on one guess.
	if r.Version != 1 || r.Time == 0 || r.Time > 10 || r.MemKiB < 1024 || r.MemKiB > 64*1024 || r.Lanes == 0 || r.Lanes > 4 {
		return false
	}
	got := hashConsolePIN(pin, salt, r.Time, r.MemKiB, r.Lanes)
	return subtle.ConstantTimeCompare(got, want) == 1
}

// consoleGuard decides whether a console line may run. Its failure counter and
// lockout are shared by every connection, so unplugging and replugging the
// cable does not reset them.
type consoleGuard struct {
	mu          sync.Mutex
	dir         string
	now         func() time.Time
	persistent  func() bool // whether the state directory survives a reboot
	failures    int
	lockedUntil time.Time
}

func newConsoleGuard(stateDir string) *consoleGuard {
	return &consoleGuard{dir: stateDir, now: time.Now, persistent: func() bool { return userdataMounted }}
}

func (g *consoleGuard) path() string { return filepath.Join(g.dir, consolePINFile) }

// record returns the stored passphrase hash. A file that exists but cannot be
// read or parsed counts as configured-but-unusable: the console then stays
// locked rather than silently opening.
func (g *consoleGuard) record() (rec consolePINRecord, configured bool) {
	raw, err := os.ReadFile(g.path())
	if errors.Is(err, os.ErrNotExist) {
		return consolePINRecord{}, false
	}
	if err != nil || json.Unmarshal(raw, &rec) != nil {
		return consolePINRecord{}, true
	}
	return rec, true
}

func (g *consoleGuard) configured() bool {
	_, ok := g.record()
	return ok
}

// attempt checks a passphrase, applying the shared lockout.
func (g *consoleGuard) attempt(pin string) (bool, string) {
	g.mu.Lock()
	if wait := g.lockedUntil.Sub(g.now()); wait > 0 {
		g.mu.Unlock()
		return false, fmt.Sprintf("too many wrong attempts; try again in %d s", int(wait.Round(time.Second)/time.Second))
	}
	g.mu.Unlock()

	rec, ok := g.record()
	good := ok && rec.matches(pin)

	g.mu.Lock()
	defer g.mu.Unlock()
	if good {
		g.failures = 0
		g.lockedUntil = time.Time{}
		return true, ""
	}
	g.failures++
	if g.failures >= consoleFailFree {
		delay := 2 * time.Second << min(g.failures-consoleFailFree, 12)
		if delay > consoleMaxDelay {
			delay = consoleMaxDelay
		}
		g.lockedUntil = g.now().Add(delay)
	}
	return false, "wrong passphrase"
}

func (g *consoleGuard) set(pin string) error {
	rec, err := newConsolePINRecord(pin)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(g.path()), 0o700); err != nil {
		return err
	}
	if err := atomicWriteFile(g.path(), append(raw, '\n'), 0o600); err != nil {
		return err
	}
	// A passphrase answers the first-boot question as well.
	return g.markSetupDone()
}

func (g *consoleGuard) setupPath() string { return filepath.Join(g.dir, consoleSetupFile) }

// setupPending reports whether the watch should still offer to set a console
// passphrase: none is set, the question has not been answered, and an answer
// would survive a reboot (otherwise it would be asked on every boot).
func (g *consoleGuard) setupPending() bool {
	if g.persistent != nil && !g.persistent() {
		return false
	}
	if g.configured() {
		return false
	}
	_, err := os.Stat(g.setupPath())
	return errors.Is(err, os.ErrNotExist)
}

// markSetupDone records that the owner has answered the first-boot question,
// whichever way.
func (g *consoleGuard) markSetupDone() error {
	if err := os.MkdirAll(filepath.Dir(g.setupPath()), 0o700); err != nil {
		return err
	}
	return atomicWriteFile(g.setupPath(), []byte("done\n"), 0o600)
}

// reopenSetup forgets the answer so the watch offers the choice again.
func (g *consoleGuard) reopenSetup() error {
	if err := os.Remove(g.setupPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// consolePassphraseAlphabet leaves out the characters that are easy to confuse
// on the watch's 5x7 screen font and in handwriting: 0 O 1 I L 2 Z 5 S B G
// (the digits 6 and 8 stay). It is upper case because the screen font has no
// lower case.
const consolePassphraseAlphabet = "ACDEFHJKMNPQRTUVWXY346789"

// generateConsolePassphrase returns twelve characters in three groups, about
// 55 bits, for example "K7QH-3MXD-W9PA".
func generateConsolePassphrase() (string, error) {
	const (
		groups   = 3
		perGroup = 4
		// Largest multiple of the alphabet size that fits in a byte, so every
		// character is equally likely.
		limit = 256 / len(consolePassphraseAlphabet) * len(consolePassphraseAlphabet)
	)
	out := make([]byte, 0, groups*perGroup+groups-1)
	buf := make([]byte, 32)
	for n := 0; n < groups*perGroup; {
		if _, err := io.ReadFull(rand.Reader, buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if int(b) >= limit {
				continue
			}
			if n > 0 && n%perGroup == 0 {
				out = append(out, '-')
			}
			out = append(out, consolePassphraseAlphabet[int(b)%len(consolePassphraseAlphabet)])
			if n++; n == groups*perGroup {
				break
			}
		}
	}
	return string(out), nil
}

func (g *consoleGuard) clear() error {
	if err := os.Remove(g.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	g.mu.Lock()
	g.failures, g.lockedUntil = 0, time.Time{}
	g.mu.Unlock()
	return nil
}

// consoleSession is the state of one USB console connection.
type consoleSession struct {
	guard    *consoleGuard
	unlocked bool
	lastUse  time.Time
}

func (g *consoleGuard) newSession() *consoleSession { return &consoleSession{guard: g} }

// gate says whether a console line may be dispatched. When it may not, reply
// is the text to print instead. A line that is itself `unlock` or `lock` is
// consumed here.
func (c *consoleSession) gate(args []string) (allow bool, reply string) {
	if len(args) == 0 || !c.guard.configured() {
		return len(args) > 0, ""
	}
	now := c.guard.now()
	if c.unlocked && now.Sub(c.lastUse) > consoleIdleLock {
		c.unlocked = false
	}
	switch args[0] {
	case "lock":
		c.unlocked = false
		return false, "console locked"
	case "unlock":
		if len(args) != 2 {
			return false, "usage: unlock <passphrase>"
		}
		if ok, why := c.guard.attempt(args[1]); !ok {
			return false, why
		}
		c.unlocked, c.lastUse = true, now
		return false, "console unlocked"
	}
	if !c.unlocked {
		return false, "console locked: unlock <passphrase>"
	}
	c.lastUse = now
	return true, ""
}

// runConsoleCommand implements `console status | pin set <passphrase> | pin clear`.
// Only an unlocked (or unprotected) console reaches it.
func runConsoleCommand(out io.Writer, args []string, g *consoleGuard) error {
	if g == nil {
		return errors.New("console lock unavailable")
	}
	switch {
	case len(args) == 1 && args[0] == "status":
		if g.configured() {
			fmt.Fprintln(out, "Console: protected by a passphrase (locks after 10 min idle and on disconnect)")
		} else {
			fmt.Fprintln(out, "Console: OPEN - anyone who can reach the USB port gets a root shell; set a passphrase with: console pin set <passphrase>")
		}
		return nil
	case len(args) == 3 && args[0] == "pin" && args[1] == "set":
		if err := g.set(args[2]); err != nil {
			return err
		}
		fmt.Fprintln(out, "Console passphrase set; it is required from the next connection on.")
		if !userdataMounted {
			fmt.Fprintln(out, "WARNING: userdata is not mounted, so the passphrase lives in RAM and is lost on reboot.")
		}
		return nil
	case len(args) == 2 && args[0] == "pin" && args[1] == "clear":
		if err := g.clear(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Console passphrase removed; the console is open again.")
		return nil
	}
	return errors.New("usage: console status | pin set <passphrase, no spaces> | pin clear")
}
