//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// usfBatchSlotOK reports whether slot is one the stock StartSampling request
// does not use (0, 1, 10 and 15 are taken) and the table can hold (up to 16).
func usfBatchSlotOK(slot int) bool {
	switch slot {
	case 0, 1, 10, 15:
		return false
	}
	return slot >= 2 && slot <= 16
}

// frameStats summarizes when the frames of one sensor arrived.
type frameStats struct {
	at       []time.Duration // arrival of each frame since the start
	samples  []int           // samples in each frame
	firstTS  uint64          // hub timestamp of the first and last sample
	lastTS   uint64
	nSamples int
}

func (f *frameStats) add(at time.Duration, stamps []uint64) {
	if len(stamps) == 0 {
		return
	}
	if f.nSamples == 0 {
		f.firstTS = stamps[0]
	}
	f.lastTS = stamps[len(stamps)-1]
	f.nSamples += len(stamps)
	f.at = append(f.at, at)
	f.samples = append(f.samples, len(stamps))
}

func (f *frameStats) summary() string {
	if len(f.at) == 0 {
		return "no frames"
	}
	gaps := make([]time.Duration, 0, len(f.at))
	for i := 1; i < len(f.at); i++ {
		gaps = append(gaps, f.at[i]-f.at[i-1])
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	maxPer := 0
	for _, n := range f.samples {
		maxPer = max(maxPer, n)
	}
	s := fmt.Sprintf("%d frames, %d samples (%.1f per frame, at most %d), first frame at %s",
		len(f.at), f.nSamples, float64(f.nSamples)/float64(len(f.at)), maxPer, f.at[0].Truncate(time.Millisecond))
	if len(gaps) > 0 {
		s += fmt.Sprintf("; gap between frames: median %s, max %s",
			gaps[len(gaps)/2].Truncate(time.Millisecond), gaps[len(gaps)-1].Truncate(time.Millisecond))
	}
	if f.nSamples > 1 {
		s += fmt.Sprintf("; hub stamps %d..%d (span %d, %.0f per sample)",
			f.firstTS, f.lastTS, f.lastTS-f.firstTS, float64(f.lastTS-f.firstTS)/float64(f.nSamples-1))
	}
	return s
}

// runDiagUSFBatch finds out whether the sensor hub batches PPG samples:
// it starts the PPG with one more 64-bit field in the given request slot
// and prints when the frames arrive. The first run, slot 2 with 0 s, is the
// reference; a field that sets the maximum report latency should make the
// frames arrive in bursts that far apart.
func runDiagUSFBatch(out io.Writer, args []string) error {
	const usage = "usage: diag usf-batch <slot 2-16 (not 10 or 15)> <value in seconds, 0 for none> <duration 5-120 s>"
	if len(args) != 3 {
		return errors.New(usage)
	}
	slot, err1 := strconv.Atoi(args[0])
	value, err2 := strconv.ParseFloat(args[1], 64)
	secs, err3 := strconv.Atoi(args[2])
	if err1 != nil || err2 != nil || err3 != nil || !usfBatchSlotOK(slot) || value < 0 || value > 600 || secs < 5 || secs > 120 {
		return errors.New(usage)
	}
	release := usfAcquireExclusive()
	defer release()
	sess, err := openFitnessSession(false)
	if err != nil {
		return err
	}
	defer sess.close()

	ids := map[uint32]string{}
	for _, s := range hrWindowSensors {
		var id uint32
		var err error
		if s.name == "ppg sensor" {
			id, err = sess.startWith(s.name, s.mode, slot, int64(value*float64(time.Second)))
		} else {
			id, err = sess.start(s.name, s.mode)
		}
		if err != nil {
			fmt.Fprintf(out, "start %s: %v\n", s.name, err)
			continue
		}
		ids[id] = s.name
		fmt.Fprintf(out, "started %s (sampling %d)\n", s.name, id)
	}
	if len(ids) == 0 {
		return errors.New("no sensor started")
	}
	fmt.Fprintf(out, "slot %d = %gs; streaming %ds\n", slot, value, secs)

	start := time.Now()
	deadline := start.Add(time.Duration(secs) * time.Second)
	stats := map[string]*frameStats{}
	printed := 0
	for time.Now().Before(deadline) {
		kind, payload, err := sess.u.receive(deadline)
		if err != nil {
			break
		}
		if kind != usfCompact {
			continue
		}
		sampling, _, _, samples, ok := usfParseCompact(payload, uint32(fitnessClient))
		if !ok {
			continue
		}
		name := ids[sampling]
		if name == "" {
			name = fmt.Sprintf("sampling %d", sampling)
		}
		if stats[name] == nil {
			stats[name] = &frameStats{}
		}
		stamps := make([]uint64, len(samples))
		for i, s := range samples {
			stamps[i] = s.stamp
		}
		at := time.Since(start)
		stats[name].add(at, stamps)
		if strings.EqualFold(name, "ppg sensor") && printed < 40 {
			printed++
			fmt.Fprintf(out, "  %8s %s: %d samples\n", at.Truncate(time.Millisecond), name, len(samples))
		}
	}
	names := make([]string, 0, len(stats))
	for n := range stats {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(out, "%s: %s\n", n, stats[n].summary())
	}
	return nil
}
