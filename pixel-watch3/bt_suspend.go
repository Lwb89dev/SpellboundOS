//go:build linux

package main

import (
	"os"
	"path/filepath"
	"time"
)

// The Bluetooth bring-up pins the HCI UART awake (power/control=on) so no
// BLE traffic is lost, and msm_geni_serial then refuses system suspend
// ("Active userspace vote", -EBUSY). Hand the UART back to runtime PM just
// for the sleep.
const (
	btUARTPowerDir = "/sys/class/tty/ttyHS0/device/power"
	// The driver autosuspends 150 ms after the last byte.
	uartSuspendWait = 2 * time.Second
	// Nodes of the stock nitrous driver.
	btLPMPath     = "/proc/bluetooth/sleep/lpm"
	btDriverPMDir = "/sys/bus/platform/devices/soc:btbcm/power"
)

// enableBluetoothHostWake lets incoming BLE data wake the suspended SoC.
// With its LPM on, nitrous lowers DEV_WAKE and arms the controller's
// HOST_WAKE interrupt around every system suspend by itself. The device is
// pinned first: if it runtime-suspended while the system is awake, DEV_WAKE
// would drop and the controller would stop listening to the UART.
func enableBluetoothHostWake(pmDir, lpmPath string) error {
	if err := os.WriteFile(filepath.Join(pmDir, "control"), []byte("on"), 0o644); err != nil {
		return err
	}
	return os.WriteFile(lpmPath, []byte("1"), 0o644)
}

// releaseUARTForSuspend lets a pinned UART runtime-suspend and returns the
// function that pins it again. It does nothing if the UART is not pinned.
func releaseUARTForSuspend(powerDir string, wait time.Duration) (restore func()) {
	control := filepath.Join(powerDir, "control")
	if readTrim(control) != "on" || os.WriteFile(control, []byte("auto"), 0o644) != nil {
		return func() {}
	}
	status := filepath.Join(powerDir, "runtime_status")
	for deadline := time.Now().Add(wait); readTrim(status) != "suspended" && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	return func() { _ = os.WriteFile(control, []byte("on"), 0o644) }
}
