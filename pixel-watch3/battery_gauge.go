//go:build linux

package main

import (
	"bufio"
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

// Fuel gauge. On this PMIC (PM5100, QBG) the kernel only measures: the state
// of charge is computed in user space by Qualcomm's stock hvdcp_opti, which
// reads the gauge's samples from /dev/qbg and writes the result back. Stock
// Wear OS also runs qbg-governor, which restarts hvdcp_opti when the kernel
// has heard nothing from it for a while. Without either, the kernel keeps
// the percentage it read at boot (85% all day on 2026-12-13).
//
// SpellboundOS runs the stock hvdcp_opti through the Bionic linker, like the
// audio helpers, with its persist directory on userdata. While the kernel
// does not hear from it, the shown percentage is a voltage estimate instead.
const (
	gaugeDaemon       = "/vendor/bin/hvdcp_opti"
	gaugeElapsedPath  = "/sys/class/qbg/qbg/qbg_last_update_elapsed"
	gaugePersistMount = "/mnt/vendor/persist/hvdcp_opti"
	// gaugeFreshFor is how recent the daemon's last update must be for the
	// kernel percentage to be trusted (qbg-governor allows a few minutes).
	gaugeFreshFor  = 15 * time.Minute
	gaugeLogLines  = 60
	gaugeRetryMin  = 10 * time.Second
	gaugeRetryMax  = 10 * time.Minute
	gaugeStableRun = 5 * time.Minute
	// gaugeMovedWithin: a kernel percentage that changed this recently is
	// alive even when the daemon's update is old. hvdcp_opti sleeps with
	// the watch, so its update ages past gaugeFreshFor every night while
	// the kernel keeps counting down (2026-12-15: shown 28% from the
	// voltage estimate while the kernel said 4%, three hours before 0%).
	gaugeMovedWithin = 3 * time.Hour
)

type gaugeState struct {
	mu        sync.Mutex
	running   bool
	pid       int
	starts    int
	lastStart time.Time
	lastExit  string
	setupErr  string
	lines     []string
	// estimate is the smoothed voltage estimate (percent, -1 = none yet).
	estimate  float64
	estimated time.Time
	// kernelCap is the last kernel percentage seen and kernelCapAt when it
	// last changed (zero until it has changed once since boot).
	kernelCap   int
	kernelCapAt time.Time
}

var fuelGauge = &gaugeState{estimate: -1, kernelCap: -1}

func (g *gaugeState) addLine(line string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lines = append(g.lines, time.Now().UTC().Format("15:04:05 ")+line)
	if len(g.lines) > gaugeLogLines {
		g.lines = g.lines[len(g.lines)-gaugeLogLines:]
	}
}

// gaugeLineWriter keeps the daemon's output, line by line, in the ring.
type gaugeLineWriter struct {
	g   *gaugeState
	buf []byte
}

func (w *gaugeLineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(w.buf[:i])); line != "" {
			w.g.addLine(line)
		}
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > 4096 {
		w.g.addLine(string(w.buf))
		w.buf = w.buf[:0]
	}
	return len(p), nil
}

