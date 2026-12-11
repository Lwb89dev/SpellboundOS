//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Without the stock qcom-cpufreq-hw.ko the four cores stay at the
// bootloader's clock. The driver comes up with the "performance" governor
// (from the bootloader command line), pinned at 1.7 GHz, so the autostart
// selects schedutil afterwards.
const cpufreqDir = "/sys/devices/system/cpu/cpufreq"

func cpufreqPolicies(dir string) []string {
	policies, _ := filepath.Glob(filepath.Join(dir, "policy*"))
	return policies
}

func setCPUGovernor(dir, governor string) error {
	policies := cpufreqPolicies(dir)
	if len(policies) == 0 {
		return errors.New("no cpufreq policy (is qcom-cpufreq-hw.ko loaded?)")
	}
	for _, p := range policies {
		if err := os.WriteFile(filepath.Join(p, "scaling_governor"), []byte(governor), 0o644); err != nil {
			return fmt.Errorf("set %s governor on %s: %w", governor, filepath.Base(p), err)
		}
	}
	return nil
}

func formatCPUStatus(out io.Writer, dir string) {
	policies := cpufreqPolicies(dir)
	if len(policies) == 0 {
		fmt.Fprintln(out, "CPU: no cpufreq driver")
		return
	}
	for _, p := range policies {
		fmt.Fprintf(out, "CPU %s: governor=%s now=%s kHz range=%s-%s kHz\n", filepath.Base(p),
			readAttribute(p, "scaling_governor"), readAttribute(p, "scaling_cur_freq"),
			readAttribute(p, "scaling_min_freq"), readAttribute(p, "scaling_max_freq"))
	}
}

func runPowerCPUCommand(out io.Writer, args []string, dir string) error {
	const usage = "usage: power cpu [schedutil|powersave|performance|conservative]"
	if len(args) > 1 {
		return errors.New(usage)
	}
	if len(args) == 1 {
		switch args[0] {
		case "schedutil", "powersave", "performance", "conservative":
		default:
			return errors.New(usage)
		}
		if err := setCPUGovernor(dir, args[0]); err != nil {
			return err
		}
	}
	formatCPUStatus(out, dir)
	return nil
}
