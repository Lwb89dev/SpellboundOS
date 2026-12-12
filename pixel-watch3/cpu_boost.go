//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// While the UI animates, the cores are held at a higher minimum clock. The
// schedutil governor starts every burst at the 614 MHz floor and takes a few
// frames to climb, which is where a swipe drops frames. The floor goes back as
// soon as the movement has stopped.
const (
	// uiBoostFreqKHz is the floor during movement (the third step of four).
	uiBoostFreqKHz = 1363200
	// uiBoostLinger keeps the floor up this long after the last moving frame so
	// a flick that chains into the next one does not drop and raise it again.
	uiBoostLinger = 600 * time.Millisecond
)

type cpuBooster struct {
	mu       sync.Mutex
	dir      string
	boosted  bool
	base     map[string]string // policy dir -> scaling_min_freq before the boost
	lastBusy time.Time
}

func newCPUBooster(dir string) *cpuBooster { return &cpuBooster{dir: dir} }

// poke is called once per UI frame loop tick: busy says something moves.
// It writes sysfs only when the state changes.
func (b *cpuBooster) poke(now time.Time, busy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if busy {
		b.lastBusy = now
		if !b.boosted {
			b.raiseLocked()
		}
		return
	}
	if b.boosted && now.Sub(b.lastBusy) >= uiBoostLinger {
		b.dropLocked()
	}
}

// release puts the floor back at once (screen off, shutdown).
func (b *cpuBooster) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.boosted {
		b.dropLocked()
	}
}

func (b *cpuBooster) raiseLocked() {
	if b.dir == "" {
		return // not wired to a cpufreq directory (tests, hosts)
	}
	b.boosted = true
	b.base = map[string]string{}
	for _, p := range cpufreqPolicies(b.dir) {
		min := strings.TrimSpace(readAttribute(p, "scaling_min_freq"))
		max, _ := strconv.Atoi(strings.TrimSpace(readAttribute(p, "scaling_max_freq")))
		cur, err := strconv.Atoi(min)
		if err != nil || max == 0 {
			continue
		}
		want := uiBoostFreqKHz
		if want > max {
			want = max
		}
		if want <= cur {
			continue
		}
		if os.WriteFile(filepath.Join(p, "scaling_min_freq"), []byte(strconv.Itoa(want)), 0o644) == nil {
			b.base[p] = min
		}
	}
}

func (b *cpuBooster) dropLocked() {
	for p, min := range b.base {
		_ = os.WriteFile(filepath.Join(p, "scaling_min_freq"), []byte(min), 0o644)
	}
	b.base = nil
	b.boosted = false
}
