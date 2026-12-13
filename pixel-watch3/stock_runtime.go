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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func runDiagStockRuntime(out io.Writer, args []string) error {
	if len(args) < 1 || (args[0] != "agm" && args[0] != "tone") {
		return errors.New("usage: diag stock-runtime <agm|tone> [variant-index] [--verbose] [--gain 0-100] [--amp 1-32000] [--seconds 1-10] [--delay 0-120] [--vol-level 0-15] [--dapm] [--kprobe]")
	}
	tone := args[0] == "tone"
	verbose := false
	variantIdx := ""
	gain, amp, seconds, volLevel := "", "", "", ""
	delay := 0
	dapm, kprobe := false, false
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--verbose" {
			verbose = true
		} else if tone && arg == "--dapm" {
			dapm = true
		} else if tone && arg == "--kprobe" {
			kprobe = true
		} else if tone && arg == "--vol-level" && i+1 < len(rest) {
			v, err := strconv.Atoi(rest[i+1])
			if err != nil || v < 0 || v > 15 {
				return errors.New("--vol-level takes 0..15 (PAL volume CKV, 0 = loudest)")
			}
			volLevel = rest[i+1]
			i++
		} else if tone && (arg == "--seconds" || arg == "--delay") && i+1 < len(rest) {
			v, err := strconv.Atoi(rest[i+1])
			if arg == "--seconds" {
				if err != nil || v < 1 || v > 10 {
					return errors.New("--seconds takes 1..10")
				}
				seconds = rest[i+1]
			} else {
				if err != nil || v < 0 || v > 120 {
					return errors.New("--delay takes 0..120 seconds")
				}
				delay = v
			}
			i++
		} else if tone && (arg == "--gain" || arg == "--amp") && i+1 < len(rest) {
			v, err := strconv.Atoi(rest[i+1])
			if arg == "--gain" && (err != nil || v < 0 || v > 100) {
				return errors.New("--gain takes 0..100 (RX_RX2 Digital Volume, 84 = 0 dB)")
			}
			if arg == "--amp" && (err != nil || v < 1 || v > 32000) {
				return errors.New("--amp takes 1..32000 (tone peak sample value)")
			}
			if arg == "--gain" {
				gain = rest[i+1]
			} else {
				amp = rest[i+1]
			}
			i++
		} else if tone && variantIdx == "" && len(arg) > 0 && arg[0] >= '0' && arg[0] <= '9' {
			variantIdx = arg
		} else {
			return errors.New("usage: diag stock-runtime <agm|tone> [variant-index] [--verbose] [--gain 0-100] [--amp 1-32000] [--seconds 1-10] [--delay 0-120] [--vol-level 0-15] [--dapm] [--kprobe]")
		}
	}
	const probe = "/stock-agm-probe"
	if _, err := os.Stat(probe); err != nil {
		return errors.New("this RAM image has no stock AGM probe")
	}

	linker, env, err := prepareStockRuntime()
	if err != nil {
		return err
	}
	// Provide tmpfs directories expected by audioadsprpcd and ACDB delta lookup (zero eMMC writes).
	_ = os.MkdirAll("/data/vendor/audio_dsp", 0o755)
	_ = os.MkdirAll("/data/vendor/audio/acdbdata/delta", 0o755)
	if verbose {
		env = append(env, "SPELLBOUND_LOG_MIN_PRIO=3")
	}
	if amp != "" {
		env = append(env, "SPELLBOUND_TONE_AMP="+amp)
	}
	if seconds != "" {
		env = append(env, "SPELLBOUND_TONE_SECONDS="+seconds)
	}
	if volLevel != "" {
		env = append(env, "SPELLBOUND_TONE_VOL_LEVEL="+volLevel)
	}
	if delay > 0 {
		// Lets the owner lift the watch off the USB cradle (PM5100 speaker
		// boost vs. charger concurrency) before the tone starts.
		fmt.Fprintf(out, "tone starts in %d s\n", delay)
		time.Sleep(time.Duration(delay) * time.Second)
	}
	// Without logd the stock libraries drop their diagnostics; preload a
	// liblog replacement that writes them to the console when present.
	env = withStockLogShim(env)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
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
		if gain != "" {
			if err := runDiagAudioMixerSet(out, gain, "RX_RX2 Digital Volume"); err != nil {
				fmt.Fprintf(out, "  gain: %v\n", err)
			}
		}
		if kprobe {
			setupAudioKprobes(out)
			defer dumpAudioKprobes(out)
		}
		if dapm {
			dumpCodecRegs(out, "idle")
			// Snapshot powered DAPM widgets and codec registers while the tone
			// plays (agm_init takes ~1-2 s before the first period).
			go func() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(2500 * time.Millisecond):
				}
				dumpPoweredDAPM(out)
				dumpCodecRegs(out, "playing")
			}()
		}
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

