//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestGuard(t *testing.T) (*consoleGuard, *fakeClock) {
	t.Helper()
	g := newConsoleGuard(t.TempDir())
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	g.now = clock.now
	return g, clock
}

func TestConsoleIsOpenWithoutAPassphrase(t *testing.T) {
	g, _ := newTestGuard(t)
	s := g.newSession()
	if allow, reply := s.gate([]string{"sys", "status"}); !allow || reply != "" {
		t.Fatalf("an unprotected console must stay open: allow=%v reply=%q", allow, reply)
	}
	if allow, _ := s.gate(nil); allow {
		t.Fatal("an empty line must not be dispatched")
	}
}

func TestConsoleRefusesEverythingUntilUnlocked(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.set("correct-horse"); err != nil {
		t.Fatal(err)
	}
	s := g.newSession()
	for _, cmd := range [][]string{
		{"companion", "pairing-key"}, {"config", "show"}, {"reboot", "bootloader"},
		{"poweroff"}, {"help"}, {"console", "pin", "clear"}, {"diag", "sysfs", "/proc/cmdline"},
	} {
		if allow, reply := s.gate(cmd); allow || !strings.Contains(reply, "locked") {
			t.Fatalf("%v ran on a locked console (allow=%v reply=%q)", cmd, allow, reply)
		}
	}
	if allow, _ := s.gate([]string{"unlock", "wrong-guess"}); allow {
		t.Fatal("a wrong passphrase unlocked the console")
	}
	if allow, _ := s.gate([]string{"sys", "status"}); allow {
		t.Fatal("the console opened after a wrong passphrase")
	}
	if allow, reply := s.gate([]string{"unlock", "correct-horse"}); allow || reply != "console unlocked" {
		t.Fatalf("unlock must be consumed by the gate: allow=%v reply=%q", allow, reply)
	}
	if allow, _ := s.gate([]string{"companion", "pairing-key"}); !allow {
		t.Fatal("the unlocked console refused a command")
	}
}

func TestConsoleLocksAgainOnNewConnectionAndWhenIdle(t *testing.T) {
	g, clock := newTestGuard(t)
	if err := g.set("correct-horse"); err != nil {
		t.Fatal(err)
	}
	s := g.newSession()
	s.gate([]string{"unlock", "correct-horse"})
	if allow, _ := s.gate([]string{"sys", "status"}); !allow {
		t.Fatal("unlock did not take")
	}
	clock.t = clock.t.Add(consoleIdleLock + time.Second)
	if allow, _ := s.gate([]string{"sys", "status"}); allow {
		t.Fatal("the console stayed unlocked after the idle limit")
	}
	if allow, _ := g.newSession().gate([]string{"sys", "status"}); allow {
		t.Fatal("a new connection inherited an unlocked console")
	}
	s.gate([]string{"unlock", "correct-horse"})
	s.gate([]string{"lock"})
	if allow, _ := s.gate([]string{"sys", "status"}); allow {
		t.Fatal("lock did not lock")
	}
}

func TestConsoleSlowsDownGuessingAcrossConnections(t *testing.T) {
	g, clock := newTestGuard(t)
	if err := g.set("correct-horse"); err != nil {
		t.Fatal(err)
	}
	for range consoleFailFree {
		g.newSession().gate([]string{"unlock", "nope-nope"})
	}
	// Even the right passphrase is refused during the lockout, on a fresh connection.
	_, reply := g.newSession().gate([]string{"unlock", "correct-horse"})
	if !strings.Contains(reply, "try again") {
		t.Fatalf("no lockout after %d wrong attempts: %q", consoleFailFree, reply)
	}
	clock.t = clock.t.Add(3 * time.Second)
	if _, reply := g.newSession().gate([]string{"unlock", "correct-horse"}); reply != "console unlocked" {
		t.Fatalf("the lockout never ended: %q", reply)
	}
	// Keep failing: the delay grows but is capped.
	for range 40 {
		g.attempt("nope-nope")
		clock.t = g.lockedUntil.Add(time.Second)
	}
	g.attempt("nope-nope")
	if wait := g.lockedUntil.Sub(clock.t); wait > consoleMaxDelay {
		t.Fatalf("lockout %v exceeds the cap %v", wait, consoleMaxDelay)
	}
}

func TestConsoleStaysLockedWhenTheRecordIsDamaged(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := os.MkdirAll(filepath.Dir(g.path()), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, junk := range []string{"{", "", `{"v":1}`, `{"v":1,"salt":"zz","t":3,"m":16384,"p":1,"hash":"00"}`} {
		if err := os.WriteFile(g.path(), []byte(junk), 0o600); err != nil {
			t.Fatal(err)
		}
		s := g.newSession()
		if allow, _ := s.gate([]string{"sys", "status"}); allow {
			t.Fatalf("damaged record %q opened the console", junk)
		}
		if ok, _ := g.attempt(""); ok {
			t.Fatalf("damaged record %q accepted a passphrase", junk)
		}
	}
}

func TestConsoleRecordCostIsBounded(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.set("correct-horse"); err != nil {
		t.Fatal(err)
	}
	rec, _ := g.record()
	rec.MemKiB = 4 * 1024 * 1024 // 4 GiB: a planted record must not exhaust the watch
	if rec.matches("correct-horse") {
		t.Fatal("a record with an absurd memory cost was accepted")
	}
	rec, _ = g.record()
	rec.Time = 1000
	if rec.matches("correct-horse") {
		t.Fatal("a record with an absurd time cost was accepted")
	}
}

func TestConsolePassphraseRulesAndStorage(t *testing.T) {
	g, _ := newTestGuard(t)
	var out bytes.Buffer
	if err := runConsoleCommand(&out, []string{"pin", "set", "short"}, g); err == nil {
		t.Fatal("a 5-character passphrase was accepted")
	}
	if err := runConsoleCommand(&out, []string{"pin", "set", strings.Repeat("x", consolePINMaxLen+1)}, g); err == nil {
		t.Fatal("an over-long passphrase was accepted")
	}
	if err := runConsoleCommand(&out, []string{"pin", "set", "correct-horse"}, g); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(g.path())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("passphrase record not private: %v %v", info, err)
	}
	raw, _ := os.ReadFile(g.path())
	if bytes.Contains(raw, []byte("correct-horse")) {
		t.Fatal("the passphrase is stored in clear text")
	}
	out.Reset()
	if err := runConsoleCommand(&out, []string{"status"}, g); err != nil || !strings.Contains(out.String(), "protected") {
		t.Fatalf("status = %q, %v", out.String(), err)
	}
	if err := runConsoleCommand(&out, []string{"pin", "clear"}, g); err != nil {
		t.Fatal(err)
	}
	if g.configured() {
		t.Fatal("pin clear left the record behind")
	}
	out.Reset()
	if err := runConsoleCommand(&out, []string{"status"}, g); err != nil || !strings.Contains(out.String(), "OPEN") {
		t.Fatalf("an unprotected console must say it is open: %q, %v", out.String(), err)
	}
}
