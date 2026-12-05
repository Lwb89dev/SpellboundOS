//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const defaultHWReportPath = "/run/spellbound/hw-report.json"

// PartitionInfo describes a read-only discovered Android/Linux partition entry.
type PartitionInfo struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// HardwareReport is a read-only snapshot of Pixel Watch 3 hardware nodes for bring-up.
type HardwareReport struct {
	GeneratedAt   time.Time         `json:"generated_at"`
	KernelRelease string            `json:"kernel_release,omitempty"`
	ActiveSlot    string            `json:"active_slot,omitempty"`
	BoardVariant  string            `json:"board_variant"`
	BoardFamily   string            `json:"board_family,omitempty"`
	DTModel       string            `json:"dt_model,omitempty"`
	DTCompatible  []string          `json:"dt_compatible,omitempty"`
	Framebuffers  []string          `json:"framebuffers,omitempty"`
	DRIDevices    []string          `json:"dri_devices,omitempty"`
	Backlights    []string          `json:"backlights,omitempty"`
	InputDevices  []InputDeviceInfo `json:"input_devices,omitempty"`
	PowerSupplies []string          `json:"power_supplies,omitempty"`
	SleepStates   []string          `json:"sleep_states,omitempty"`
	BluetoothHCI  []string          `json:"bluetooth_hci,omitempty"`
	NetInterfaces []string          `json:"net_interfaces,omitempty"`
	USBGadgets    []string          `json:"usb_gadgets,omitempty"`
	USBUDC        []string          `json:"usb_udc,omitempty"`
	PstoreFiles   []string          `json:"pstore_files,omitempty"`
	Partitions    []PartitionInfo   `json:"partitions,omitempty"`
}

func collectHardwareReport(root string) HardwareReport {
	p := func(rel string) string {
		if root == "" || root == "/" {
			return rel
		}
		return filepath.Join(root, strings.TrimPrefix(rel, "/"))
	}

	rep := HardwareReport{
		GeneratedAt:  time.Now().UTC(),
		BoardVariant: "unknown",
	}

	if raw, err := os.ReadFile(p("/proc/sys/kernel/osrelease")); err == nil {
		rep.KernelRelease = strings.TrimSpace(string(raw))
	}
	if raw, err := os.ReadFile(p("/proc/cmdline")); err == nil {
		rep.ActiveSlot = parseSlotSuffix(string(raw))
	}
	if raw, err := os.ReadFile(p("/proc/device-tree/model")); err == nil {
		rep.DTModel = strings.TrimRight(string(raw), "\x00\n\r ")
	}
	if raw, err := os.ReadFile(p("/proc/device-tree/compatible")); err == nil {
		for _, tok := range strings.Split(string(raw), "\x00") {
			tok = strings.TrimSpace(tok)
			if tok != "" {
				rep.DTCompatible = append(rep.DTCompatible, tok)
			}
		}
	}
	rep.BoardVariant, rep.BoardFamily = classifyPixelWatchBoard(rep.DTModel, rep.DTCompatible)

	rep.Framebuffers = listMatchingNames(p("/dev"), "fb")
	rep.DRIDevices = listMatchingNames(p("/dev/dri"), "card")
	rep.Backlights = listDirNames(p("/sys/class/backlight"))
	rep.InputDevices = discoverInputDevices(p("/dev/input"), p("/sys/class/input"))
	rep.PowerSupplies = listDirNames(p("/sys/class/power_supply"))
	if raw, err := os.ReadFile(p("/sys/power/state")); err == nil {
		rep.SleepStates = strings.Fields(string(raw))
	}
	rep.BluetoothHCI = listDirNames(p("/sys/class/bluetooth"))
	rep.NetInterfaces = listDirNames(p("/sys/class/net"))
	rep.USBGadgets = listMatchingNames(p("/dev"), "ttyGS")
	rep.USBUDC = listDirNames(p("/sys/class/udc"))
	rep.PstoreFiles = listDirNames(p("/sys/fs/pstore"))
	rep.Partitions = discoverBootPartitions(p("/dev/block/by-name"), p("/dev/block/bootdevice/by-name"))
	return rep
}

