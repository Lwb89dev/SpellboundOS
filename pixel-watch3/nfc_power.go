//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// The bootloader leaves the NFC controller (NXP SN220) running: its enable
// pin (VEN) is an output held high and its supply is always on. Stock Wear OS
// then loads a driver that manages it; SpellboundOS has no NFC, so the chip
// stayed enabled day and night with nobody to put it to rest (read on the
// watch on 2026-12-30, while looking for the 14 mA standby floor). Holding
// VEN low is the chip's hard power-down. Nothing is written to the chip, and
// a reboot into any system starts from the bootloader's state again.

const nfcEnableProp = "of_node/nxp,sn-ven-rstn"

// GPIO character device, uapi/linux/gpio.h (v1 line handles).
const (
	gpioGetLineHandleIoctl   = 0xC16CB403 // _IOWR(0xB4, 0x03, struct gpiohandle_request)
	gpioGetLineValuesIoctl   = 0xC040B408 // _IOWR(0xB4, 0x08, struct gpiohandle_data)
	gpioHandleRequestOutput  = 1 << 1
	gpioHandleRequestMaxLine = 64
)

type gpioHandleRequest struct {
	lineOffsets   [gpioHandleRequestMaxLine]uint32
	flags         uint32
	defaultValues [gpioHandleRequestMaxLine]uint8
	consumer      [32]byte
	lines         uint32
	fd            int32
}

// gpioLine is an output line held by this process.
type gpioLine interface {
	Value() (int, error)
	Close() error
}

type gpioLineFD struct{ f *os.File }

func (l gpioLineFD) Close() error { return l.f.Close() }

// Value is the level read back from the pin.
func (l gpioLineFD) Value() (int, error) {
	var values [gpioHandleRequestMaxLine]uint8
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, l.f.Fd(), gpioGetLineValuesIoctl, uintptr(unsafe.Pointer(&values))); errno != 0 {
		return 0, errno
	}
	return int(values[0]), nil
}

// claimGPIOOutput takes one line of a GPIO chip and drives it to value. The
// kernel refuses (EBUSY) a line that a driver already owns.
func claimGPIOOutput(chip string, line uint32, value int) (gpioLine, error) {
	f, err := os.OpenFile(chip, os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	req := gpioHandleRequest{flags: gpioHandleRequestOutput, lines: 1}
	req.lineOffsets[0] = line
	req.defaultValues[0] = uint8(value)
	copy(req.consumer[:len(req.consumer)-1], "spellbound-nfc")
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), gpioGetLineHandleIoctl, uintptr(unsafe.Pointer(&req))); errno != 0 {
		return nil, fmt.Errorf("claim line %d of %s: %w", line, chip, errno)
	}
	return gpioLineFD{os.NewFile(uintptr(req.fd), "gpio-line")}, nil
}

type nfcPower struct {
	i2cDevices  string // /sys/bus/i2c/devices
	gpioDevices string // /sys/bus/gpio/devices
	dev         string // /dev
	claim       func(chip string, line uint32, value int) (gpioLine, error)
	driver      func(on bool) error // power through the stock driver, once it is loaded

	mu   sync.Mutex
	line gpioLine // held for as long as the pin is ours
}

var watchNFC = &nfcPower{
	i2cDevices: "/sys/bus/i2c/devices", gpioDevices: "/sys/bus/gpio/devices", dev: "/dev", claim: claimGPIOOutput,
	driver: func(on bool) error {
		port, err := openSN220()
		if err != nil {
			return err
		}
		defer port.Close()
		return port.Power(on)
	},
}

var errNFCDriver = errors.New("the stock driver runs the NFC controller")

var errNoNFC = errors.New("no NFC controller in the device tree")

// find reads the enable pin from the device tree: which GPIO chip and line.
func (n *nfcPower) find() (chip string, line uint32, err error) {
	props, _ := filepath.Glob(filepath.Join(n.i2cDevices, "*", nfcEnableProp))
	if len(props) == 0 {
		return "", 0, errNoNFC
	}
	device := filepath.Dir(filepath.Dir(props[0]))
	if _, err := os.Stat(filepath.Join(device, "driver")); err == nil {
		return "", 0, errNFCDriver
	}
	raw, err := os.ReadFile(props[0])
	if err != nil {
		return "", 0, err
	}
	// <&controller line flags>, big-endian cells.
	if len(raw) != 12 {
		return "", 0, fmt.Errorf("NFC enable pin: %d bytes, want 12", len(raw))
	}
	controller, line := binary.BigEndian.Uint32(raw), binary.BigEndian.Uint32(raw[4:])
	if flags := binary.BigEndian.Uint32(raw[8:]); flags != 0 {
		return "", 0, fmt.Errorf("NFC enable pin has flags %#x, not known here", flags)
	}
	chips, _ := filepath.Glob(filepath.Join(n.gpioDevices, "gpiochip*"))
	for _, c := range chips {
		if ph, err := os.ReadFile(filepath.Join(c, "of_node", "phandle")); err == nil &&
			len(ph) == 4 && binary.BigEndian.Uint32(ph) == controller {
			return filepath.Join(n.dev, filepath.Base(c)), line, nil
		}
	}
	return "", 0, fmt.Errorf("GPIO controller %#x of the NFC enable pin not found", controller)
}

// set drives the enable pin and returns the level read back from it.
func (n *nfcPower) set(on bool) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	want := 0
	if on {
		want = 1
	}
	chip, line, err := n.find()
	if errors.Is(err, errNFCDriver) && n.driver != nil {
		// Loaded for a payment (nfc_pay.go): the pin is the driver's now.
		return want, n.driver(on)
	}
	if err != nil {
		return 0, err
	}
	if n.line != nil {
		_ = n.line.Close()
		n.line = nil
	}
	held, err := n.claim(chip, line, want)
	if err != nil {
		return 0, err
	}
	n.line = held
	got, err := held.Value()
	if err != nil {
		return 0, err
	}
	if got != want {
		return got, fmt.Errorf("NFC enable pin reads %d after writing %d", got, want)
	}
	return got, nil
}

// release gives the pin up, for the driver to take. Its level stays.
func (n *nfcPower) release() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.line != nil {
		_ = n.line.Close()
		n.line = nil
	}
}

func (n *nfcPower) status() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.line == nil {
		if _, _, err := n.find(); errors.Is(err, errNFCDriver) {
			return "with the stock driver, on only while paying"
		}
		return "enable pin as the bootloader left it"
	}
	v, err := n.line.Value()
	if err != nil {
		return "enable pin unreadable: " + err.Error()
	}
	if v == 0 {
		return "off (enable pin low)"
	}
	return "on (enable pin high)"
}

func runPowerNFCCommand(out io.Writer, args []string, n *nfcPower) error {
	const usage = "usage: power nfc [status | off | on | boot]"
	if len(args) > 1 {
		return errors.New(usage)
	}
	if len(args) == 1 && args[0] != "status" {
		on := args[0] == "on"
		switch args[0] {
		case "on", "off":
		case "boot": // the Pay screen powers it when it is needed
		default:
			return errors.New(usage)
		}
		if _, err := n.set(on); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "NFC controller: %s\n", n.status())
	return nil
}
