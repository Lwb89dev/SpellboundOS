//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultConfigFSDir = "/sys/kernel/config"
	defaultUDCDir      = "/sys/class/udc"
	gadgetName         = "spellbound"

	usbVendorID  = "0x1d6b" // Linux Foundation
	usbProductID = "0x0104" // Multifunction Composite Gadget
	usbDevMAC    = "02:53:42:00:00:01"
	usbHostMAC   = "02:53:42:00:00:02"
)

// USBGadgetStatus summarizes ConfigFS USB gadget and UDC state.
type USBGadgetStatus struct {
	ConfigFSAvail bool     `json:"configfs_available"`
	UDCs          []string `json:"udcs,omitempty"`
	BoundUDC      string   `json:"bound_udc,omitempty"`
	Mode          string   `json:"mode,omitempty"`
	SerialNodes   []string `json:"serial_nodes,omitempty"`
}

// USBGadgetManager configures Linux ConfigFS USB gadgets (CDC-ACM serial and/or CDC-ECM Ethernet).
type USBGadgetManager struct {
	configFSDir string
	udcDir      string
	devDir      string
}

func newUSBGadgetManager(configFSDir, udcDir, devDir string) *USBGadgetManager {
	if configFSDir == "" {
		configFSDir = defaultConfigFSDir
	}
	if udcDir == "" {
		udcDir = defaultUDCDir
	}
	if devDir == "" {
		devDir = "/dev"
	}
	return &USBGadgetManager{
		configFSDir: configFSDir,
		udcDir:      udcDir,
		devDir:      devDir,
	}
}

func (u *USBGadgetManager) gadgetRoot() string {
	return filepath.Join(u.configFSDir, "usb_gadget", gadgetName)
}

func (u *USBGadgetManager) Status() USBGadgetStatus {
	st := USBGadgetStatus{
		UDCs:        listDirNames(u.udcDir),
		SerialNodes: listMatchingNames(u.devDir, "ttyGS"),
	}
	if _, err := os.Stat(filepath.Join(u.configFSDir, "usb_gadget")); err == nil {
		st.ConfigFSAvail = true
	}
	root := u.gadgetRoot()
	st.BoundUDC = readAttribute(root, "UDC")
	st.Mode = readAttribute(filepath.Join(root, "configs", "c.1", "strings", "0x409"), "configuration")
	return st
}

// Setup configures the ConfigFS gadget in "acm", "ecm", or "composite" mode and binds it to the first UDC.
func (u *USBGadgetManager) Setup(mode string) (USBGadgetStatus, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "composite"
	}
	if mode != "acm" && mode != "ecm" && mode != "composite" {
		return USBGadgetStatus{}, fmt.Errorf("invalid USB gadget mode %q (use acm|ecm|composite)", mode)
	}
	udcs := listDirNames(u.udcDir)
	if len(udcs) == 0 {
		return USBGadgetStatus{}, errors.New("no USB device controller (UDC) found under /sys/class/udc")
	}
	gadgetBase := filepath.Join(u.configFSDir, "usb_gadget")
	if _, err := os.Stat(gadgetBase); err != nil {
		return USBGadgetStatus{}, fmt.Errorf("configfs usb_gadget unavailable at %s: %w", gadgetBase, err)
	}

	root := u.gadgetRoot()
	// Unbind first if already bound.
	if readAttribute(root, "UDC") != "" {
		_ = os.WriteFile(filepath.Join(root, "UDC"), []byte("\n"), 0o644)
	}

	writeAttr := func(rel, val string) error {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(val+"\n"), 0o644)
	}

	for _, kv := range [][2]string{
		{"idVendor", usbVendorID},
		{"idProduct", usbProductID},
		{"bcdDevice", "0x0100"},
		{"bcdUSB", "0x0200"},
		{"bDeviceClass", "0xEF"},
		{"bDeviceSubClass", "0x02"},
		{"bDeviceProtocol", "0x01"},
		{"strings/0x409/manufacturer", "SpellboundOS"},
		{"strings/0x409/product", "Pixel Watch 3"},
		{"strings/0x409/serialnumber", "spellbound-pw3"},
		{"configs/c.1/MaxPower", "250"},
		{"configs/c.1/strings/0x409/configuration", mode},
	} {
		if err := writeAttr(kv[0], kv[1]); err != nil {
			return USBGadgetStatus{}, fmt.Errorf("usb gadget %s: %w", kv[0], err)
		}
	}

	linkFunc := func(funcName string) error {
		fnDir := filepath.Join(root, "functions", funcName)
		if err := os.MkdirAll(fnDir, 0o755); err != nil {
			return err
		}
		if strings.HasPrefix(funcName, "ecm.") {
			_ = os.WriteFile(filepath.Join(fnDir, "dev_addr"), []byte(usbDevMAC+"\n"), 0o644)
			_ = os.WriteFile(filepath.Join(fnDir, "host_addr"), []byte(usbHostMAC+"\n"), 0o644)
		}
		linkPath := filepath.Join(root, "configs", "c.1", funcName)
		_ = os.Remove(linkPath)
		return os.Symlink(fnDir, linkPath)
	}

	if mode == "acm" || mode == "composite" {
		if err := linkFunc("acm.usb0"); err != nil {
			return USBGadgetStatus{}, err
		}
	}
	if mode == "ecm" || mode == "composite" {
		if err := linkFunc("ecm.usb0"); err != nil {
			return USBGadgetStatus{}, err
		}
	}

	if err := os.WriteFile(filepath.Join(root, "UDC"), []byte(udcs[0]+"\n"), 0o644); err != nil {
		return USBGadgetStatus{}, fmt.Errorf("bind UDC %s: %w", udcs[0], err)
	}
	return u.Status(), nil
}

func (u *USBGadgetManager) Teardown() error {
	root := u.gadgetRoot()
	if _, err := os.Stat(root); err != nil {
		return nil
	}
	_ = os.WriteFile(filepath.Join(root, "UDC"), []byte("\n"), 0o644)
	for _, fn := range []string{"acm.usb0", "ecm.usb0"} {
		_ = os.Remove(filepath.Join(root, "configs", "c.1", fn))
	}
	return nil
}

func runUSBCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.usb == nil {
		return errors.New("USB gadget manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.usb.Status()
		fmt.Fprintf(out, "USB: configfs=%v udcs=%v bound=%s mode=%s ttyGS=%v\n",
			st.ConfigFSAvail, st.UDCs, nonEmpty(st.BoundUDC, "-"), nonEmpty(st.Mode, "-"), st.SerialNodes)
		return nil
	}
	switch args[0] {
	case "setup":
		mode := "composite"
		if len(args) == 2 {
			mode = args[1]
		} else if len(args) > 2 {
			return errors.New("usage: usb setup [acm|ecm|composite]")
		}
		st, err := rt.usb.Setup(mode)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "USB gadget bound: udc=%s mode=%s\n", st.BoundUDC, st.Mode)
		return nil
	case "teardown":
		if err := rt.usb.Teardown(); err != nil {
			return err
		}
		fmt.Fprintln(out, "USB gadget unbound.")
		return nil
	default:
		return errors.New("usage: usb status | usb setup [acm|ecm|composite] | usb teardown")
	}
}
