//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	moduleInitIgnoreModversions = 1 << 0
	moduleInitIgnoreVermagic    = 1 << 1
)

// vendorUSBTargetModules lists Stage H1 Monaco/PM5100/USB + read-only eMMC modules
// from stock vendor_kernel_boot.
var vendorUSBTargetModules = []string{
	"qcom-reboot-reason.ko",
	"qcom-apcs-ipc-mailbox.ko",
	"qcom_glink_rpm.ko",
	"qcom_glink_smem.ko",
	"qcom_smd.ko",
	"rpm-smd.ko",
	"clk-smd-rpm.ko",
	"gcc-monaco.ko",
	"gdsc-regulator.ko",
	"stub-regulator.ko",
	"rpm-smd-regulator.ko",
	"pinctrl-monaco.ko",
	"pinctrl-spmi-gpio.ko",
	"qnoc-monaco.ko",
	"arm_smmu.ko",
	"spmi-pmic-arb.ko",
	"qcom-spmi-pmic.ko",
	"nvmem_qcom-spmi-sdam.ko",
	"qcom-spmi-adc5-gen3.ko",
	"qti-qbg-main.ko",
	"qpnp-smblite-main.ko",
	"eud.ko",
	"phy-generic.ko",
	"phy-msm-snps-hs.ko",
	"dwc3-msm.ko",
}

// vendorH2TargetModules adds Stage H2 safety/power/RTC/storage(RO) modules.
var vendorH2TargetModules = []string{
	"gbms_virt_storage.ko",
	"gvotable.ko",
	"logbuffer.ko",
	"google-bms.ko",
	"google-battery.ko",
	"google-charger.ko",
	"sw5100_bms.ko",
	"rtc-pm8xxx.ko",
	"cqhci.ko",
	"sdhci-msm.ko",
}

// vendorH3TargetModules adds Stage H3 display (DRM/MIPI-DSI/MCU) + touch + buttons modules.
var vendorH3TargetModules = []string{
	"i2c-msm-geni.ko",
	"msm_gpi.ko",
	"pm8941-pwrkey.ko",
	"qcom-pon.ko",
	"dispcc-monaco.ko",
	"panel_event_notifier.ko",
	"mcu_transport.ko",
	"mcu_display.ko",
	"msm_drm.ko",
	"wear_touch_interface.ko",
	"touch_nt383x0.ko",
}

// vendorUSBBlockedModules are intentionally skipped during diagnostic RAM boot:
// google-extcon-shim.ko enforces google,force-disabled-at-init, whereas our
// built-in pass-through extcon-google-shim binds to google,extcon-usb-shim.
var vendorUSBBlockedModules = map[string]bool{
	"google-extcon-shim.ko": true,
}

func vendorStageTargetModules(stage string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case "h1", "usb":
		return append([]string(nil), vendorUSBTargetModules...), nil
	case "h2", "power":
		out := make([]string, 0, len(vendorUSBTargetModules)+len(vendorH2TargetModules))
		out = append(out, vendorUSBTargetModules...)
		out = append(out, vendorH2TargetModules...)
		return out, nil
	case "h3", "display":
		out := make([]string, 0, len(vendorUSBTargetModules)+len(vendorH2TargetModules)+len(vendorH3TargetModules))
		out = append(out, vendorUSBTargetModules...)
		out = append(out, vendorH2TargetModules...)
		out = append(out, vendorH3TargetModules...)
		return out, nil
	default:
		return nil, fmt.Errorf("unknown hardware stage %q (use h1|h2|h3)", stage)
	}
}

func trialDuration(cmdline string) time.Duration {
	for _, arg := range strings.Fields(cmdline) {
		if value, ok := strings.CutPrefix(arg, "spellbound.trial="); ok {
			seconds, err := strconv.Atoi(value)
			if err == nil && seconds >= 1 && seconds <= 120 {
				return time.Duration(seconds) * time.Second
			}
		}
	}
	return 0
}

func m2StageFromCmdline(cmdline string) string {
	for _, arg := range strings.Fields(cmdline) {
		if value, ok := strings.CutPrefix(arg, "spellbound.m2="); ok {
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "h1", "h2", "h3":
				return strings.ToLower(strings.TrimSpace(value))
			}
		}
	}
	return ""
}

func safetyRebootDuration(cmdline string) time.Duration {
	for _, arg := range strings.Fields(cmdline) {
		if value, ok := strings.CutPrefix(arg, "spellbound.safety_reboot="); ok {
			seconds, err := strconv.Atoi(value)
			if err == nil && seconds >= 30 && seconds <= 1800 {
				return time.Duration(seconds) * time.Second
			}
		}
	}
	return 0
}

func parseModulesDep(raw string) map[string][]string {
	deps := make(map[string][]string)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		head, tail, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		mod := filepath.Base(strings.TrimSpace(head))
		if mod == "" {
			continue
		}
		var list []string
		for _, field := range strings.Fields(tail) {
			dep := filepath.Base(field)
			if dep != "" {
				list = append(list, dep)
			}
		}
		deps[mod] = list
	}
	return deps
}

