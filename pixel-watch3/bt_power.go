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

// One boot without Bluetooth, to measure what the radio costs in standby. The
// choice is made at boot rather than on a running link, so the controller is
// never powered and nothing has to be torn down. It is for one boot only: any
// later restart brings the phone link back, also one the wearer makes by hand.

type btPower struct {
	rfkill, stateDir string
	off              atomic.Bool // this boot runs without Bluetooth
}

var watchBT = &btPower{rfkill: "/sys/class/rfkill", stateDir: defaultStateDir}

func (b *btPower) marker() string {
	return filepath.Join(b.stateDir, "power", "bluetooth.off-once")
}

// rfkillState is the path of the controller's power switch.
func (b *btPower) rfkillState() (string, error) {
	for _, n := range listDirNames(b.rfkill) {
		dir := filepath.Join(b.rfkill, n)
		if strings.EqualFold(readAttribute(dir, "type"), "bluetooth") {
			return filepath.Join(dir, "state"), nil
		}
	}
	return "", errors.New("no Bluetooth power switch")
}

// skipBoot uses up a request made before the restart: true when this boot goes
// without Bluetooth. If the request cannot be removed Bluetooth starts as
// usual, so that it can never stay off for good.
func (b *btPower) skipBoot() (bool, error) {
	if err := os.Remove(b.marker()); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	b.off.Store(true)
	state, err := b.rfkillState()
	if err == nil {
		err = os.WriteFile(state, []byte("0\n"), 0o644)
	}
	return true, err
}

func (b *btPower) status(out io.Writer) {
	power := "unknown"
	if state, err := b.rfkillState(); err == nil {
		switch readTrim(state) {
		case "0":
			power = "off"
		case "1":
			power = "on"
		}
	}
	fmt.Fprintf(out, "Bluetooth controller: power %s", power)
	if b.off.Load() {
		fmt.Fprint(out, "; this boot runs without Bluetooth, a restart brings it back")
	}
	fmt.Fprintln(out)
	if _, err := os.Stat(b.marker()); err == nil {
		fmt.Fprintln(out, "the next boot runs without Bluetooth")
	}
}

func runPowerBluetoothCommand(out io.Writer, args []string, b *btPower, persistent bool) error {
	const usage = "usage: power bluetooth [status | off-once | cancel]"
	if len(args) > 1 {
		return errors.New(usage)
	}
	if len(args) == 1 {
		switch args[0] {
		case "status":
		case "off-once":
			if !persistent {
				return errors.New("needs userdata to remember it over the restart")
			}
			if err := os.MkdirAll(filepath.Dir(b.marker()), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(b.marker(), nil, 0o600); err != nil {
				return err
			}
		case "cancel":
			if err := os.Remove(b.marker()); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		default:
			return errors.New(usage)
		}
	}
	b.status(out)
	return nil
}
