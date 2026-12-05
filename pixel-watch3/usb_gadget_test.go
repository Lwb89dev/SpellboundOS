//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUSBGadgetConfigFSCompositeSetupAndTeardown(t *testing.T) {
	cfgDir := t.TempDir()
	udcDir := t.TempDir()
	devDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(cfgDir, "usb_gadget"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(udcDir, "4e00000.dwc3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, "ttyGS0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	rt := newOSRuntime(context.Background(), "")
	rt.usb = newUSBGadgetManager(cfgDir, udcDir, devDir)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"usb", "setup", "composite"}, rt); err != nil {
		t.Fatalf("usb setup composite failed: %v", err)
	}
	if !strings.Contains(out.String(), "udc=4e00000.dwc3 mode=composite") {
		t.Fatalf("unexpected usb setup output: %q", out.String())
	}

	root := rt.usb.gadgetRoot()
	if readAttribute(root, "idVendor") != usbVendorID || readAttribute(root, "UDC") != "4e00000.dwc3" {
		t.Fatalf("unexpected gadget attributes: vid=%s udc=%s", readAttribute(root, "idVendor"), readAttribute(root, "UDC"))
	}
	for _, fn := range []string{"acm.usb0", "ecm.usb0"} {
		target, err := os.Readlink(filepath.Join(root, "configs", "c.1", fn))
		if err != nil || !strings.HasSuffix(target, filepath.Join("functions", fn)) {
			t.Fatalf("missing symlink for %s: target=%q err=%v", fn, target, err)
		}
	}
	if readAttribute(filepath.Join(root, "functions", "ecm.usb0"), "dev_addr") != usbDevMAC {
		t.Fatal("missing ECM dev_addr MAC")
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"usb", "teardown"}, rt); err != nil {
		t.Fatal(err)
	}
	if readAttribute(root, "UDC") != "" {
		t.Fatalf("expected UDC cleared after teardown, got %q", readAttribute(root, "UDC"))
	}
}
