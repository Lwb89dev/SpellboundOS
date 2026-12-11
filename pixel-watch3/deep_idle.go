//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Stock Wear OS suspends with s2idle (its init script writes it to
// mem_sleep). There the last CPU going idle powers off the cluster domain,
// which is when the RPM is told that the main oscillator may stop. That
// needs the domain's boot vote released; with the kernel's default "deep"
// mode, releasing it made every suspend end at once.
//
// A hang in this mode would come back on every boot, so a marker file exists
// during each suspend: finding it at boot means the watch never woke up, and
// deep idle stays off until someone turns it on again.
const (
	memSleepPath    = "/sys/power/mem_sleep"
	cpuDomainDevice = "soc:psci"
	// Below this a suspend that never ended is just a flat battery.
	deepIdleEmptyMV = 3450
)

type deepIdle struct {
	memSleep, devices, stateDir string
}

func (d deepIdle) marker() string  { return filepath.Join(d.stateDir, "power", "sleep.pending") }
func (d deepIdle) offFile() string { return filepath.Join(d.stateDir, "power", "deep-idle.off") }

// sleepMarker is the marker path while deep idle is on, else empty.
var sleepMarker string

// armSleepMarker creates the marker and returns the function that removes it
// after the resume. The kernel syncs filesystems before it suspends.
func armSleepMarker(path string, batteryMV int) (disarm func()) {
	if path == "" || os.WriteFile(path, []byte(strconv.Itoa(batteryMV)), 0o600) != nil {
		return func() {}
	}
	return func() { _ = os.Remove(path) }
}

// enable selects s2idle before releasing the cluster domain, never the other
// way round, so no suspend can run with the pair that wakes at once.
func (d deepIdle) enable() error {
	if err := os.MkdirAll(filepath.Dir(d.marker()), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(d.memSleep, []byte("s2idle"), 0o644); err != nil {
		return err
	}
	if slices.Contains(pendingSyncState(d.devices), cpuDomainDevice) {
		if err := forceSyncState(d.devices, []string{cpuDomainDevice}); err != nil {
			return err
		}
	}
	sleepMarker = d.marker()
	return nil
}

func (d deepIdle) turnOff(reason string) error {
	if err := os.MkdirAll(filepath.Dir(d.offFile()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(d.offFile(), []byte(reason+"\n"), 0o600)
}

// boot turns deep idle on, unless it was turned off or the last suspend
// never ended.
func (d deepIdle) boot(out io.Writer) error {
	if raw, err := os.ReadFile(d.marker()); err == nil {
		_ = os.Remove(d.marker())
		mv, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || mv >= deepIdleEmptyMV {
			reason := fmt.Sprintf("a suspend never ended (battery %dmV)", mv)
			if err := d.turnOff(reason); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(out, "the battery ran out during a suspend (%dmV)\n", mv)
		}
	}
	if reason := readTrim(d.offFile()); reason != "" {
		return fmt.Errorf("deep idle stays off: %s", reason)
	}
	if err := d.enable(); err != nil {
		return err
	}
	fmt.Fprintln(out, "deep idle on")
	return nil
}

func (d deepIdle) status(out io.Writer) {
	released := !slices.Contains(pendingSyncState(d.devices), cpuDomainDevice)
	fmt.Fprintf(out, "mem_sleep: %s; CPU cluster domain released: %v\n", readTrim(d.memSleep), released)
	if reason := readTrim(d.offFile()); reason != "" {
		fmt.Fprintf(out, "off from the next boot: %s\n", reason)
	}
}

func runPowerDeepIdleCommand(out io.Writer, args []string, d deepIdle, persistent bool) error {
	const usage = "usage: power deep-idle [status | boot | on | off]"
	if len(args) > 1 {
		return errors.New(usage)
	}
	verb := "status"
	if len(args) == 1 {
		verb = args[0]
	}
	if verb != "status" && !persistent {
		return errors.New("deep idle needs userdata for its safety marker")
	}
	switch verb {
	case "status":
		d.status(out)
		return nil
	case "boot":
		return d.boot(out)
	case "on":
		_ = os.Remove(d.offFile())
		if err := d.enable(); err != nil {
			return err
		}
		d.status(out)
		return nil
	case "off":
		// A released vote cannot be taken back, so this needs a reboot.
		if err := d.turnOff("turned off by hand"); err != nil {
			return err
		}
		fmt.Fprintln(out, "deep idle off from the next boot")
		return nil
	default:
		return errors.New(usage)
	}
}
