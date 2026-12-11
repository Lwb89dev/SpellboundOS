//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// The kernel keeps every clock, bus and rail the bootloader left on until all
// of their consumers in the device tree have a driver ("sync_state").
// SpellboundOS loads only the drivers it uses, so that never happens and the
// main oscillator cannot stop during suspend. Writing 1 to state_synced does
// the hand-over by hand, once bring-up has loaded everything we need.
const platformDevicesDir = "/sys/bus/platform/devices"

// keepBootVotes are left alone by "apply all". Releasing the CPU cluster
// power domain made every suspend end at once, woken by the MPM interrupt.
var keepBootVotes = []string{"soc:psci"}

// pendingSyncState lists the devices still holding the boot votes.
func pendingSyncState(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var pending []string
	for _, e := range entries {
		if readTrim(filepath.Join(dir, e.Name(), "state_synced")) == "0" {
			pending = append(pending, e.Name())
		}
	}
	return pending
}

func forceSyncState(dir string, names []string) error {
	var errs []error
	for _, name := range names {
		// The kernel accepts exactly "1", without a newline.
		if err := os.WriteFile(filepath.Join(dir, name, "state_synced"), []byte("1"), 0o644); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func runPowerSyncStateCommand(out io.Writer, args []string, dir string) error {
	const usage = "usage: power sync-state [list | apply <all | device...>]"
	pending := pendingSyncState(dir)
	switch {
	case len(args) == 0 || (len(args) == 1 && args[0] == "list"):
		fmt.Fprintf(out, "%d devices still hold boot votes\n", len(pending))
		for _, name := range pending {
			fmt.Fprintln(out, " ", name)
		}
		return nil
	case len(args) >= 2 && args[0] == "apply":
		targets := args[1:]
		if len(targets) == 1 && targets[0] == "all" {
			targets = slices.DeleteFunc(slices.Clone(pending), func(name string) bool {
				return slices.Contains(keepBootVotes, name)
			})
		}
		for _, name := range targets {
			if !slices.Contains(pending, name) {
				return fmt.Errorf("%s holds no boot votes", name)
			}
		}
		err := forceSyncState(dir, targets)
		fmt.Fprintf(out, "released %d, %d still pending\n", len(targets), len(pendingSyncState(dir)))
		return err
	default:
		return errors.New(usage)
	}
}
