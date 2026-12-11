//go:build linux

package main

import "math"

// Scroll physics for lists: finger-following drag, inertial fling with bounded
// deceleration, a restrained rubber band at the ends, and an eased glide for
// the crown. All values are in pixels; dt is seconds from the monotonic clock.

const (
	scrollFriction     = 3.4  // 1/s, exponential decay of fling velocity
	scrollStopSpeed    = 14.0 // px/s below which a fling ends
	scrollMaxFling     = 4200 // px/s cap
	scrollOverscrollPx = 28.0 // furthest the rubber band may stretch
	scrollSpringRate   = 16.0 // 1/s, return from overscroll
	scrollGlideRate    = 20.0 // 1/s, crown glide
)

type scroller struct {
	off      float64 // current offset, 0 = top
	vel      float64 // px/s of the content (positive = content moves up = off grows)
	max      float64 // largest valid offset
	dragging bool
	gliding  bool
	target   float64
}

// setMax updates the scroll range (content or viewport changed) and keeps the
// offset legal.
func (s *scroller) setMax(max float64) {
	if max < 0 {
		max = 0
	}
	s.max = max
	if !s.dragging {
		s.off = clampF(s.off, 0, s.max)
		if s.gliding {
			s.target = clampF(s.target, 0, s.max)
		}
	}
}

func clampF(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// beginDrag stops inertia and glide: the content is under the finger again.
func (s *scroller) beginDrag() {
	s.dragging, s.gliding, s.vel = true, false, 0
}

// dragBy moves the content with the finger. dy is the finger's vertical travel
// in pixels (positive = finger moved down, content follows down, offset
// shrinks). The part of the movement inside the range follows the finger
// exactly; the part beyond an end stretches the rubber band with growing
// resistance, and pulling back out of the band is free.
func (s *scroller) dragBy(dy float64) {
	delta := -dy
	resist := func(over float64) float64 { return math.Max(0, 1-over/scrollOverscrollPx) * 0.5 }
	switch {
	case s.off < 0: // stretched at the top
		if delta > 0 {
			room := -s.off
			if delta <= room {
				s.off += delta
				return
			}
			s.off = 0
			delta -= room
		} else {
			s.off = math.Max(-scrollOverscrollPx, s.off+delta*resist(-s.off))
			return
		}
	case s.off > s.max: // stretched at the bottom
		if delta < 0 {
			room := s.off - s.max
			if -delta <= room {
				s.off += delta
				return
			}
			s.off = s.max
			delta += room
		} else {
			s.off = math.Min(s.max+scrollOverscrollPx, s.off+delta*resist(s.off-s.max))
			return
		}
	}
	// In range (possibly after leaving a band).
	next := s.off + delta
	switch {
	case next < 0:
		s.off = math.Max(-scrollOverscrollPx, next*resist(0))
	case next > s.max:
		s.off = math.Min(s.max+scrollOverscrollPx, s.max+(next-s.max)*resist(0))
	default:
		s.off = next
	}
}

// endDrag releases the finger with the given vertical velocity (px/s, finger
// direction: positive = moving down).
func (s *scroller) endDrag(fingerVy float64) {
	s.dragging = false
	s.vel = clampF(-fingerVy, -scrollMaxFling, scrollMaxFling)
	if s.off < 0 || s.off > s.max {
		s.vel = 0
	}
}

// glideBy scrolls by delta pixels with an eased approach (crown, keys).
func (s *scroller) glideBy(delta float64) {
	if !s.gliding {
		s.target = s.off
	}
	s.target = clampF(s.target+delta, 0, s.max)
	s.gliding = true
	s.vel = 0
}

// step advances inertia, glide and spring-back by dt seconds; it returns true
// while the scroller is still moving.
func (s *scroller) step(dt float64) bool {
	if s.dragging || dt <= 0 {
		return false
	}
	moving := false
	switch {
	case s.gliding:
		k := 1 - math.Exp(-scrollGlideRate*dt)
		s.off += (s.target - s.off) * k
		if math.Abs(s.target-s.off) < 0.4 {
			s.off, s.gliding = s.target, false
		} else {
			moving = true
		}
	case s.off < 0 || s.off > s.max:
		goal := clampF(s.off, 0, s.max)
		k := 1 - math.Exp(-scrollSpringRate*dt)
		s.off += (goal - s.off) * k
		s.vel = 0
		if math.Abs(goal-s.off) < 0.3 {
			s.off = goal
		} else {
			moving = true
		}
	case math.Abs(s.vel) > scrollStopSpeed:
		s.off += s.vel * dt
		s.vel *= math.Exp(-scrollFriction * dt)
		if s.off < 0 || s.off > s.max {
			// Hit an end: stop the fling there, no bounce carried by velocity.
			s.off = clampF(s.off, 0, s.max)
			s.vel = 0
		} else {
			moving = true
		}
	default:
		s.vel = 0
	}
	return moving
}

// moving reports whether step still has work to do.
func (s *scroller) moving() bool {
	return !s.dragging && (s.gliding || math.Abs(s.vel) > scrollStopSpeed || s.off < 0 || s.off > s.max)
}

// frac is the scroll position in [0,1] for indicators.
func (s *scroller) frac() float64 {
	if s.max <= 0 {
		return 0
	}
	return clampF(s.off/s.max, 0, 1)
}
