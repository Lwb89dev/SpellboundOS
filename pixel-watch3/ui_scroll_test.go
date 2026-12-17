//go:build linux

package main

import (
	"math"
	"testing"
	"time"
)

func TestScrollerDragFlingAndLimits(t *testing.T) {
	s := &scroller{}
	s.setMax(600)
	s.beginDrag()
	s.dragBy(-100) // finger up 100 px: content moves up, offset grows
	if s.off != 100 {
		t.Fatalf("offset %v", s.off)
	}
	s.dragBy(300) // finger down 300 px: past the top, resisted
	if s.off >= 0 || s.off < -scrollOverscrollPx {
		t.Fatalf("overscroll %v outside (−%v, 0)", s.off, scrollOverscrollPx)
	}
	s.endDrag(0)
	for i := 0; i < 120 && s.step(1.0/60); i++ {
	}
	if s.off != 0 {
		t.Fatalf("did not settle back to the top: %v", s.off)
	}

	// A fling decelerates monotonically and stops inside the range.
	s.beginDrag()
	s.endDrag(-1800) // finger moving up fast
	prev := s.off
	frames := 0
	for s.step(1.0/60) && frames < 600 {
		if s.off < prev {
			t.Fatal("offset went backwards during a fling")
		}
		prev = s.off
		frames++
	}
	if frames == 0 || frames >= 600 || s.off <= 0 || s.off > 600 {
		t.Fatalf("fling frames=%d off=%v", frames, s.off)
	}
	// Touching the list stops inertia at once.
	s.off = 100
	s.endDrag(-2000)
	s.beginDrag()
	if s.moving() || s.vel != 0 {
		t.Fatal("beginDrag did not stop the fling")
	}
}

// A fling that reaches an end goes a little past it, comes back with one small
// bounce and rests exactly at the end, on the same curve at any frame rate.
func TestScrollerBouncesAtTheEnds(t *testing.T) {
	run := func(fps float64, calm bool) (peak, dip, rest, secs float64) {
		s := &scroller{calm: calm}
		s.setMax(600)
		s.off = 590
		s.beginDrag()
		s.endDrag(-4000)
		dip = 600
		for i := 0; i < int(3*fps); i++ {
			moving := s.step(1 / fps)
			s.setMax(600) // as every layout does: it must not cut the bounce
			if s.off > peak {
				peak, dip = s.off, s.off
			}
			dip = math.Min(dip, s.off)
			if !moving {
				secs = float64(i) / fps
				break
			}
		}
		return peak, dip, s.off, secs
	}
	peak, dip, rest, secs := run(60, false)
	if peak < 620 || peak > 600+scrollOverscrollPx {
		t.Errorf("went to %.1f, want a visible stretch inside the band", peak)
	}
	if dip > 599 || dip < 585 {
		t.Errorf("came back to %.1f, want one small bounce below 600", dip)
	}
	if rest != 600 || secs > 0.8 || secs == 0 {
		t.Errorf("rest at %.1f after %.2f s", rest, secs)
	}
	if p30, _, _, _ := run(30, false); math.Abs(p30-peak) > 8 {
		t.Errorf("peak %.1f at 30 fps, %.1f at 60", p30, peak)
	}
	if peak, _, rest, _ := run(60, true); peak != 600 || rest != 600 {
		t.Errorf("reduced motion: peak %.1f, rest %.1f", peak, rest)
	}
}

// Letting go inside the band returns smoothly, a frame at a time, and a flick
// back towards the content scrolls instead of being held at the end.
func TestScrollerReleaseInsideTheBand(t *testing.T) {
	s := &scroller{}
	s.setMax(600)
	s.beginDrag()
	s.dragBy(120)
	start := s.off
	if start > -20 || start < -scrollOverscrollPx {
		t.Fatalf("stretched to %.1f", start)
	}
	s.endDrag(0)
	s.setMax(600)
	s.step(1.0 / 60)
	if s.off <= start || s.off > start/2 {
		t.Fatalf("one frame went from %.1f to %.1f", start, s.off)
	}
	for i := 0; i < 120 && s.step(1.0/60); i++ {
	}
	if s.off != 0 || s.moving() {
		t.Fatalf("rest at %.1f", s.off)
	}
	s.beginDrag()
	s.dragBy(120)
	s.endDrag(-1500)
	for i := 0; i < 600 && s.step(1.0/60); i++ {
		s.setMax(600)
	}
	if s.off < 200 {
		t.Fatalf("a flick out of the band stopped at %.1f", s.off)
	}
}