// gaugeUpdateAge is the time since hvdcp_opti last updated the kernel; ok
// is false when the gauge has no such file (not this PMIC, or a test).
func gaugeUpdateAge() (time.Duration, bool) {
	raw, err := os.ReadFile(gaugeElapsedPath)
	if err != nil {
		return 0, false
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || sec < 0 {
		return 0, false
	}
	return time.Duration(sec) * time.Second, true
}

// prepareGaugePersist gives hvdcp_opti its persist directory on userdata
// (state of health and learned capacity survive a reboot), bind-mounted
// where the stock program looks for it. The stock persist partition is
// never touched.
func prepareGaugePersist() error {
	if !userdataMounted {
		return errors.New("userdata not mounted")
	}
	src := filepath.Join(defaultStateDir, "gauge", "hvdcp_opti")
	if err := os.MkdirAll(src, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(gaugePersistMount, 0o700); err != nil {
		return err
	}
	if isMountPoint(gaugePersistMount) {
		return nil
	}
	return syscall.Mount(src, gaugePersistMount, "", syscall.MS_BIND, "")
}

// runFuelGauge keeps hvdcp_opti running for the life of the system.
func runFuelGauge(ctx context.Context, rt *osRuntime) {
	logf := func(level, format string, args ...any) {
		if rt != nil && rt.logs != nil {
			rt.logs.Log(level, "gauge", format, args...)
		}
	}
	if _, ok := gaugeUpdateAge(); !ok {
		logf("info", "no QBG gauge on this device; voltage estimate only")
		return
	}
	// userdata is mounted by init a little after boot.
	for i := 0; i < 60 && !userdataMounted; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	retry := gaugeRetryMin
	for ctx.Err() == nil {
		started := time.Now()
		err := runGaugeOnce(ctx, logf)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > gaugeStableRun {
			retry = gaugeRetryMin
		}
		logf("warn", "hvdcp_opti stopped (%v); restart in %s", err, retry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
		retry = min(retry*2, gaugeRetryMax)
	}
}

func runGaugeOnce(ctx context.Context, logf func(string, string, ...any)) error {
	setup := func(err error) error {
		fuelGauge.mu.Lock()
		fuelGauge.setupErr = err.Error()
		fuelGauge.mu.Unlock()
		return err
	}
	linker, env, err := prepareStockRuntime()
	if err != nil {
		return setup(fmt.Errorf("stock runtime: %w", err))
	}
	if _, err := os.Stat(gaugeDaemon); err != nil {
		return setup(err)
	}
	if err := prepareGaugePersist(); err != nil {
		return setup(fmt.Errorf("persist dir: %w", err))
	}
	env = append(withStockLogShim(env), "SPELLBOUND_LOG_MIN_PRIO=4")
	cmd := exec.CommandContext(ctx, linker, gaugeDaemon)
	cmd.Env = env
	w := &gaugeLineWriter{g: fuelGauge}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		return setup(err)
	}
	fuelGauge.mu.Lock()
	fuelGauge.running, fuelGauge.pid, fuelGauge.setupErr = true, cmd.Process.Pid, ""
	fuelGauge.starts++
	fuelGauge.lastStart = time.Now()
	fuelGauge.mu.Unlock()
	logf("info", "hvdcp_opti started (pid %d)", cmd.Process.Pid)
	err = cmd.Wait()
	fuelGauge.mu.Lock()
	fuelGauge.running, fuelGauge.pid = false, 0
	if err == nil {
		err = errors.New("exited")
	}
	fuelGauge.lastExit = err.Error()
	fuelGauge.mu.Unlock()
	return err
}

// ocvTable maps the open-circuit voltage of a 4.4 V Li-ion cell to its
// charge (percent). Generic, not the cell's own profile: the fallback is
// good to about ten points.
var ocvTable = []struct {
	mv  float64
	pct float64
}{
	{3400, 0}, {3600, 2}, {3660, 5}, {3700, 10}, {3730, 15}, {3755, 20},
	{3775, 25}, {3790, 30}, {3810, 35}, {3830, 40}, {3855, 45}, {3885, 50},
	{3925, 55}, {3970, 60}, {4015, 65}, {4060, 70}, {4110, 75}, {4160, 80},
	{4215, 85}, {4270, 90}, {4330, 95}, {4400, 100},
}

// gaugeCellOhms is the cell and path resistance used to turn the loaded
// voltage into an open-circuit voltage.
const gaugeCellOhms = 0.2

// ocvPercent interpolates the table.
func ocvPercent(mv float64) float64 {
	if mv <= ocvTable[0].mv {
		return 0
	}
	for i := 1; i < len(ocvTable); i++ {
		if mv <= ocvTable[i].mv {
			lo, hi := ocvTable[i-1], ocvTable[i]
			return lo.pct + (hi.pct-lo.pct)*(mv-lo.mv)/(hi.mv-lo.mv)
		}
	}
	return 100
}

// voltageEstimate turns one reading into a percentage. currentMA is the
// battery current as the kernel reports it: negative while discharging.
func voltageEstimate(voltageMV, currentMA int) float64 {
	ocv := float64(voltageMV) - float64(currentMA)*gaugeCellOhms
	return ocvPercent(ocv)
}

// smoothEstimate folds a new reading into the previous estimate: slowly,
// and never against the direction of the current (a discharging battery
// does not gain charge because the load dropped for a moment).
func smoothEstimate(prev, next float64, charging bool, dt time.Duration) float64 {
	if prev < 0 {
		return next
	}
	// A time constant of ten minutes.
	alpha := dt.Seconds() / 600
	if alpha > 1 {
		alpha = 1
	}
	if alpha < 0.02 {
		alpha = 0.02
	}
	v := prev + (next-prev)*alpha
	if charging && v < prev {
		v = prev
	}
	if !charging && v > prev {
		v = prev
	}
	return v
}

// applyGaugeFallback replaces a stale kernel percentage with the voltage
// estimate. It leaves the reading alone where the gauge file is missing.
func applyGaugeFallback(info BatteryInfo) BatteryInfo {
	age, ok := gaugeUpdateAge()
	if !ok || !info.Present || info.VoltageMV <= 0 {
		return info
	}
	fuelGauge.mu.Lock()
	defer fuelGauge.mu.Unlock()
	now := time.Now()
	next := voltageEstimate(info.VoltageMV, info.CurrentMA)
	if info.Status == "Full" {
		next = 100
	}
	// Many readers poll the battery; fold in at most one reading per 30 s.
	dt := now.Sub(fuelGauge.estimated)
	if fuelGauge.estimated.IsZero() || dt > 6*time.Hour {
		fuelGauge.estimate = -1
	}
	if fuelGauge.estimate < 0 || dt >= 30*time.Second {
		fuelGauge.estimate = smoothEstimate(fuelGauge.estimate, next, info.Charging, dt)
		fuelGauge.estimated = now
	}
	fuelGauge.noteKernelCapacity(info.Capacity, now)
	if !gaugeUseEstimate(age, fuelGauge.kernelCapAt, now) {
		return info
	}
	info.Capacity = int(fuelGauge.estimate + 0.5)
	return info
}

// noteKernelCapacity remembers when the kernel percentage last changed.
// Callers hold g.mu.
func (g *gaugeState) noteKernelCapacity(capacity int, now time.Time) {
	if g.kernelCap >= 0 && capacity != g.kernelCap {
		g.kernelCapAt = now
	}
	g.kernelCap = capacity
}

// gaugeUseEstimate says whether the voltage estimate stands in for the
// kernel percentage: only when the daemon's last update is old AND the
// kernel value has not moved for a long time (frozen, as with no daemon).
func gaugeUseEstimate(age time.Duration, kernelMovedAt, now time.Time) bool {
	if age <= gaugeFreshFor {
		return false
	}
	return kernelMovedAt.IsZero() || now.Sub(kernelMovedAt) > gaugeMovedWithin
}

// runPowerGaugeCommand prints the gauge state: `power gauge [log]`.
func runPowerGaugeCommand(out io.Writer, args []string) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "log") {
		return errors.New("usage: power gauge [log]")
	}
	info := readBatteryInfo(defaultPowerSupplyDir)
	age, ok := gaugeUpdateAge()
	fuelGauge.mu.Lock()
	defer fuelGauge.mu.Unlock()
	state := "stopped"
	if fuelGauge.running {
		state = fmt.Sprintf("running pid=%d since %s", fuelGauge.pid, time.Since(fuelGauge.lastStart).Truncate(time.Second))
	}
	fmt.Fprintf(out, "Fuel gauge: hvdcp_opti %s; starts=%d", state, fuelGauge.starts)
	if fuelGauge.lastExit != "" {
		fmt.Fprintf(out, " last_exit=%q", fuelGauge.lastExit)
	}
	if fuelGauge.setupErr != "" {
		fmt.Fprintf(out, " setup_error=%q", fuelGauge.setupErr)
	}
	fmt.Fprintln(out)
	if ok {
		source := "kernel (hvdcp_opti)"
		if gaugeUseEstimate(age, fuelGauge.kernelCapAt, time.Now()) {
			source = "voltage estimate (kernel value is stale)"
		} else if age > gaugeFreshFor {
			source = "kernel (daemon asleep, kernel value still moving)"
		}
		fmt.Fprintf(out, "Kernel last update %s ago; shown %d%% from %s; estimate %.1f%% at %d mV %d mA\n",
			age, info.Capacity, source, fuelGauge.estimate, info.VoltageMV, info.CurrentMA)
	} else {
		fmt.Fprintln(out, "No QBG gauge file.")
	}
	if len(args) == 1 {
		for _, line := range fuelGauge.lines {
			fmt.Fprintln(out, line)
		}
	}
	return nil
}

// gaugeKernelCapacity reads the kernel's own percentage, for the battery log.
func gaugeKernelCapacity() int {
	f, err := os.Open("/sys/class/power_supply/battery/capacity")
	if err != nil {
		return -1
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	if s.Scan() {
		if v, err := strconv.Atoi(strings.TrimSpace(s.Text())); err == nil {
			return v
		}
	}
	return -1
}

// gaugeChargeCounterUAH is the kernel's charge counter in microampere hours
// (the stock gauge daemon keeps it), -1 when it cannot be read. It moves in
// steps of one percent of charge_full, about 4.5 mAh.
func gaugeChargeCounterUAH() int {
	v, err := strconv.Atoi(readTrim("/sys/class/power_supply/battery/charge_counter"))
	if err != nil {
		return -1
	}
	return v
}