// stockRuntimeMu serialises the read-only mounts of the stock partitions.
var stockRuntimeMu sync.Mutex

// prepareStockRuntime mounts the stock vendor, system and runtime APEX
// read-only and returns the Bionic linker and the environment that stock
// 32-bit vendor programs need. Nothing is written to flash.
func prepareStockRuntime() (linker string, env []string, err error) {
	stockRuntimeMu.Lock()
	defer stockRuntimeMu.Unlock()
	if _, err := mountStockVendorRO(); err != nil {
		return "", nil, err
	}
	const root = "/run/spellbound/stock-system"
	const runtimeApex = "/apex/com.android.runtime"
	if !isMountPoint(root) {
		if _, err := mountSuperPartitionRO(findSuperDevice(), "system"+activeSlotSuffix(), root); err != nil {
			return "", nil, err
		}
	}
	system := filepath.Join(root, "system")
	if err := mountStoredApexRO(filepath.Join(system, "apex/com.android.runtime.apex"), runtimeApex); err != nil {
		return "", nil, err
	}
	paths := []string{runtimeApex + "/lib/bionic", "/vendor/lib", system + "/lib"}
	env = []string{
		"LD_LIBRARY_PATH=" + strings.Join(paths, ":"),
		"ANDROID_ROOT=" + system,
		"ANDROID_DATA=/data",
		"ADSP_LIBRARY_PATH=/vendor/etc/dsp/adsp;/vendor/dsp/adsp;/vendor/dsp",
	}
	return runtimeApex + "/bin/linker", env, nil
}

// withStockLogShim preloads the liblog replacement when the image has it:
// without logd the stock libraries would drop their diagnostics.
func withStockLogShim(env []string) []string {
	const logShim = "/stock-log-shim.so"
	if _, err := os.Stat(logShim); err == nil {
		env = append(env, "LD_PRELOAD="+logShim)
	}
	return env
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

// dumpPoweredDAPM mounts debugfs (RAM only) and prints the ASoC DAPM widgets
// that are currently powered, plus every component's bias level.
func dumpPoweredDAPM(out io.Writer) {
	const dbg = "/sys/kernel/debug"
	if _, err := os.Stat(dbg + "/asoc"); err != nil {
		_ = os.MkdirAll(dbg, 0o755)
		if err := syscall.Mount("debugfs", dbg, "debugfs", 0, ""); err != nil && !errors.Is(err, syscall.EBUSY) {
			fmt.Fprintf(out, "dapm: mount debugfs: %v\n", err)
			return
		}
	}
	files, _ := filepath.Glob(dbg + "/asoc/*/*/dapm/*")
	cardFiles, _ := filepath.Glob(dbg + "/asoc/*/dapm/*")
	files = append(files, cardFiles...)
	on := 0
	fmt.Fprintf(out, "--- DAPM snapshot %s (%d widget files) ---\n", time.Now().Format("15:04:05.000"), len(files))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil || len(data) == 0 {
			continue
		}
		first, _, _ := strings.Cut(string(data), "\n")
		rel := strings.TrimPrefix(f, dbg+"/asoc/")
		if strings.HasSuffix(f, "/bias_level") {
			fmt.Fprintf(out, "  %s = %s\n", rel, strings.TrimSpace(first))
			continue
		}
		if strings.Contains(first, ": On") {
			fmt.Fprintf(out, "  ON %s\n", first)
			on++
		}
	}
	fmt.Fprintf(out, "--- DAPM powered widgets: %d ---\n", on)
}

