package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The watch's audio runs on the ADSP through the stock AudioReach graph
// manager (libagm, 32-bit Bionic), driven by the helper /stock-agm-probe. The
// speaker was proven that way (diag stock-runtime tone); the microphone is
// the MCU's, behind the TDM-LPAIF_RXTX-TX-PRIMARY backend, switched on with
// the mixer controls "DMIC_MCU …" from vendor mixer_paths (path mcu-mic-on).
//
// Nothing of this runs at boot: the ADSP audio domain, the modem it needs
// and the FastRPC loader are brought up the first time something wants
// sound (a dictation, a call), and stay up until the next boot. Bringing
// them up takes about ten seconds, so a ringing call starts it at once.

const (
	audioProbePath  = "/stock-agm-probe"
	audioRate       = 48000 // both backends run at 48 kHz mono
	audioPeriod     = audioRate / 50
	audioReadyAfter = 10 * time.Second // the helper must open its graphs by then
)

var errAudioUnavailable = errors.New("audio unavailable on this image")

// audioStack brings the audio domain up once and runs one stream at a time.
type audioStack struct {
	mu      sync.Mutex
	ready   bool
	warming chan struct{} // closed when the current bring-up ends
	err     error
	linker  string
	env     []string
	loader  *exec.Cmd
	logs    *RingLog
	// helperLines keeps the last stderr lines of the stream helper (all of
	// them, for "audio helper-log"); guarded by mu.
	helperLines []string

	streamMu sync.Mutex
	stream   *audioStream

	// bringUp and startHelper are replaced in tests.
	bringUp     func(ctx context.Context) error
	startHelper func(ctx context.Context, mode string) (*exec.Cmd, error)
	mixer       func(name, value string) error
}

var watchAudio = newAudioStack()

func newAudioStack() *audioStack {
	a := &audioStack{}
	a.bringUp = a.realBringUp
	a.startHelper = a.realStartHelper
	a.mixer = func(name, value string) error { return runDiagAudioMixerSet(io.Discard, value, name) }
	return a
}

func (a *audioStack) logf(level, format string, args ...any) {
	if a.logs != nil {
		a.logs.Log(level, "audio", format, args...)
	}
}

// Warm starts the bring-up in the background (a call is ringing).
func (a *audioStack) Warm() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := a.Ensure(ctx); err != nil {
			a.logf("warn", "audio warm-up: %v", err)
		}
	}()
}

// Ensure brings the audio domain up, or waits for a bring-up in progress.
func (a *audioStack) Ensure(ctx context.Context) error {
	a.mu.Lock()
	if a.ready {
		a.mu.Unlock()
		return nil
	}
	if a.warming != nil {
		ch := a.warming
		a.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.ready {
			return nil
		}
		return a.err
	}
	ch := make(chan struct{})
	a.warming = ch
	a.mu.Unlock()

	err := a.bringUp(ctx)

	a.mu.Lock()
	a.ready, a.err, a.warming = err == nil, err, nil
	a.mu.Unlock()
	close(ch)
	if err == nil {
		a.logf("info", "audio domain up")
	}
	return err
}