func resolveModuleLoadOrder(deps map[string][]string, targets []string, blocked map[string]bool) []string {
	var order []string
	state := make(map[string]uint8) // 1=visiting, 2=done

	var visit func(name string)
	visit = func(name string) {
		name = filepath.Base(name)
		if name == "" || blocked[name] || state[name] != 0 {
			return
		}
		state[name] = 1
		for _, dep := range deps[name] {
			visit(dep)
		}
		state[name] = 2
		order = append(order, name)
	}

	for _, t := range targets {
		visit(t)
	}
	return order
}

func finitModuleFD(fd uintptr, params string, flags uintptr) error {
	paramBytes := append([]byte(params), 0)
	_, _, errno := syscall.Syscall(sysFinitModule, fd, uintptr(unsafe.Pointer(&paramBytes[0])), flags)
	runtime.KeepAlive(paramBytes)
	if errno != 0 {
		return errno
	}
	return nil
}

func loadVendorTargets(modDir string, targets []string, logFn func(string)) (loaded, failed int) {
	return loadVendorTargetsWithParams(modDir, targets, nil, logFn)
}

func loadVendorTargetsWithParams(modDir string, targets []string, modParams map[string]string, logFn func(string)) (loaded, failed int) {
	depRaw, err := os.ReadFile(filepath.Join(modDir, "modules.dep"))
	if err != nil {
		return 0, 0
	}
	deps := parseModulesDep(string(depRaw))
	order := resolveModuleLoadOrder(deps, targets, vendorUSBBlockedModules)
	flags := uintptr(moduleInitIgnoreModversions | moduleInitIgnoreVermagic)
	for _, name := range order {
		path := filepath.Join(modDir, name)
		f, err := os.Open(path)
		if err != nil && modDir != "/lib/modules" {
			f, err = os.Open(filepath.Join("/lib/modules", name))
		}
		if err != nil {
			continue
		}
		params := ""
		if modParams != nil {
			params = modParams[name]
		}
		loadErr := finitModuleFD(f.Fd(), params, flags)
		f.Close()
		if loadErr == nil || errors.Is(loadErr, syscall.EEXIST) {
			loaded++
			continue
		}
		failed++
		if logFn != nil {
			logFn(fmt.Sprintf("mod fail %s: %v", name, loadErr))
		}
	}
	return loaded, failed
}

func loadVendorBootUSBModules(modDir string, logFn func(string)) (loaded, failed int) {
	return loadVendorTargets(modDir, vendorUSBTargetModules, logFn)
}

func loadVendorStageModules(stage, modDir string, logFn func(string)) (loaded, failed int, err error) {
	targets, err := vendorStageTargetModules(stage)
	if err != nil {
		return 0, 0, err
	}
	loaded, failed = loadVendorTargets(modDir, targets, logFn)
	return loaded, failed, nil
}

func readKernelDmesg(limit int) ([]string, error) {
	fd, err := syscall.Open("/dev/kmsg", syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)

	var lines []string
	buf := make([]byte, 4096)
	for i := 0; i < 4096; i++ {
		n, err := syscall.Read(fd, buf)
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
				break
			}
			if errors.Is(err, syscall.EPIPE) {
				continue
			}
			break
		}
		if n <= 0 {
			break
		}
		raw := strings.TrimRight(string(buf[:n]), "\r\n")
		if _, msg, ok := strings.Cut(raw, ";"); ok {
			lines = append(lines, msg)
		} else {
			lines = append(lines, raw)
		}
	}
	if limit > 0 && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines, nil
}

func writeTrialKmsg(msg string) {
	if log, err := os.OpenFile("/dev/kmsg", os.O_WRONLY, 0); err == nil {
		fmt.Fprintln(log, "<5>"+msg)
		log.Close()
	}
}

