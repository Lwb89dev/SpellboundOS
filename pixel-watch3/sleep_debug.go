//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// The CPU suspending is not the same as the SoC sleeping: the main
// oscillator only stops ("vlow") once nothing votes for a clock, a bus or a
// rail. These diagnostics show whether that happens and what holds it up.
// Everything here is RAM only.
const (
	debugfsDir    = "/sys/kernel/debug"
	sleepStatsDir = debugfsDir + "/qcom_stats"
	snapshotDir   = "/run/spellbound"
)

var presuspendSources = map[string]string{
	"clk":   debugfsDir + "/clk/clk_summary",
	"icc":   debugfsDir + "/interconnect/interconnect_summary",
	"genpd": debugfsDir + "/pm_genpd/pm_genpd_summary",
	"reg":   debugfsDir + "/regulator/regulator_summary",
}

var presuspendSnapshot atomic.Bool

// snapshotBeforeSuspend saves what is still enabled at the moment of
// suspending, when `diag suspend-debug` asked for it.
func snapshotBeforeSuspend() {
	if !presuspendSnapshot.Load() {
		return
	}
	for name, src := range presuspendSources {
		if raw, err := os.ReadFile(src); err == nil {
			_ = os.WriteFile(filepath.Join(snapshotDir, "presuspend-"+name), raw, 0o600)
		}
	}
}

// enableSuspendDebug makes the kernel log the clocks and regulators that are
// still on during each suspend, and keeps the pre-suspend snapshots.
func enableSuspendDebug(out io.Writer) error {
	if err := mountDebugfs(); err != nil {
		return err
	}
	var errs []error
	for _, name := range []string{"clk/debug_suspend", "regulator/debug_suspend"} {
		if err := os.WriteFile(filepath.Join(debugfsDir, name), []byte("1"), 0o644); err != nil {
			errs = append(errs, err)
		}
	}
	presuspendSnapshot.Store(true)
	fmt.Fprintf(out, "suspend debug on: kernel logs enabled clocks/regulators; snapshots in %s/presuspend-*\n", snapshotDir)
	return errors.Join(errs...)
}

// sleepStats summarises the SoC sleep counters, one "name=count/seconds"
// field each. It needs debugfs and qcom_stats.ko.
func sleepStats(dir string) string {
	var fields []string
	for _, name := range []string{"vlow", "vmin", "apss", "adsp", "modem"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if count, secs, ok := parseSleepStat(string(raw)); ok {
			fields = append(fields, fmt.Sprintf("%s=%d/%.0fs", name, count, secs))
		}
	}
	return strings.Join(fields, " ")
}

// sleepClockHz is the rate of the counter behind "Accumulated Duration".
const sleepClockHz = 19_200_000

func parseSleepStat(text string) (count uint64, seconds float64, ok bool) {
	var ticks uint64
	var haveCount, haveTicks bool
	for _, line := range strings.Split(text, "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Count":
			_, err := fmt.Sscan(value, &count)
			haveCount = err == nil
		case "Accumulated Duration":
			_, err := fmt.Sscan(value, &ticks)
			haveTicks = err == nil
		}
	}
	return count, float64(ticks) / sleepClockHz, haveCount && haveTicks
}
