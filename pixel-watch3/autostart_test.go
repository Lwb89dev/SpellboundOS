//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestAutostartEnabled(t *testing.T) {
	if !autostartEnabled("rdinit=/spellbound_init spellbound.m2=h1 spellbound.autostart=1") {
		t.Fatal("autostart flag not detected")
	}
	for _, c := range []string{"", "spellbound.autostart=0", "spellbound.autostart=10", "xspellbound.autostart=1"} {
		if autostartEnabled(c) {
			t.Fatalf("%q enabled autostart", c)
		}
	}
}

func TestRunAutostartStepsContinuesAfterFailure(t *testing.T) {
	var ran []string
	var logs []string
	run := func(args []string) error {
		ran = append(ran, args[0])
		if args[0] == "b" {
			return errors.New("boom")
		}
		return nil
	}
	runAutostartStepsTimeout([][]string{{"a"}, {"b"}, {"c"}}, run, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }, time.Second, 0)
	if strings.Join(ran, ",") != "a,b,c" {
		t.Fatalf("ran %v", ran)
	}
	if !strings.Contains(logs[1], "failed") || !strings.Contains(logs[3], "bring-up complete") {
		t.Fatalf("logs %v", logs)
	}
}

func TestRunAutostartStepsTimesOutStuckStep(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	var logs []string
	run := func(args []string) error {
		if args[0] == "stuck" {
			<-block
		}
		return nil
	}
	runAutostartStepsTimeout([][]string{{"stuck"}, {"next"}}, run, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }, 50*time.Millisecond, 0)
	if len(logs) != 3 || !strings.Contains(logs[0], "still running") || !strings.Contains(logs[1], "next") {
		t.Fatalf("logs %v", logs)
	}
	if !strings.Contains(goroutineDump(), "goroutine") {
		t.Fatal("goroutine dump empty")
	}
}

func TestAutostartStepsAreReadOnlyCommands(t *testing.T) {
	for _, step := range autostartSteps {
		joined := strings.Join(step, " ")
		for _, bad := range []string{"flash", "part-dump", "save", "wipe", "erase", "update", "mkfs", "format"} {
			if strings.Contains(joined, bad) {
				t.Fatalf("autostart step %q contains %q", joined, bad)
			}
		}
	}
}

func TestAutostartLoadsChargerAfterVendorMount(t *testing.T) {
	mount, charger := -1, -1
	for i, step := range autostartSteps {
		joined := strings.Join(step, " ")
		if strings.Contains(joined, "h5-sensors") {
			mount = i
		}
		if strings.Contains(joined, "insmod-vendor") && strings.Contains(joined, "google-charger.ko") {
			charger = i
		}
	}
	if mount < 0 || charger <= mount {
		t.Fatalf("google-charger step %d must follow the vendor_dlkm mount step %d", charger, mount)
	}
}

// The vibration motor driver lives in vendor_dlkm: it must be loaded after the
// mount, and the haptics manager re-probed afterwards, or it stays on the
// software stand-in and nothing buzzes.
func TestAutostartLoadsVibratorAndReprobesHaptics(t *testing.T) {
	mount, motor, reinit := -1, -1, -1
	for i, step := range autostartSteps {
		joined := strings.Join(step, " ")
		switch {
		case strings.Contains(joined, "h5-sensors"):
			mount = i
		case strings.Contains(joined, "insmod-vendor") && strings.Contains(joined, "cs40l26-i2c.ko"):
			motor = i
		case joined == "haptics reinit":
			reinit = i
		}
	}
	if mount < 0 || motor <= mount || reinit <= motor {
		t.Fatalf("want vendor mount (%d) < cs40l26 load (%d) < haptics reinit (%d)", mount, motor, reinit)
	}
}

// Audio comes last: it needs the vendor mount, and nothing must wait for it.
func TestAutostartWarmsAudioLast(t *testing.T) {
	if last := strings.Join(autostartSteps[len(autostartSteps)-1], " "); last != "audio warm" {
		t.Fatalf("last step is %q", last)
	}
}

func TestAudioWarmReportsAFailureAndTriesAgain(t *testing.T) {
	old := watchAudio
	defer func() { watchAudio = old }()
	watchAudio = newAudioStack()
	tries := 0
	watchAudio.bringUp = func(context.Context) error {
		if tries++; tries == 1 {
			return errors.New("no sound card")
		}
		return nil
	}
	if err := runAudioCommand(io.Discard, []string{"warm"}); err == nil {
		t.Fatal("the failure is hidden")
	}
	if err := runAudioCommand(io.Discard, []string{"warm"}); err != nil || tries != 2 {
		t.Fatalf("err=%v tries=%d", err, tries)
	}
	if err := runAudioCommand(io.Discard, []string{"warm"}); err != nil || tries != 2 {
		t.Fatalf("ready audio brought up again: err=%v tries=%d", err, tries)
	}
}

// The display comes up in the first part of the bring-up, and the watch is
// ready (the logo gives way) once buttons, crown and charger are loaded.
func TestAutostartDisplayFirstThenReady(t *testing.T) {
	last := autostartSteps[autostartDisplaySteps-1]
	if strings.Join(last, " ") != "display reinit" {
		t.Fatalf("the display part ends with %v", last)
	}
	ready := strings.Join(autostartSteps[autostartReadyAfter], " ")
	if !strings.Contains(ready, "google-charger.ko") || !strings.Contains(ready, "pat9xxx.ko") {
		t.Fatalf("ready after %q", ready)
	}
}