// serveUSBSerialConsole exposes the interactive SpellboundOS shell over /dev/ttyGS0.
// It starts whenever the kernel command line carries spellbound.m2=, which the
// flashed image does too, so it is a root shell for anyone who can reach the
// watch's USB port. `console pin set` locks it behind a passphrase.
func serveUSBSerialConsole(ctx context.Context, rt *osRuntime) {
	for {
		if ctx.Err() != nil {
			return
		}
		fd, err := syscall.Open("/dev/ttyGS0", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
				continue
			}
		}
		// Switch to blocking I/O once opened so bufio.Scanner reads cleanly without busy-looping.
		_ = syscall.SetNonblock(fd, false)
		f := os.NewFile(uintptr(fd), "/dev/ttyGS0")
		if f == nil {
			_ = syscall.Close(fd)
			continue
		}
		writeTrialKmsg("SPELLBOUND_M2: USB serial console ready on /dev/ttyGS0")
		_, _ = fmt.Fprintln(f, "\r\nSpellboundOS / Linux ARM64 (USB diagnostic console)")
		if rt.console.configured() {
			_, _ = fmt.Fprintln(f, "Console locked: unlock <passphrase>")
		}
		_, _ = fmt.Fprint(f, "spellbound> ")
		scanner := bufio.NewScanner(f)
		// A new connection always starts locked when a passphrase is set.
		session := rt.console.newSession()
		for scanner.Scan() {
			if ctx.Err() != nil {
				break
			}
			line := strings.TrimSpace(scanner.Text())
			args := strings.Fields(line)
			if allow, reply := session.gate(args); !allow {
				if reply != "" {
					_, _ = fmt.Fprintln(f, reply)
				}
				_, _ = fmt.Fprint(f, "spellbound> ")
				continue
			}
			if len(args) == 1 && args[0] == "poweroff" {
				_, _ = fmt.Fprintln(f, "Initiating poweroff...")
				_ = rt.watchdog.Disarm()
				_ = gracefulShutdown(rt.sup, rt.logs, syscall.LINUX_REBOOT_CMD_POWER_OFF)
				break
			}
			if len(args) >= 1 && args[0] == "reboot" {
				if len(args) == 2 && args[1] == "bootloader" {
					_, _ = fmt.Fprintln(f, "Initiating reboot to bootloader...")
					_ = rt.watchdog.Disarm()
					arg := append([]byte("bootloader"), 0)
					_, _, _ = syscall.Syscall6(syscall.SYS_REBOOT,
						0xfee1dead, 0x28121969, 0xA1B2C3D4, uintptr(unsafe.Pointer(&arg[0])), 0, 0)
					runtime.KeepAlive(arg)
					break
				}
				_, _ = fmt.Fprintln(f, "Initiating reboot...")
				_ = rt.watchdog.Disarm()
				_ = gracefulShutdown(rt.sup, rt.logs, syscall.LINUX_REBOOT_CMD_RESTART)
				break
			}
			if len(args) > 0 {
				func() {
					defer func() {
						if r := recover(); r != nil {
							_, _ = fmt.Fprintf(f, "panic recovered in %q: %v\n%s\n", line, r, string(debug.Stack()))
						}
					}()
					if err := runWithRuntime(f, args, rt); err != nil {
						_, _ = fmt.Fprintf(f, "error: %v\n", err)
					}
				}()
			}
			_, _ = fmt.Fprint(f, "spellbound> ")
		}
		_ = f.Close()
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func runBootTrial(duration time.Duration) {
	const marker = "SPELLBOUND_PID1_READY"
	fmt.Printf("%s / timed reboot in %s\n", marker, duration)
	if err := syscall.Mount("devtmpfs", "/dev", "devtmpfs", 0, ""); err != nil && !errors.Is(err, syscall.EBUSY) {
		fmt.Fprintln(os.Stderr, "boot diagnostics / devtmpfs:", err)
	}
	writeTrialKmsg(marker)

	if err := os.MkdirAll("/sys/kernel/config", 0o755); err == nil {
		_ = syscall.Mount("configfs", "/sys/kernel/config", "configfs",
			syscall.MS_NOSUID|syscall.MS_NOEXEC|syscall.MS_NODEV, "")
	}

	loaded, failed := loadVendorBootUSBModules("/lib/modules", func(msg string) {
		writeTrialKmsg("SPELLBOUND_TRIAL: " + msg)
	})
	if loaded > 0 || failed > 0 {
		writeTrialKmsg(fmt.Sprintf("SPELLBOUND_TRIAL: modules loaded=%d failed=%d", loaded, failed))
	}

	usbMgr := newUSBGadgetManager(defaultConfigFSDir, defaultUDCDir, "/dev")
	configFSBound := false
	tryBindConfigFS := func() {
		if configFSBound {
			return
		}
		if _, err := os.Stat("/dev/ttyGS0"); err == nil {
			return
		}
		if len(listDirNames(defaultUDCDir)) == 0 {
			return
		}
		if _, err := usbMgr.Setup("acm"); err == nil {
			configFSBound = true
			writeTrialKmsg("SPELLBOUND_TRIAL: configfs acm bound")
		}
	}

	kernelRel := ""
	if raw, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernelRel = strings.TrimSpace(string(raw))
	}
	dtModel := ""
	if raw, err := os.ReadFile("/proc/device-tree/model"); err == nil {
		dtModel = strings.TrimRight(string(raw), "\x00\n\r ")
	}

	flags := syscall.O_WRONLY | syscall.O_NONBLOCK | syscall.O_NOCTTY
	serial := -1
	timer := time.NewTimer(duration)
	defer timer.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-timer.C:
			if serial >= 0 {
				syscall.Close(serial)
			}
			fmt.Println("SPELLBOUND_REBOOT")
			if err := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); err != nil {
				fmt.Fprintln(os.Stderr, "boot diagnostics / reboot:", err)
			}
			return
		case <-ticker.C:
			tryBindConfigFS()
			if serial < 0 {
				serial, _ = syscall.Open("/dev/ttyGS0", flags, 0)
			}
			if serial >= 0 {
				udcs := strings.Join(listDirNames(defaultUDCDir), ",")
				line := fmt.Sprintf("%s kernel=%s dt=%q mods=%d/%d udc=%s\r\n",
					marker, kernelRel, dtModel, loaded, failed, udcs)
				if _, err := syscall.Write(serial, []byte(line)); err != nil && err != syscall.EAGAIN {
					syscall.Close(serial)
					serial = -1
				}
			}
		}
	}
}
