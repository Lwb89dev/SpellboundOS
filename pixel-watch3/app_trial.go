package main

// Trial compilation of watch apps (see watchapps/trial.go): the init binary
// runs itself again as a child with appTrialArg, hands it the module on stdin,
// and the child compiles it under a ceiling on address space and CPU time. A
// module that would take the watch's memory kills only the child.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"dev.spellboundfit/watch/watchapps"
)

const (
	appTrialArg    = "__spellbound-app-trial"
	appTrialMemory = 192 << 20 // address space on top of what the child starts with
	appTrialCPU    = 5         // seconds of CPU, as watchapps gives start; the kernel kills the child past it
	appTrialWall   = 15 * time.Second
	appTrialOK     = "ok\n"
	appTrialFailed = "error: "
	appTrialSeen   = 64 // verdicts kept, by hash of the module
)

// appTrialExe is the binary the child runs: this one.
var appTrialExe = "/proc/self/exe"

var appTrials = struct {
	sync.Mutex
	seen map[[32]byte]error
}{seen: map[[32]byte]error{}}

// errNoVerdict marks a trial that said nothing about the module: the child
// did not start, or a busy watch ran out of wall-clock time first.
type errNoVerdict struct{ error }

func (e errNoVerdict) Unwrap() error { return e.error }

// appTrialCompile is watchapps.TrialCompile on the watch. A verdict is kept:
// the same bytes compile the same way.
func appTrialCompile(ctx context.Context, wasm []byte) error {
	sum := sha256.Sum256(wasm)
	appTrials.Lock()
	err, ok := appTrials.seen[sum]
	appTrials.Unlock()
	if ok {
		return err
	}
	err = runAppTrialChild(ctx, wasm)
	if ctx.Err() != nil {
		return ctx.Err() // stopped from outside: no verdict
	}
	if errors.As(err, new(errNoVerdict)) {
		return err
	}
	appTrials.Lock()
	if len(appTrials.seen) >= appTrialSeen {
		clear(appTrials.seen)
	}
	appTrials.seen[sum] = err
	appTrials.Unlock()
	return err
}

// cappedBuffer keeps the first bytes written to it and drops the rest.
type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func runAppTrialChild(ctx context.Context, wasm []byte) error {
	ctx, cancel := context.WithTimeout(ctx, appTrialWall)
	defer cancel()
	cmd := exec.CommandContext(ctx, appTrialExe, appTrialArg)
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(wasm)
	out := &cappedBuffer{limit: 512}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return errNoVerdict{fmt.Errorf("the app could not be checked: %w", err)}
	}
	runErr := cmd.Wait()
	// The verdict is what the child wrote, not its exit status: PID 1's zombie
	// reaper may collect the child first ("no child processes").
	verdict := out.String()
	switch {
	case verdict == appTrialOK:
		return nil
	case strings.HasPrefix(verdict, appTrialFailed):
		return fmt.Errorf("not a valid module: %s", strings.TrimSpace(strings.TrimPrefix(verdict, appTrialFailed)))
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errNoVerdict{fmt.Errorf("%w: not compiled after %s", watchapps.ErrTooCostly, appTrialWall)}
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("%w (%v)", watchapps.ErrTooCostly, runErr)
}

// runAppTrial is the child: limits first, then the stranger's bytes.
func runAppTrial(in io.Reader, out io.Writer) int {
	if err := limitAppTrial(); err != nil {
		fmt.Fprintf(out, "%slimits: %v\n", appTrialFailed, err)
		return 2
	}
	wasm, err := io.ReadAll(io.LimitReader(in, watchapps.MaxAppBytes+1))
	if err == nil {
		err = watchapps.CompileForTrial(wasm)
	}
	if err != nil {
		fmt.Fprintf(out, "%s%s\n", appTrialFailed, strings.ReplaceAll(err.Error(), "\n", " "))
		return 1
	}
	_, _ = io.WriteString(out, appTrialOK)
	return 0
}

func limitAppTrial() error {
	runtime.GOMAXPROCS(2) // fewer threads, each with its stack in the address space
	statm, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return err
	}
	var pages uint64
	if _, err := fmt.Sscan(string(statm), &pages); err != nil {
		return err
	}
	space := pages*uint64(os.Getpagesize()) + appTrialMemory
	if err := syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: space, Max: space}); err != nil {
		return err
	}
	// Soft and hard alike: Go ignores SIGXCPU, the kernel's SIGKILL it cannot.
	if err := syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: appTrialCPU, Max: appTrialCPU}); err != nil {
		return err
	}
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) // the screen comes first
	debug.SetMemoryLimit(appTrialMemory / 2)             // collect garbage before the ceiling
	return nil
}

// armAppTrials makes PID 1 compile every app in a child with limits first.
func armAppTrials() { watchapps.TrialCompile = appTrialCompile }
