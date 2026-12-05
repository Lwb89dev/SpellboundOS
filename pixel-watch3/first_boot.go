//go:build linux

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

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

func runBootTrial(duration time.Duration) {
	const marker = "SPELLBOUND_PID1_READY"
	fmt.Printf("%s / timed reboot in %s\n", marker, duration)
	if err := syscall.Mount("devtmpfs", "/dev", "devtmpfs", 0, ""); err != nil {
		fmt.Fprintln(os.Stderr, "boot diagnostics / devtmpfs:", err)
	}
	if log, err := os.OpenFile("/dev/kmsg", os.O_WRONLY, 0); err == nil {
		fmt.Fprintln(log, "<5>"+marker)
		log.Close()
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
			if serial < 0 {
				serial, _ = syscall.Open("/dev/ttyGS0", flags, 0)
			}
			if serial >= 0 {
				if _, err := syscall.Write(serial, []byte(marker+"\r\n")); err != nil && err != syscall.EAGAIN {
					syscall.Close(serial)
					serial = -1
				}
			}
		}
	}
}