// A list that fits on the screen never leaves its place for longer than a pull.
func TestScrollerWithNothingToScroll(t *testing.T) {
	s := &scroller{}
	s.setMax(0)
	s.beginDrag()
	s.dragBy(-300)
	s.endDrag(-3000)
	for i := 0; i < 300 && s.step(1.0/60); i++ {
		s.setMax(0)
		if s.off < 0 || s.off > scrollOverscrollPx {
			t.Fatalf("offset %.1f", s.off)
		}
	}
	if s.off != 0 {
		t.Fatalf("rest at %.1f", s.off)
	}
}

func TestScrollerGlideAndShrinkingContent(t *testing.T) {
	s := &scroller{}
	s.setMax(400)
	s.glideBy(120)
	s.glideBy(60)
	for i := 0; i < 90 && s.step(1.0/60); i++ {
	}
	if math.Abs(s.off-180) > 0.5 {
		t.Fatalf("glide ended at %v, want 180", s.off)
	}
	s.setMax(100) // the list got shorter: offset must stay legal
	if s.off != 100 {
		t.Fatalf("offset %v exceeds new max", s.off)
	}
	s.setMax(-5)
	if s.max != 0 || s.off != 0 {
		t.Fatal("negative range not clamped")
	}
}

func TestAnimatorUsesMonotonicTimeNotFrames(t *testing.T) {
	var a animator
	v := 0.0
	done := false
	a.start("x", 0, 0, 1, 200*time.Millisecond, easeLinear, func(f float64) { v = f }, func() { done = true })
	a.step(100 * time.Millisecond)
	if math.Abs(v-0.5) > 1e-9 {
		t.Fatalf("v=%v at half time", v)
	}
	// Many tiny steps change nothing: only the clock matters.
	for i := 0; i < 50; i++ {
		a.step(100 * time.Millisecond)
	}
	if math.Abs(v-0.5) > 1e-9 || done {
		t.Fatal("progress depended on the number of frames")
	}
	if !a.step(150*time.Millisecond) && v != 0.75 {
		t.Fatalf("v=%v", v)
	}
	a.step(260 * time.Millisecond)
	if v != 1 || !done || a.active() {
		t.Fatalf("not finished: v=%v done=%v active=%v", v, done, a.active())
	}
}

func TestAnimatorInterruptReducedMotionAndFinish(t *testing.T) {
	var a animator
	v := 0.0
	a.start("k", 0, 0, 1, 200*time.Millisecond, easeLinear, func(f float64) { v = f }, nil)
	a.step(100 * time.Millisecond)
	// A new gesture retargets from the current visual value.
	a.start("k", 100*time.Millisecond, v, 0, 200*time.Millisecond, easeLinear, func(f float64) { v = f }, nil)
	if len(a.tweens) != 1 {
		t.Fatalf("tweens=%d after retarget", len(a.tweens))
	}
	a.step(200 * time.Millisecond)
	if math.Abs(v-0.25) > 1e-9 {
		t.Fatalf("retarget from %v: v=%v", 0.5, v)
	}
	a.finishAll()
	if v != 0 || a.active() {
		t.Fatalf("finishAll: v=%v", v)
	}
	a.reduced = true
	ran := false
	a.start("r", 0, 0, 1, 200*time.Millisecond, nil, func(f float64) { v = f }, func() { ran = true })
	if v != 1 || !ran || a.active() {
		t.Fatalf("reduced motion should jump: v=%v ran=%v", v, ran)
	}
}