// dumpCodecRegs prints the RX SoundWire master registers and the BESBEV
// regmap (read from hardware: cache_bypass is set, RAM-only debugfs state).
func dumpCodecRegs(out io.Writer, label string) {
	const dbg = "/sys/kernel/debug"
	if _, err := os.Stat(dbg + "/regmap"); err != nil {
		_ = os.MkdirAll(dbg, 0o755)
		_ = syscall.Mount("debugfs", dbg, "debugfs", 0, "")
	}
	// Regmap caches show what the drivers wrote (cache_bypass reads over
	// SoundWire caused read FIFO underflows on the RX master).
	besbev, _ := filepath.Glob(dbg + "/regmap/besbev-slave*")
	bolero, _ := filepath.Glob(dbg + "/regmap/*bolero-cdc")
	files := []string{dbg + "/rx_swr_ctrl/swrm_reg_dump"}
	for _, dir := range besbev {
		files = append(files, dir+"/registers")
	}
	for _, dir := range bolero {
		files = append(files, dir+"/registers")
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(out, "regs[%s] %s: %v\n", label, f, err)
			continue
		}
		name := strings.TrimPrefix(f, dbg+"/")
		isBolero := strings.Contains(f, "bolero-cdc")
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if isBolero {
				// RX macro only (0x1000-0x1fff), non-zero values.
				addr, val, ok := strings.Cut(line, ":")
				a, aerr := strconv.ParseUint(strings.TrimSpace(addr), 16, 32)
				v, verr := strconv.ParseUint(strings.TrimSpace(val), 16, 32)
				if !ok || aerr != nil || verr != nil || a < 0x1000 || a > 0x1fff || v == 0 {
					continue
				}
			}
			fmt.Fprintf(out, "regs[%s] %s %s\n", label, name, line)
		}
	}
}

const tracefsDir = "/sys/kernel/tracing"

// audioKprobes are RAM-only tracefs probes on the speaker power-up path:
// arm64 arguments are %x0..%x7, return values $retval.
var audioKprobes = []string{
	"p:sb_spkr besbev_dlkm:besbev_spkr_event ev=%x2:u32",
	"r:sb_spkr_ret besbev_dlkm:besbev_spkr_event ret=$retval:s32",
	"p:sb_dac besbev_dlkm:besbev_enable_swr_dac_port ev=%x2:u32",
	"r:sb_supply_ret msm_cdc_enable_ondemand_supply ret=$retval:s32",
	"p:sb_wcdevt bolero_cdc_dlkm:bolero_cdc_update_wcd_event ev=%x1:u16 data=%x2:u32",
	"r:sb_wcdevt_ret bolero_cdc_dlkm:bolero_cdc_update_wcd_event ret=$retval:s32",
	"r:sb_datapath_ret swr_slvdev_datapath_control ret=$retval:s32",
	"p:sb_mbias besbev_global_mbias_enable",
	"p:sb_updbits snd_soc_component_update_bits reg=%x1:u32 mask=%x2:u32 val=%x3:u32",
}

func setupAudioKprobes(out io.Writer) {
	if _, err := os.Stat(tracefsDir + "/kprobe_events"); err != nil {
		_ = os.MkdirAll(tracefsDir, 0o755)
		if err := syscall.Mount("tracefs", tracefsDir, "tracefs", 0, ""); err != nil && !errors.Is(err, syscall.EBUSY) {
			fmt.Fprintf(out, "kprobe: mount tracefs: %v\n", err)
			return
		}
	}
	_ = os.WriteFile(tracefsDir+"/tracing_on", []byte("0"), 0o600)
	_ = os.WriteFile(tracefsDir+"/kprobe_events", []byte(""), 0o600)
	_ = os.WriteFile(tracefsDir+"/trace", []byte(""), 0o600)
	_ = os.WriteFile(tracefsDir+"/buffer_size_kb", []byte("4096"), 0o600)
	for _, def := range audioKprobes {
		f, err := os.OpenFile(tracefsDir+"/kprobe_events", os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			fmt.Fprintf(out, "kprobe: %v\n", err)
			return
		}
		_, werr := f.WriteString(def + "\n")
		f.Close()
		if werr != nil {
			fmt.Fprintf(out, "kprobe %q: %v\n", def, werr)
		}
	}
	if err := os.WriteFile(tracefsDir+"/events/kprobes/enable", []byte("1"), 0o600); err != nil {
		fmt.Fprintf(out, "kprobe enable: %v\n", err)
	}
	_ = os.WriteFile(tracefsDir+"/tracing_on", []byte("1"), 0o600)
	fmt.Fprintln(out, "kprobes armed")
}

func dumpAudioKprobes(out io.Writer) {
	_ = os.WriteFile(tracefsDir+"/tracing_on", []byte("0"), 0o600)
	data, err := os.ReadFile(tracefsDir + "/trace")
	if err != nil {
		fmt.Fprintf(out, "kprobe trace: %v\n", err)
		return
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		fmt.Fprintf(out, "ktrace %s\n", strings.TrimSpace(line))
		n++
	}
	fmt.Fprintf(out, "ktrace lines=%d\n", n)
	_ = os.WriteFile(tracefsDir+"/events/kprobes/enable", []byte("0"), 0o600)
}