func parseSlotSuffix(cmdline string) string {
	for _, field := range strings.Fields(cmdline) {
		if val, ok := strings.CutPrefix(field, "androidboot.slot_suffix="); ok {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func classifyPixelWatchBoard(model string, compatible []string) (variant, family string) {
	haystack := strings.ToLower(model + " " + strings.Join(compatible, " "))
	switch {
	case strings.Contains(haystack, "helios"):
		return "helios", "solios"
	case strings.Contains(haystack, "selene"):
		return "selene", "seluna"
	case strings.Contains(haystack, "luna"):
		return "luna", "seluna"
	case strings.Contains(haystack, "solios") || strings.Contains(haystack, " sol"):
		return "sol", "solios"
	case strings.Contains(haystack, "linux,dummy-virt") || strings.Contains(haystack, "qemu"):
		return "qemu-virt", "emulator"
	default:
		return "unknown", ""
	}
}

func listDirNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func listMatchingNames(dir, prefix string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(names)
	return names
}

var interestingPartitionPrefixes = []string{
	"boot", "init_boot", "vendor_boot", "vendor_kernel_boot", "dtbo", "vbmeta", "super", "userdata", "modem",
}

func discoverBootPartitions(dirs ...string) []PartitionInfo {
	seen := make(map[string]bool)
	var out []PartitionInfo
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if seen[name] || !isInterestingPartition(name) {
				continue
			}
			seen[name] = true
			target, err := os.Readlink(filepath.Join(dir, name))
			if err != nil {
				target = filepath.Join(dir, name)
			}
			out = append(out, PartitionInfo{Name: name, Target: target})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func isInterestingPartition(name string) bool {
	for _, prefix := range interestingPartitionPrefixes {
		if name == prefix || strings.HasPrefix(name, prefix+"_") {
			return true
		}
	}
	return false
}

func formatHardwareReport(out io.Writer, rep HardwareReport) {
	fmt.Fprintf(out, "Board: variant=%s family=%s slot=%s kernel=%s\n",
		rep.BoardVariant, nonEmpty(rep.BoardFamily, "-"), nonEmpty(rep.ActiveSlot, "-"), nonEmpty(rep.KernelRelease, "-"))
	if rep.DTModel != "" {
		fmt.Fprintf(out, "DT model: %s\n", rep.DTModel)
	}
	fmt.Fprintf(out, "Display: fb=%d dri=%d backlight=%d\n",
		len(rep.Framebuffers), len(rep.DRIDevices), len(rep.Backlights))
	fmt.Fprintf(out, "Input: evdev=%d  Power: supplies=%d sleep=%v\n",
		len(rep.InputDevices), len(rep.PowerSupplies), rep.SleepStates)
	fmt.Fprintf(out, "Radios: bt=%v net=%v\n", rep.BluetoothHCI, rep.NetInterfaces)
	fmt.Fprintf(out, "USB: udc=%v gadgets=%v  pstore=%d  partitions=%d\n",
		rep.USBUDC, rep.USBGadgets, len(rep.PstoreFiles), len(rep.Partitions))
}

func runDiagCommand(out io.Writer, args []string) error {
	if len(args) == 0 || args[0] == "hardware" {
		asJSON := len(args) == 2 && args[1] == "--json"
		if len(args) > 2 || (len(args) == 2 && !asJSON) {
			return errors.New("usage: diag hardware [--json]")
		}
		rep := collectHardwareReport("/")
		if asJSON {
			raw, err := json.MarshalIndent(rep, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(out, string(raw))
			return nil
		}
		formatHardwareReport(out, rep)
		return nil
	}
	switch args[0] {
	case "partitions":
		if len(args) != 1 {
			return errors.New("usage: diag partitions")
		}
		rep := collectHardwareReport("/")
		fmt.Fprintf(out, "Active slot: %s\n", nonEmpty(rep.ActiveSlot, "unknown"))
		if len(rep.Partitions) == 0 {
			fmt.Fprintln(out, "No Android/Linux boot partitions found under /dev/block/by-name.")
			return nil
		}
		for _, part := range rep.Partitions {
			fmt.Fprintf(out, "  %-22s -> %s\n", part.Name, part.Target)
		}
		return nil
	case "save":
		if len(args) > 2 {
			return errors.New("usage: diag save [path]")
		}
		target := defaultHWReportPath
		if len(args) == 2 {
			target = args[1]
		}
		rep := collectHardwareReport("/")
		raw, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := atomicWriteFile(target, append(raw, '\n'), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "Saved hardware report to %s\n", target)
		return nil
	default:
		return errors.New("usage: diag hardware [--json] | diag partitions | diag save [path]")
	}
}
