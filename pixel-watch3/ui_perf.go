//go:build linux

package main

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// uiPerf keeps the cost of the last frames, stage by stage, so the real
// frame rate and the worst frames can be read on the watch (`ui perf`).
// Recording is a few clock reads per frame.
type uiPerf struct {
	mu     sync.Mutex
	frames [uiPerfRing]perfFrame
	n      int // frames recorded since the last reset

	gc0    uint32 // garbage collector state at the last reset
	pause0 uint64
	alloc0 uint64
}

const uiPerfRing = 600

// perfFrame is one rendered frame: when it finished and what each stage took.
type perfFrame struct {
	at                                       time.Time
	data, layout, paint, convert, copy, flip time.Duration
}

func (f perfFrame) total() time.Duration {
	return f.data + f.layout + f.paint + f.convert + f.copy + f.flip
}

func (p *uiPerf) add(f perfFrame) {
	p.mu.Lock()
	p.frames[p.n%uiPerfRing] = f
	p.n++
	p.mu.Unlock()
}

func (p *uiPerf) reset() {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	p.mu.Lock()
	p.n = 0
	p.gc0, p.pause0, p.alloc0 = ms.NumGC, ms.PauseTotalNs, ms.TotalAlloc
	p.mu.Unlock()
	resetPaintProf()
}

// last returns the recorded frames, oldest first.
func (p *uiPerf) last() []perfFrame {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := min(p.n, uiPerfRing)
	out := make([]perfFrame, 0, n)
	for i := p.n - n; i < p.n; i++ {
		out = append(out, p.frames[i%uiPerfRing])
	}
	return out
}

func millis(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func percentile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[min(len(sorted)-1, int(q*float64(len(sorted))))]
}

