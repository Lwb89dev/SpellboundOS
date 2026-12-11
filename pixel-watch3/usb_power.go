//go:build linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// The Qualcomm dwc3 glue refuses system suspend while the port is in
// peripheral mode ("peripheral mode still active", -EBUSY), and our extcon
// shim never reports that the cable is gone. So the port role follows the
// charger state from userspace: "none" off the cradle, which lets the
// controller runtime-suspend, and "peripheral" again on the cradle, which
// brings the USB console back.
const (
	usbRoleModePath      = "/sys/bus/platform/devices/4e00000.hsusb/mode"
	usbRuntimeStatusPath = "/sys/bus/platform/devices/4e00000.dwc3/power/runtime_status"
	usbRolePoll          = 2 * time.Second
	// A single offline reading may be a glitch while the charger renegotiates.
	usbRoleOfflineReads = 2
)

// usbCableState reports whether external power is present. known is false
// while no charger supply is registered, so a missing driver never turns
// the USB console off.
func usbCableState(powerSupplyDir string) (present, known bool) {
	entries, err := os.ReadDir(powerSupplyDir)
	if err != nil {
		return false, false
	}
	for _, entry := range entries {
		dir := filepath.Join(powerSupplyDir, entry.Name())
		switch readAttribute(dir, "type") {
		case "USB", "Mains", "Wireless":
			switch readAttribute(dir, "online") {
			case "1":
				return true, true
			case "0":
				known = true
			}
		}
	}
	return false, known
}

// usbRoleHeld pauses the switch while a test drives the port itself.
var usbRoleHeld atomic.Bool

type usbRoleSwitch struct {
	supplyDir, modePath string
	offline             int
}

// step moves the port role towards the cable state and returns the role it
// wrote, or "" when nothing changed.
func (s *usbRoleSwitch) step() (string, error) {
	present, known := usbCableState(s.supplyDir)
	if !known || usbRoleHeld.Load() {
		return "", nil
	}
	want := "peripheral"
	if present {
		s.offline = 0
	} else {
		s.offline++
		if s.offline < usbRoleOfflineReads {
			return "", nil
		}
		want = "none"
	}
	// An unreadable mode file means another board; "host" is never ours.
	if cur := readTrim(s.modePath); cur == "" || cur == want || cur == "host" {
		return "", nil
	}
	if err := os.WriteFile(s.modePath, []byte(want), 0o644); err != nil {
		return "", err
	}
	return want, nil
}

func usbPortState() string {
	mode, status := readTrim(usbRoleModePath), readTrim(usbRuntimeStatusPath)
	if mode == "" {
		return "?"
	}
	return mode + "/" + status
}

func runUSBRoleSwitch(ctx context.Context, rt *osRuntime) {
	s := &usbRoleSwitch{supplyDir: defaultPowerSupplyDir, modePath: usbRoleModePath}
	lastErr := ""
	for {
		role, err := s.step()
		switch {
		case err != nil && err.Error() != lastErr:
			lastErr = err.Error()
			if rt != nil && rt.logs != nil {
				rt.logs.Log("warn", "usb", "role switch failed: %v", err)
			}
		case role != "":
			lastErr = ""
			if rt != nil && rt.logs != nil {
				rt.logs.Log("notice", "usb", "port role -> %s", role)
			}
			appendBatteryLog(rt, "usb port role -> "+role)
		}
		sleepCtx(ctx, usbRolePoll)
		if ctx.Err() != nil {
			return
		}
	}
}
