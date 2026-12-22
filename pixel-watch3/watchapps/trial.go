package watchapps

// What preparing an app costs cannot be bounded by a rule on its shape:
// wazero's compiler took 2.6 GB and over a minute for a 42 KiB module that
// reads 4000 locals after 4000 loops, and the time grows with the square of
// how deep blocks nest. The interpreter Check uses stays fast on the same
// modules, so Check cannot tell. The watch therefore compiles every app once in
// a separate process with a ceiling on memory and time (TrialCompile) before it
// installs or starts it, and only then compiles it inside PID 1: the same
// bytes, the same compiler, so the same cost, now known to be small.

import (
	"context"
	"errors"

	"github.com/tetratelabs/wazero"
)

// TrialCompile, when set, compiles a module where it cannot hurt the watch
// (CompileForTrial in another process) and returns an error if that failed or
// went past its limits. The watch sets it; tools on a computer leave it nil.
var TrialCompile func(ctx context.Context, wasm []byte) error

// ErrTooCostly: the trial compilation went past its memory or time.
var ErrTooCostly = errors.New("the app needs too much memory or time to prepare")

// runtimeConfig is how the watch runs apps, and how the trial compiles them.
func runtimeConfig() wazero.RuntimeConfig {
	return wazero.NewRuntimeConfig().WithMemoryLimitPages(maxMemoryPages).WithCloseOnContextDone(true)
}

// CompileForTrial compiles a module exactly as Start will, and nothing more.
// It is what the separate process runs.
func CompileForTrial(wasm []byte) error {
	if len(wasm) > MaxAppBytes {
		return errors.New("the app is too large")
	}
	if err := checkShape(wasm); err != nil {
		return err
	}
	ctx := context.Background()
	rt := wazero.NewRuntimeWithConfig(ctx, runtimeConfig())
	defer rt.Close(ctx)
	_, err := rt.CompileModule(ctx, wasm)
	return err
}

func trial(ctx context.Context, wasm []byte) error {
	if TrialCompile == nil {
		return nil
	}
	return TrialCompile(ctx, wasm)
}