func (a *audioStack) realBringUp(ctx context.Context) error {
	if _, err := os.Stat(audioProbePath); err != nil {
		return errAudioUnavailable
	}
	var log strings.Builder
	defer func() {
		if log.Len() > 0 {
			a.logf("info", "audio bring-up:\n%s", strings.TrimSpace(log.String()))
		}
	}()
	if _, err := os.Stat("/dev/snd/controlC0"); err != nil {
		// The modem must be online for the audio domain (learned 2026-12-10:
		// without it the first AGM graph never opens).
		ensureModemForAudio(&log, a.logs)
		if err := runDiagH6Audio(&log, nil); err != nil {
			return fmt.Errorf("audio modules: %w", err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; {
			if _, err := os.Stat("/dev/snd/controlC0"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("sound card did not appear")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	linker, env, err := prepareStockRuntime()
	if err != nil {
		return err
	}
	_ = os.MkdirAll("/data/vendor/audio_dsp", 0o755)
	_ = os.MkdirAll("/data/vendor/audio/acdbdata/delta", 0o755)
	env = withStockLogShim(env)
	a.mu.Lock()
	a.linker, a.env = linker, env
	a.mu.Unlock()

	// The FastRPC loader serves the DSP's libraries for as long as audio is
	// used; it is not tied to ctx.
	loader := exec.Command(linker, "/vendor/bin/audioadsprpcd", "audiopd", "adsp")
	loader.Env = env
	if err := loader.Start(); err != nil {
		return fmt.Errorf("audio FastRPC loader: %w", err)
	}
	a.mu.Lock()
	a.loader = loader
	a.mu.Unlock()
	go func() { _ = loader.Wait() }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(3 * time.Second):
	}
	// The first AGM session after a boot fails and the next one works
	// (seen every time on the cradle): list the interfaces until it answers.
	for try := 1; ; try++ {
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(probeCtx, linker, audioProbePath)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			return nil
		}
		fmt.Fprintf(&log, "agm warm-up %d: %v\n%s\n", try, err, tailLines(string(out), 4))
		if try == 3 {
			return fmt.Errorf("audio graph manager: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// ensureModemForAudio boots the modem the way diag h6-gnss does, without a
// GNSS session.
func ensureModemForAudio(out io.Writer, logs *RingLog) {
	if _, err := mountStockVendorRO(); err != nil {
		fmt.Fprintf(out, "vendor: %v\n", err)
	}
	if _, err := mountStockModemRO(); err != nil {
		fmt.Fprintf(out, "modem image: %v\n", err)
	}
	refreshFirmwareSearchDir()
	mods := append([]string{"msm_sharedmem.ko", "msm_memshare.ko", "modemsmem.ko"}, stageH6ADSPBaseModules...)
	loadVendorTargetsWithParams("/vendor_dlkm/lib/modules", mods, nil, func(msg string) { fmt.Fprintln(out, msg) })
	if _, err := ensurePDMapperStarted(logs); err != nil {
		fmt.Fprintf(out, "pd-mapper: %v\n", err)
	}
	if _, err := ensureRMTFSStarted(logs); err != nil {
		fmt.Fprintf(out, "rmtfs: %v\n", err)
	}
	if _, state, err := bootRemoteproc("mss", "", 8*time.Second); err != nil {
		fmt.Fprintf(out, "modem: %v (%s)\n", err, state)
	}
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (a *audioStack) realStartHelper(ctx context.Context, mode string) (*exec.Cmd, error) {
	a.mu.Lock()
	linker, env := a.linker, a.env
	a.mu.Unlock()
	if linker == "" {
		return nil, errAudioUnavailable
	}
	cmd := exec.CommandContext(ctx, linker, audioProbePath, "stream", mode, fmt.Sprint(audioRate))
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

// audioStream is a running microphone ("mic") or call ("call") stream: Read
// gives microphone PCM, Write plays PCM (call only), both s16le mono 48 kHz.
type audioStream struct {
	mode    string
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     io.ReadCloser
	cancel  context.CancelFunc
	owner   *audioStack
	closeMu sync.Once
	exited  chan struct{}
	Variant string // the capture graph that opened, for the log
}

var errAudioBusy = errors.New("audio is in use")

// Open starts a stream; only one runs at a time.
func (a *audioStack) Open(ctx context.Context, mode string) (*audioStream, error) {
	if mode != "mic" && mode != "call" {
		return nil, fmt.Errorf("unknown audio stream %q", mode)
	}
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	if a.stream != nil {
		return nil, errAudioBusy
	}
	if err := a.Ensure(ctx); err != nil {
		return nil, err
	}
	// Mixer paths from vendor mixer_paths_monaco_idp_google.xml: mcu-mic-on,
	// and for a call the speaker path as diag stock-runtime tone sets it.
	_ = a.mixer("DMIC_MCU Sample Rate", "0")
	if err := a.mixer("DMIC_MCU On", "1"); err != nil {
		a.logf("warn", "microphone switch: %v", err)
	}
	if mode == "call" {
		if _, err := alsaConfigurePW3Speaker("", true, io.Discard); err != nil {
			a.logf("warn", "speaker path: %v", err)
		}
	}
	sctx, cancel := context.WithCancel(context.Background())
	cmd, err := a.startHelper(sctx, mode)
	if err != nil {
		cancel()
		a.mixersOff(mode)
		return nil, err
	}
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	errPipe, err3 := cmd.StderrPipe()
	if err := errors.Join(err1, err2, err3); err != nil {
		cancel()
		a.mixersOff(mode)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		a.mixersOff(mode)
		return nil, err
	}
	st := &audioStream{mode: mode, cmd: cmd, in: in, out: out, cancel: cancel, owner: a, exited: make(chan struct{})}
	ready := make(chan string, 1)
	go func() {
		// The helper's status lines: "ready tx <n> <name>" is the one awaited.
		sc := bufio.NewScanner(errPipe)
		for sc.Scan() {
			line := sc.Text()
			a.noteHelperLine(line)
			if strings.HasPrefix(line, "ready tx ") {
				select {
				case ready <- strings.TrimPrefix(line, "ready tx "):
				default:
				}
			}
			if strings.HasPrefix(line, "ready ") || strings.HasPrefix(line, "no ") ||
				strings.Contains(line, "failed") || line == "stopped" {
				a.logf("info", "audio %s: %s", mode, line)
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		close(st.exited)
	}()
	select {
	case v := <-ready:
		st.Variant = v
	case <-st.exited:
		cancel()
		a.mixersOff(mode)
		return nil, errors.New("audio graph did not open")
	case <-time.After(audioReadyAfter):
		st.stop()
		a.mixersOff(mode)
		return nil, errors.New("audio graph did not open in time")
	case <-ctx.Done():
		st.stop()
		a.mixersOff(mode)
		return nil, ctx.Err()
	}
	a.stream = st
	return st, nil
}

const audioHelperLogLines = 400

func (a *audioStack) noteHelperLine(line string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.helperLines = append(a.helperLines, line)
	if n := len(a.helperLines); n > audioHelperLogLines {
		a.helperLines = append(a.helperLines[:0:0], a.helperLines[n-audioHelperLogLines:]...)
	}
}

// HelperLog returns the kept helper lines, oldest first.
func (a *audioStack) HelperLog() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.helperLines...)
}

func (a *audioStack) mixersOff(mode string) {
	if err := a.mixer("DMIC_MCU On", "0"); err != nil {
		a.logf("warn", "microphone off: %v", err)
	}
	if mode == "call" {
		_, _ = alsaConfigurePW3Speaker("", false, io.Discard)
	}
}

func (st *audioStream) stop() {
	_ = st.in.Close() // the helper stops at the end of its stdin
	select {
	case <-st.exited:
	case <-time.After(2 * time.Second):
		st.cancel() // SIGTERM, then a kill after WaitDelay
		<-st.exited
	}
	st.cancel()
}

// Read returns microphone PCM (whole samples).
func (st *audioStream) Read(p []byte) (int, error) { return st.out.Read(p) }

// Write plays PCM on the speaker (call streams).
func (st *audioStream) Write(p []byte) (int, error) {
	if st.mode != "call" {
		return 0, errors.New("not a call stream")
	}
	return st.in.Write(p)
}

// Close stops the stream and switches the microphone off.
func (st *audioStream) Close() error {
	st.closeMu.Do(func() {
		st.stop()
		a := st.owner
		a.mixersOff(st.mode)
		a.streamMu.Lock()
		if a.stream == st {
			a.stream = nil
		}
		a.streamMu.Unlock()
	})
	return nil
}
