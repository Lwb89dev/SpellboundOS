//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectHardwareReportPixelWatchSimulation(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("proc/sys/kernel/osrelease", "6.12.69-spellbound-trial\n")
	mustWrite("proc/cmdline", "console=ttyMSM0 androidboot.slot_suffix=_a rdinit=/init\n")
	mustWrite("proc/device-tree/model", "Google Pixel Watch 3 Luna\x00")
	mustWrite("proc/device-tree/compatible", "google,luna\x00qcom,monaco\x00")
	mustWrite("dev/fb0", "")
	mustWrite("dev/dri/card0", "")
	mustWrite("dev/ttyGS0", "")
	mustWrite("dev/input/event0", "")
	mustWrite("sys/class/input/event0/device/name", "monaco-touchscreen\n")
	mustWrite("sys/class/backlight/panel0-backlight/max_brightness", "255\n")
	mustWrite("sys/class/power_supply/battery/type", "Battery\n")
	mustWrite("sys/power/state", "freeze mem\n")
	mustWrite("sys/class/bluetooth/hci0/address", "00:11:22:33:44:55\n")
	mustWrite("sys/class/net/wlan0/operstate", "up\n")
	mustWrite("sys/class/udc/4e00000.dwc3/state", "configured\n")
	mustWrite("sys/fs/pstore/console-ramoops-0", "prev boot ok\n")

	byName := filepath.Join(root, "dev/block/by-name")
	if err := os.MkdirAll(byName, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, link := range [][2]string{
		{"boot_a", "/dev/mmcblk0p12"},
		{"init_boot_a", "/dev/mmcblk0p13"},
		{"vendor_kernel_boot_a", "/dev/mmcblk0p14"},
		{"misc", "/dev/mmcblk0p2"}, // ignored
	} {
		if err := os.Symlink(link[1], filepath.Join(byName, link[0])); err != nil {
			t.Fatal(err)
		}
	}

	rep := collectHardwareReport(root)
	if rep.BoardVariant != "luna" || rep.BoardFamily != "seluna" || rep.ActiveSlot != "_a" {
		t.Fatalf("unexpected board classification: %+v", rep)
	}
	if len(rep.Framebuffers) != 1 || len(rep.DRIDevices) != 1 || len(rep.Backlights) != 1 {
		t.Fatalf("unexpected display discovery: fb=%v dri=%v bl=%v", rep.Framebuffers, rep.DRIDevices, rep.Backlights)
	}
	if len(rep.InputDevices) != 1 || rep.InputDevices[0].Name != "monaco-touchscreen" {
		t.Fatalf("unexpected input devices: %+v", rep.InputDevices)
	}
	if len(rep.BluetoothHCI) != 1 || len(rep.USBUDC) != 1 || len(rep.PstoreFiles) != 1 {
		t.Fatalf("unexpected radio/usb/pstore: bt=%v udc=%v pstore=%v", rep.BluetoothHCI, rep.USBUDC, rep.PstoreFiles)
	}
	if len(rep.Partitions) != 3 {
		t.Fatalf("expected 3 boot partitions (misc filtered), got %+v", rep.Partitions)
	}

	var buf bytes.Buffer
	formatHardwareReport(&buf, rep)
	if !strings.Contains(buf.String(), "variant=luna family=seluna slot=_a") {
		t.Fatalf("unexpected formatted report:\n%s", buf.String())
	}
}

func TestDiagCLISaveAndJSON(t *testing.T) {
	var out bytes.Buffer
	if err := runDiagCommand(&out, []string{"hardware", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rep HardwareReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON from diag hardware --json: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "hw.json")
	out.Reset()
	if err := runDiagCommand(&out, []string{"save", dest}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"board_variant"`) {
		t.Fatalf("unexpected saved hardware report: %s", string(raw))
	}
}
