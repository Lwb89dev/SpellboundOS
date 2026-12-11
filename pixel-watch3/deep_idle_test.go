//go:build linux

package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func newTestDeepIdle(t *testing.T) deepIdle {
	t.Helper()
	root := t.TempDir()
	d := deepIdle{
		memSleep: filepath.Join(root, "mem_sleep"),
		devices:  filepath.Join(root, "devices"),
		stateDir: filepath.Join(root, "state"),
	}
	writeSysfsFile(t, d.memSleep, "s2idle [deep]\n")
	writeSysfsFile(t, filepath.Join(d.devices, cpuDomainDevice, "state_synced"), "0\n")
	t.Cleanup(func() { sleepMarker = "" })
	return d
}

func domainSynced(d deepIdle) string {
	return readTrim(filepath.Join(d.devices, cpuDomainDevice, "state_synced"))
}

func TestDeepIdleBootSelectsS2idleAndReleasesDomain(t *testing.T) {
	d := newTestDeepIdle(t)
	if err := d.boot(io.Discard); err != nil {
		t.Fatal(err)
	}
	if readTrim(d.memSleep) != "s2idle" || domainSynced(d) != "1" || sleepMarker != d.marker() {
		t.Fatalf("mem_sleep=%q synced=%q marker=%q", readTrim(d.memSleep), domainSynced(d), sleepMarker)
	}
}

func TestDeepIdleStaysOffAfterASuspendThatNeverEnded(t *testing.T) {
	d := newTestDeepIdle(t)
	writeSysfsFile(t, d.marker(), "3900")
	for boot := 1; boot <= 2; boot++ {
		if err := d.boot(io.Discard); err == nil {
			t.Fatalf("boot %d turned deep idle on after a hang", boot)
		}
		if domainSynced(d) != "0" || sleepMarker != "" {
			t.Fatalf("boot %d changed the hardware", boot)
		}
	}
	if err := runPowerDeepIdleCommand(io.Discard, []string{"on"}, d, true); err != nil {
		t.Fatal(err)
	}
	if domainSynced(d) != "1" {
		t.Fatal("on did not enable deep idle")
	}
}

func TestDeepIdleIgnoresFlatBattery(t *testing.T) {
	d := newTestDeepIdle(t)
	writeSysfsFile(t, d.marker(), "3300")
	if err := d.boot(io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.marker()); !os.IsNotExist(err) {
		t.Fatal("stale marker left behind")
	}
}

func TestSleepMarkerExistsOnlyDuringSuspend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sleep.pending")
	disarm := armSleepMarker(path, 4012)
	if got := readTrim(path); got != "4012" {
		t.Fatalf("marker = %q", got)
	}
	disarm()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("marker survived the resume")
	}
	armSleepMarker("", 4012)() // deep idle off: nothing to do
}
