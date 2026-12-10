//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func runDiagStockRuntime(out io.Writer, args []string) error {
	if len(args) < 1 || (args[0] != "agm" && args[0] != "tone") {
		return errors.New("usage: diag stock-runtime <agm|tone> [variant-index] [--verbose]")
	}
	tone := args[0] == "tone"
	verbose := false
	variantIdx := ""
	for _, arg := range args[1:] {
		if arg == "--verbose" {
			verbose = true
		} else if tone && variantIdx == "" && len(arg) > 0 && arg[0] >= '0' && arg[0] <= '9' {
			variantIdx = arg
		} else {
			return errors.New("usage: diag stock-runtime <agm|tone> [variant-index] [--verbose]")
		}
	}
	const probe = "/stock-agm-probe"
	if _, err := os.Stat(probe); err != nil {
		return errors.New("this RAM image has no stock AGM probe")
	}

	if _, err := mountStockVendorRO(); err != nil {
		return err
	}
	// Provide tmpfs directories expected by audioadsprpcd and ACDB delta lookup (zero eMMC writes).
	_ = os.MkdirAll("/data/vendor/audio_dsp", 0o755)
	_ = os.MkdirAll("/data/vendor/audio/acdbdata/delta", 0o755)

	const root = "/run/spellbound/stock-system"
	const runtimeApex = "/apex/com.android.runtime"
	if !isMountPoint(root) {
		if _, err := mountSuperPartitionRO(findSuperDevice(), "system"+activeSlotSuffix(), root); err != nil {
			return err
		}
	}
	system := filepath.Join(root, "system")
	if err := mountStoredApexRO(filepath.Join(system, "apex/com.android.runtime.apex"), runtimeApex); err != nil {
		return err
	}
	paths := []string{runtimeApex + "/lib/bionic", "/vendor/lib", system + "/lib"}
	env := []string{
		"LD_LIBRARY_PATH=" + strings.Join(paths, ":"),
		"ANDROID_ROOT=" + system,
		"ANDROID_DATA=/data",
		"ADSP_LIBRARY_PATH=/vendor/etc/dsp/adsp;/vendor/dsp/adsp;/vendor/dsp",
	}
	if verbose {
		env = append(env, "SPELLBOUND_LOG_MIN_PRIO=3")
	}
	// Without logd the stock libraries drop their diagnostics; preload a
	// liblog replacement that writes them to the console when present.
	const logShim = "/stock-log-shim.so"
	if _, err := os.Stat(logShim); err == nil {
		env = append(env, "LD_PRELOAD="+logShim)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	linker := runtimeApex + "/bin/linker"
	// Stock init runs the audio-domain FastRPC loader to serve DSP libraries.
	loader := exec.CommandContext(ctx, linker, "/vendor/bin/audioadsprpcd", "audiopd", "adsp")
	loader.Env = env
	loaderLog := &prefixWriter{w: out, prefix: "[audioadsprpcd] "}
	loader.Stdout, loader.Stderr = loaderLog, loaderLog
	if err := loader.Start(); err != nil {
		return fmt.Errorf("start audio FastRPC loader: %w", err)
	}
	defer func() {
		cancel()
		_ = loader.Wait()
	}()
	time.Sleep(3 * time.Second)
	probeArgs := []string{probe}
	if tone {
		// Codec routing from vendor mixer_paths_monaco_idp_google.xml "speaker".
		if _, err := alsaConfigurePW3Speaker("", true, out); err != nil {
			return err
		}
		defer alsaConfigurePW3Speaker("", false, out)
		probeArgs = append(probeArgs, "tone")
		if variantIdx != "" {
			probeArgs = append(probeArgs, variantIdx)
		}
	}
	cmd := exec.CommandContext(ctx, linker, probeArgs...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("stock AGM: %w", ctx.Err())
		}
		return fmt.Errorf("stock AGM: %w", err)
	}
	return nil
}

// prefixWriter tags each line from a helper process, serialising writes.
type prefixWriter struct {
	mu      sync.Mutex
	w       io.Writer
	prefix  string
	pending []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = append(p.pending, b...)
	for {
		i := bytes.IndexByte(p.pending, '\n')
		if i < 0 {
			break
		}
		fmt.Fprintf(p.w, "%s%s\n", p.prefix, p.pending[:i])
		p.pending = p.pending[i+1:]
	}
	return len(b), nil
}
