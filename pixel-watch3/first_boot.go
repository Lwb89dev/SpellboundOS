//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// vendorUSBTargetModules lists the minimal Monaco/PM5100/USB kernel modules from
// stock vendor_kernel_boot needed to bring up USB peripheral diagnostics in RAM.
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

// vendorUSBBlockedModules are intentionally skipped during diagnostic RAM boot:
// google-extcon-shim.ko enforces google,force-disabled-at-init, whereas our
// built-in pass-through extcon-google-shim binds to google,extcon-usb-shim.
var vendorUSBBlockedModules = map[string]bool{
	"google-extcon-shim.ko": true,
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

func finitModuleFD(fd uintptr, flags uintptr) error {
	empty := [1]byte{0}
	_, _, errno := syscall.Syscall(sysFinitModule, fd, uintptr(unsafe.Pointer(&empty[0])), flags)
	if errno != 0 {
		return errno
	}
	return nil
}

func loadVendorBootUSBModules(modDir string, logFn func(string)) (loaded, failed int) {
	depRaw, err := os.ReadFile(filepath.Join(modDir, "modules.dep"))
	if err != nil {
		return 0, 0
	}
	deps := parseModulesDep(string(depRaw))
	order := resolveModuleLoadOrder(deps, vendorUSBTargetModules, vendorUSBBlockedModules)
	flags := uintptr(moduleInitIgnoreModversions | moduleInitIgnoreVermagic)
	for _, name := range order {
		path := filepath.Join(modDir, name)
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		loadErr := finitModuleFD(f.Fd(), flags)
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

func writeTrialKmsg(msg string) {
	if log, err := os.OpenFile("/dev/kmsg", os.O_WRONLY, 0); err == nil {
		fmt.Fprintln(log, "<5>"+msg)
		log.Close()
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
