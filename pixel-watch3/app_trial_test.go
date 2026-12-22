package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/watchapps"
)

// The test binary plays the child when it is run with appTrialArg.
func init() {
	if len(os.Args) == 2 && os.Args[1] == appTrialArg {
		os.Exit(runAppTrial(os.Stdin, os.Stdout))
	}
}

// slowModule reads locals after loops: cheap for the interpreter, gigabytes
// for wazero's compiler (4000 × 1000 took 1 GB and half a minute on a PC).
func slowModule(locals, loops int) []byte {
	var body []byte
	body = append(body, 1)
	body = binary.AppendUvarint(body, uint64(locals))
	body = append(body, 0x7f)
	for i := 0; i < loops; i++ {
		body = append(body, 0x03, 0x40, 0x41, 0, 0x0d, 0, 0x0b) // loop; br_if 0; end
	}
	for i := 0; i < locals; i++ {
		body = append(append(body, 0x20), binary.AppendUvarint(nil, uint64(i))...)
		body = append(body, 0x1a)
	}
	body = append(body, 0x0b)
	code := binary.AppendUvarint([]byte{1}, uint64(len(body)))
	code = append(code, body...)
	m := []byte{0, 0x61, 0x73, 0x6d, 1, 0, 0, 0, 1, 4, 1, 0x60, 0, 0, 3, 2, 1, 0, 10}
	m = binary.AppendUvarint(m, uint64(len(code)))
	return append(m, code...)
}

func TestAppTrialCompile(t *testing.T) {
	tea, err := os.ReadFile("watchapps/testdata/tea.wasm")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := runAppTrialChild(ctx, tea); err != nil {
		t.Fatalf("a real app: %v", err)
	}
	start := time.Now()
	err = runAppTrialChild(ctx, slowModule(4000, 1000))
	if !errors.Is(err, watchapps.ErrTooCostly) {
		t.Fatalf("the slow module: %v", err)
	}
	t.Logf("slow module refused after %s: %v", time.Since(start).Round(time.Millisecond), err)
	if err := runAppTrialChild(ctx, []byte("\x00asm\x01\x00\x00\x00\x0a\x01")); err == nil || !strings.Contains(err.Error(), "not a valid module") {
		t.Fatalf("a damaged module: %v", err)
	}
}

func TestAppTrialKeepsVerdicts(t *testing.T) {
	saved := appTrialExe
	t.Cleanup(func() { appTrialExe = saved; clear(appTrials.seen) })
	tea, err := os.ReadFile("watchapps/testdata/tea.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if err := appTrialCompile(context.Background(), tea); err != nil {
		t.Fatal(err)
	}
	appTrialExe = "/nonexistent" // a second trial would fail
	if err := appTrialCompile(context.Background(), tea); err != nil {
		t.Fatalf("the verdict was not kept: %v", err)
	}
	other := append(tea[:len(tea):len(tea)], 1)
	if err := appTrialCompile(context.Background(), other); err == nil || !errors.As(err, new(errNoVerdict)) {
		t.Fatalf("a child that did not start: %v", err)
	}
	if _, kept := appTrials.seen[sha256.Sum256(other)]; kept {
		t.Fatal("a trial without a verdict was kept")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := appTrialCompile(ctx, append(tea[:len(tea):len(tea)], 0)); !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped trial: %v", err)
	}
	if len(appTrials.seen) != 1 {
		t.Fatalf("a stopped trial left a verdict: %d", len(appTrials.seen))
	}
}
