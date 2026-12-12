//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakePolicy(t *testing.T, min, max string) (dir, minFile string) {
	t.Helper()
	dir = t.TempDir()
	p := filepath.Join(dir, "policy0")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	minFile = filepath.Join(p, "scaling_min_freq")
	for name, v := range map[string]string{"scaling_min_freq": min, "scaling_max_freq": max} {
		if err := os.WriteFile(filepath.Join(p, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, minFile
}

func readMin(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestCPUBoostRaisesTheFloorWhileMovingAndRestoresIt(t *testing.T) {
	dir, minFile := fakePolicy(t, "614400", "1708800")
	b := newCPUBooster(dir)
	t0 := time.Unix(100, 0)

	b.poke(t0, false)
	if got := readMin(t, minFile); got != "614400" {
		t.Fatalf("idle floor %s", got)
	}
	b.poke(t0, true)
	if got := readMin(t, minFile); got != "1363200" {
		t.Fatalf("floor while moving %s", got)
	}
	b.poke(t0.Add(uiBoostLinger/2), false)
	if got := readMin(t, minFile); got != "1363200" {
		t.Fatalf("floor dropped inside the linger: %s", got)
	}
	b.poke(t0.Add(uiBoostLinger/2), true) // a new movement extends it
	b.poke(t0.Add(uiBoostLinger+uiBoostLinger/4), false)
	if got := readMin(t, minFile); got != "1363200" {
		t.Fatalf("floor dropped although the movement went on: %s", got)
	}
	b.poke(t0.Add(3*uiBoostLinger), false)
	if got := readMin(t, minFile); got != "614400" {
		t.Fatalf("floor not restored: %s", got)
	}
}

func TestCPUBoostReleaseAndLimits(t *testing.T) {
	dir, minFile := fakePolicy(t, "614400", "864000")
	b := newCPUBooster(dir)
	b.poke(time.Unix(1, 0), true)
	if got := readMin(t, minFile); got != "864000" {
		t.Fatalf("the floor must not exceed the policy maximum: %s", got)
	}
	b.release()
	if got := readMin(t, minFile); got != "614400" {
		t.Fatalf("release did not restore: %s", got)
	}
	// No cpufreq at all: nothing to do, nothing to break.
	newCPUBooster("").poke(time.Unix(1, 0), true)
	none := newCPUBooster(t.TempDir())
	none.poke(time.Unix(1, 0), true)
	none.release()
}
