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
	"strconv"
	"strings"
	"syscall"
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
	if len(rep.Partitions) == 0 {
		rep.Partitions = discoverSysBlockPartitions(p("/sys/block"))
	}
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

func discoverSysBlockPartitions(sysBlockDir string) []PartitionInfo {
	devs, err := os.ReadDir(sysBlockDir)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []PartitionInfo
	for _, dev := range devs {
		devName := dev.Name()
		if !strings.HasPrefix(devName, "mmcblk") && !strings.HasPrefix(devName, "sd") {
			continue
		}
		devPath := filepath.Join(sysBlockDir, devName)
		subs, err := os.ReadDir(devPath)
		if err != nil {
			continue
		}
		for _, sub := range subs {
			if !strings.HasPrefix(sub.Name(), devName) || sub.Name() == devName {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(devPath, sub.Name(), "uevent"))
			if err != nil {
				continue
			}
			var partName, blkDev string
			for _, line := range strings.Split(string(raw), "\n") {
				if v, ok := strings.CutPrefix(line, "PARTNAME="); ok {
					partName = strings.TrimSpace(v)
				} else if v, ok := strings.CutPrefix(line, "DEVNAME="); ok {
					blkDev = "/dev/" + strings.TrimSpace(v)
				}
			}
			if partName == "" || seen[partName] || !isInterestingPartition(partName) {
				continue
			}
			seen[partName] = true
			if blkDev == "" {
				blkDev = "/dev/" + sub.Name()
			}
			out = append(out, PartitionInfo{Name: partName, Target: blkDev})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func parseInsmodArgs(args []string) (targets []string, params map[string]string) {
	params = make(map[string]string)
	var lastMod string
	for _, tok := range args {
		if strings.Contains(tok, "=") && !strings.HasSuffix(tok, ".ko") {
			if lastMod != "" {
				if params[lastMod] != "" {
					params[lastMod] += " " + tok
				} else {
					params[lastMod] = tok
				}
			}
			continue
		}
		lastMod = filepath.Base(tok)
		targets = append(targets, lastMod)
	}
	return targets, params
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
	return runDiagCommandWithRuntime(out, args, nil)
}

func runDiagCommandWithRuntime(out io.Writer, args []string, rt *osRuntime) error {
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
	case "cmdline":
		raw, err := os.ReadFile("/proc/cmdline")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, strings.TrimSpace(string(raw)))
		return nil
	case "bt-probe":
		fmt.Fprintf(out, "Bluetooth HCI: %v\n", listDirNames("/sys/class/bluetooth"))
		fmt.Fprintf(out, "RFKill nodes:  %v\n", listDirNames("/sys/class/rfkill"))
		for _, rf := range listDirNames("/sys/class/rfkill") {
			dir := filepath.Join("/sys/class/rfkill", rf)
			fmt.Fprintf(out, "  %s: name=%s type=%s state=%s\n",
				rf, readAttribute(dir, "name"), readAttribute(dir, "type"), readAttribute(dir, "state"))
		}
		fmt.Fprintf(out, "UART ttyHS*:   %v\n", listMatchingNames("/dev", "ttyHS"))
		fmt.Fprintf(out, "Serial bus:    %v\n", listDirNames("/sys/bus/serial/devices"))
		return nil
	case "mount-vendor-ro":
		summary, err := mountStockVendorRO()
		for _, line := range summary {
			fmt.Fprintln(out, line)
		}
		return err
	case "h5-sensors":
		return runDiagH5Sensors(out, args[1:], rt)
	case "nanohub-probe":
		return runDiagNanohubProbe(out, args[1:], rt)
	case "nanohub-link":
		return runDiagNanohubLink(out, args[1:])
	case "nanohub-usf":
		return runDiagNanohubUSF(out, args[1:], rt)
	case "usf-stats":
		return runDiagUSFStats(out, args[1:])
	case "usf-stop":
		return runDiagUSFStop(out, args[1:])
	case "chre":
		return runDiagChre(out, args[1:])
	case "usf-batch":
		return runDiagUSFBatch(out, args[1:])
	case "field-test":
		return runDiagFieldTest(out, args[1:], rt)
	case "goroutines":
		_, err := io.WriteString(out, goroutineDump())
		return err
	case "part-hash":
		return runDiagPartHash(out, args[1:])
	case "part-dump":
		return runDiagPartDump(out, args[1:])
	case "stock-runtime":
		return runDiagStockRuntime(out, args[1:])
	case "h6-audio":
		return runDiagH6Audio(out, rt)
	case "audio-pcm":
		return runDiagAudioPCM(out, args[1:])
	case "audio-mixer":
		return runDiagAudioMixer(out, args[1:])
	case "audio-tone":
		return runDiagAudioTone(out, args[1:])
	case "audio-gpr":
		return runDiagAudioGPR(out)
	case "h6-gnss":
		return runDiagH6GNSS(out, args[1:], rt)
	case "qrtr":
		return runDiagQRTR(out)
	case "gpr":
		return runDiagGPR(out, args[1:])
	case "modstrings":
		return runDiagModStrings(out, args[1:])
	case "insmod-vendor":
		if len(args) < 2 {
			return errors.New("usage: diag insmod-vendor <module.ko> [key=val ...]")
		}
		targets, params := parseInsmodArgs(args[1:])
		var errs []string
		loaded, failed := loadVendorTargetsWithParams("/vendor_dlkm/lib/modules", targets, params, func(msg string) {
			errs = append(errs, msg)
		})
		fmt.Fprintf(out, "insmod-vendor %v: loaded=%d failed=%d\n", targets, loaded, failed)
		for _, e := range errs {
			fmt.Fprintf(out, "  %s\n", e)
		}
		// Report failures to callers such as the autostart log; an
		// unreadable vendor_dlkm (not mounted yet) loads nothing.
		if loaded == 0 || failed > 0 {
			return fmt.Errorf("insmod-vendor %v: loaded=%d failed=%d (is vendor_dlkm mounted?)", targets, loaded, failed)
		}
		return nil
	case "pstore":
		limit := 80
		if len(args) == 2 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n <= 0 {
				return errors.New("usage: diag pstore [positive-lines]")
			}
			limit = n
		} else if len(args) > 2 {
			return errors.New("usage: diag pstore [lines]")
		}
		files := listDirNames("/sys/fs/pstore")
		if len(files) == 0 {
			fmt.Fprintln(out, "pstore: empty")
			return nil
		}
		for _, name := range files {
			path := filepath.Join("/sys/fs/pstore", name)
			raw, err := os.ReadFile(path)
			if err != nil {
				fmt.Fprintf(out, "=== %s (read error: %v) ===\n", name, err)
				continue
			}
			lines := strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n")
			total := len(lines)
			if total > limit {
				lines = lines[total-limit:]
			}
			fmt.Fprintf(out, "=== %s (%d bytes, showing %d/%d lines) ===\n", name, len(raw), len(lines), total)
			for _, line := range lines {
				fmt.Fprintln(out, line)
			}
		}
		return nil
	case "debugfs":
		// RAM only; the power, clock and regulator state used to find what
		// keeps the SoC awake lives here.
		if err := mountDebugfs(); err != nil {
			return err
		}
		fmt.Fprintln(out, "debugfs mounted on /sys/kernel/debug")
		return nil
	case "suspend-debug":
		return enableSuspendDebug(out)
	case "sleep-stats":
		if s := sleepStats(sleepStatsDir); s != "" {
			fmt.Fprintln(out, s)
			return nil
		}
		return errors.New("no sleep stats: run diag debugfs and diag insmod-vendor qcom_stats.ko")
	case "sysfs":
		const usage = "usage: diag sysfs <path> [byte-offset]"
		if len(args) != 2 && len(args) != 3 {
			return errors.New(usage)
		}
		offset := 0
		if len(args) == 3 {
			n, err := strconv.Atoi(args[2])
			if err != nil || n < 0 {
				return errors.New(usage)
			}
			offset = n
		}
		clean := filepath.Clean(args[1])
		allowed := strings.HasPrefix(clean, "/sys/") || clean == "/sys" ||
			strings.HasPrefix(clean, "/proc/") || clean == "/proc" ||
			strings.HasPrefix(clean, "/dev/") || clean == "/dev" ||
			strings.HasPrefix(clean, "/vendor_dlkm/") || clean == "/vendor_dlkm" ||
			strings.HasPrefix(clean, "/vendor/firmware/") || clean == "/vendor/firmware" ||
			strings.HasPrefix(clean, "/vendor/firmware_mnt/") || clean == "/vendor/firmware_mnt" ||
			strings.HasPrefix(clean, "/vendor/etc/") || clean == "/vendor/etc" ||
			strings.HasPrefix(clean, "/run/spellbound/") || clean == "/run/spellbound" ||
			strings.HasPrefix(clean, "/lib/firmware/") || clean == "/lib/firmware"
		if !allowed {
			return errors.New("diag sysfs: path must be under /sys, /proc, /dev, /vendor_dlkm, /vendor/firmware, or /vendor/etc")
		}
		// Reading wakeup_count blocks while wakeup events are in progress
		// (always, with USB connected), which hung the console.
		if clean == "/sys/power/wakeup_count" {
			return errors.New("diag sysfs: /sys/power/wakeup_count blocks; not read")
		}
		info, err := os.Stat(clean)
		if err != nil {
			return err
		}
		if info.IsDir() {
			entries, err := os.ReadDir(clean)
			if err != nil {
				return err
			}
			for _, e := range entries {
				fmt.Fprintln(out, e.Name())
			}
			return nil
		}
		raw, err := readFileTimeout(clean, 3*time.Second)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, strings.TrimRight(string(window(raw, offset, 8192)), "\r\n"))
		return nil
	case "insmod":
		if len(args) < 2 {
			return errors.New("usage: diag insmod <module.ko> [key=val ...] [module2.ko...]")
		}
		targets, params := parseInsmodArgs(args[1:])
		var errs []string
		loaded, failed := loadVendorTargetsWithParams("/lib/modules", targets, params, func(msg string) {
			errs = append(errs, msg)
		})
		fmt.Fprintf(out, "insmod %v: loaded=%d failed=%d\n", targets, loaded, failed)
		for _, e := range errs {
			fmt.Fprintf(out, "  %s\n", e)
		}
		return nil
	case "load-stage":
		if len(args) != 2 {
			return errors.New("usage: diag load-stage <h1|h2|h3>")
		}
		var errs []string
		loaded, failed, err := loadVendorStageModules(args[1], "/lib/modules", func(msg string) {
			errs = append(errs, msg)
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Stage %s modules: loaded=%d failed=%d\n", args[1], loaded, failed)
		for _, e := range errs {
			fmt.Fprintf(out, "  %s\n", e)
		}
		return nil
	case "dmesg":
		limit := 40
		if len(args) == 2 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n <= 0 {
				return errors.New("usage: diag dmesg [positive-lines]")
			}
			limit = n
		} else if len(args) > 2 {
			return errors.New("usage: diag dmesg [lines]")
		}
		lines, err := readKernelDmesg(limit)
		if err != nil {
			return err
		}
		for _, line := range lines {
			fmt.Fprintln(out, line)
		}
		return nil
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
		return errors.New("usage: diag hardware [--json] | cmdline | pstore [lines] | sysfs <path> | insmod <mod.ko...> | load-stage <h1|h2|h3> | dmesg [lines] | partitions | save [path]")
	}
}

// readFileTimeout gives up on reads that block (some sysfs and debug
// files wait for kernel events), so the console stays usable. The stuck
// read is left behind in its goroutine.
func readFileTimeout(path string, timeout time.Duration) ([]byte, error) {
	type result struct {
		raw []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		raw, err := os.ReadFile(path)
		ch <- result{raw, err}
	}()
	select {
	case r := <-ch:
		return r.raw, r.err
	case <-time.After(timeout):
		return nil, fmt.Errorf("read %s: no data after %s", path, timeout)
	}
}

// window returns at most size bytes of raw, starting at offset.
func window(raw []byte, offset, size int) []byte {
	raw = raw[min(offset, len(raw)):]
	return raw[:min(size, len(raw))]
}

func mountDebugfs() error {
	const dir = "/sys/kernel/debug"
	if err := syscall.Mount("debugfs", dir, "debugfs", 0, ""); err != nil && !errors.Is(err, syscall.EBUSY) {
		return fmt.Errorf("mount debugfs: %w", err)
	}
	return nil
}