// report summarises the recorded frames: frame rate, the time of each stage
// (average, 95th percentile, worst), the gaps between frames and how many
// frames were late for a 60 Hz display.
func (p *uiPerf) report() string {
	fr := p.last()
	if len(fr) < 2 {
		return fmt.Sprintf("ui perf: %d frames recorded\n", len(fr))
	}
	var b strings.Builder
	span := fr[len(fr)-1].at.Sub(fr[0].at)
	fmt.Fprintf(&b, "ui perf: %d frames in %.2fs = %.1f fps\n", len(fr), span.Seconds(), float64(len(fr)-1)/span.Seconds())
	stage := func(name string, get func(perfFrame) time.Duration) {
		d := make([]time.Duration, len(fr))
		var sum time.Duration
		for i, f := range fr {
			d[i] = get(f)
			sum += d[i]
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		fmt.Fprintf(&b, "  %-8s avg %6.2f ms  p95 %6.2f ms  max %6.2f ms\n", name, millis(sum/time.Duration(len(d))), millis(percentile(d, 0.95)), millis(d[len(d)-1]))
	}
	stage("data", func(f perfFrame) time.Duration { return f.data })
	stage("layout", func(f perfFrame) time.Duration { return f.layout })
	stage("paint", func(f perfFrame) time.Duration { return f.paint })
	stage("convert", func(f perfFrame) time.Duration { return f.convert })
	stage("copy", func(f perfFrame) time.Duration { return f.copy })
	stage("flip", func(f perfFrame) time.Duration { return f.flip })
	stage("total", perfFrame.total)
	gaps := make([]time.Duration, 0, len(fr)-1)
	late := 0
	for i := 1; i < len(fr); i++ {
		gaps = append(gaps, fr[i].at.Sub(fr[i-1].at))
	}
	for _, f := range fr {
		if f.total() > 16700*time.Microsecond {
			late++
		}
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	over := 0
	for _, g := range gaps {
		if g > 25*time.Millisecond {
			over++
		}
	}
	fmt.Fprintf(&b, "  gap between frames: p50 %.1f ms  p95 %.1f ms  max %.1f ms; %d gaps over 25 ms; %d of %d frames cost over 16.7 ms\n",
		millis(percentile(gaps, 0.5)), millis(percentile(gaps, 0.95)), millis(gaps[len(gaps)-1]), over, late, len(fr))
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	p.mu.Lock()
	cycles, paused, alloc := ms.NumGC-p.gc0, time.Duration(ms.PauseTotalNs-p.pause0), ms.TotalAlloc-p.alloc0
	p.mu.Unlock()
	var worst time.Duration
	for i := uint32(0); i < min(cycles, 256); i++ { // PauseNs is a ring of the last 256 cycles
		worst = max(worst, time.Duration(ms.PauseNs[(ms.NumGC+255-i)%256]))
	}
	fmt.Fprintf(&b, "  gc: %d cycles, stopped the program %.2f ms in total (worst %.2f ms); allocated %.1f MB, heap %.1f MB, %d goroutines\n",
		cycles, millis(paused), millis(worst), float64(alloc)/1e6, float64(ms.HeapAlloc)/1e6, runtime.NumGoroutine())
	b.WriteString(paintBreakdown(len(fr)))
	return b.String()
}

// paintPhase names a part of painting a frame whose cost is added up across
// frames, so `ui perf` can say where the paint time goes.
type paintPhase uint8

const (
	phScrim paintPhase = iota
	phBackground
	phChrome
	phFades
	phFixed
	phIndicator
	phScratch // clearing and blitting a layer that is moving
	phItem0   // one phase per item kind from here on
	phCount   = phItem0 + paintItemKinds
)

// paintItemKinds is how many item kinds have a phase of their own.
const paintItemKinds = 24

var phaseNames = [phCount]string{phScrim: "scrim", phBackground: "background", phChrome: "chrome", phFades: "edge fades",
	phFixed: "fixed items", phIndicator: "scroll bar", phScratch: "scratch+blit",
	phItem0 + paintPhase(kText): "item text", phItem0 + paintPhase(kButton): "item button", phItem0 + paintPhase(kIconBtn): "item icon button",
	phItem0 + paintPhase(kTile): "item tile", phItem0 + paintPhase(kRow): "item row", phItem0 + paintPhase(kSlider): "item slider",
	phItem0 + paintPhase(kCard): "item card", phItem0 + paintPhase(kSwatch): "item swatch", phItem0 + paintPhase(kChip): "item chip",
	phItem0 + paintPhase(kHeader): "item header", phItem0 + paintPhase(kDivider): "item divider", phItem0 + paintPhase(kProgress): "item progress",
	phItem0 + paintPhase(kEmpty): "item empty", phItem0 + paintPhase(kHandle): "item handle", phItem0 + paintPhase(kPreview): "item preview",
	phItem0 + paintPhase(kDisplay): "item display", phItem0 + paintPhase(kHeart): "item heart",
	phItem0 + paintPhase(kApp): "item app", phItem0 + paintPhase(kTitle): "item title", phItem0 + paintPhase(kNote): "item note",
	phItem0 + paintPhase(kLine): "item line", phItem0 + paintPhase(kBadge): "item badge"}

var paintProf struct {
	ns [phCount]atomic.Int64
	n  [phCount]atomic.Int64
}

// since adds the time since t0 to a phase and returns now, so phases chain:
//
//	t := time.Now(); ...; t = since(phChrome, t)
func since(ph paintPhase, t0 time.Time) time.Time {
	now := time.Now()
	paintProf.ns[ph].Add(int64(now.Sub(t0)))
	paintProf.n[ph].Add(1)
	return now
}

func resetPaintProf() {
	for i := range paintProf.ns {
		paintProf.ns[i].Store(0)
		paintProf.n[i].Store(0)
	}
}

// paintBreakdown lists the phases by total time, per frame.
func paintBreakdown(frames int) string {
	type row struct {
		name  string
		ms    float64
		calls int64
	}
	var rows []row
	for i := range paintProf.ns {
		if ns := paintProf.ns[i].Load(); ns > 0 && phaseNames[i] != "" {
			rows = append(rows, row{phaseNames[i], float64(ns) / 1e6 / float64(max(frames, 1)), paintProf.n[i].Load()})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ms > rows[j].ms })
	var b strings.Builder
	b.WriteString("  paint by phase (ms per frame, calls per frame):\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "    %-18s %6.2f ms  x%.1f\n", r.name, r.ms, float64(r.calls)/float64(max(frames, 1)))
	}
	return b.String()
}
