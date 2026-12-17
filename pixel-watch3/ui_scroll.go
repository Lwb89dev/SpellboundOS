//go:build linux

package main

import "math"

// Scroll physics for lists: finger-following drag, inertial fling with bounded
// deceleration, a rubber band at the ends that springs back with one small
// bounce, and an eased glide for the crown. All values are in pixels; dt is
// seconds from the monotonic clock.

const (
	scrollFriction     = 3.4  // 1/s, exponential decay of fling velocity
	scrollStopSpeed    = 14.0 // px/s below which a fling ends
	scrollMaxFling     = 4200 // px/s cap
	scrollOverscrollPx = 64.0 // furthest the rubber band may stretch
	scrollGlideRate    = 20.0 // 1/s, crown glide

	// The spring at the ends, in closed form: the same curve at any frame rate.
	scrollSpringRate  = 17.0 // 1/s, undamped angular frequency
	scrollSpringDamp  = 0.62 // damping ratio: below 1 it passes the end once, visibly
	scrollImpactSpeed = 1500 // px/s a fling may carry into the band (about 46 px)
)

type scroller struct {
	off      float64 // current offset, 0 = top
	vel      float64 // px/s of the content (positive = content moves up = off grows)
	max      float64 // largest valid offset
	dragging bool
	gliding  bool
	target   float64
	spring   int8 // the end the content is springing to: -1 top, 1 bottom, 0 none
	calm     bool // reduced motion: no bounce at the ends
}

// end is the offset the spring pulls to.
func (s *scroller) end() float64 {
	if s.spring > 0 {
		return s.max
	}
	return 0
}

// setMax updates the scroll range (content or viewport changed) and keeps the
// offset legal. It runs at every layout, so an offset the spring is bringing
// back is left to the spring.
func (s *scroller) setMax(max float64) {
	if max < 0 {
		max = 0
	}
	s.max = max
	if !s.dragging && s.spring == 0 && !s.returning() {
		s.off = clampF(s.off, 0, s.max)
		if s.gliding {
			s.target = clampF(s.target, 0, s.max)
		}
	}
}

func clampF(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// beginDrag stops inertia and glide: the content is under the finger again.
func (s *scroller) beginDrag() {
	s.dragging, s.gliding, s.vel, s.spring = true, false, 0, 0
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
	if s.stretch() == 0 || s.returning() {
		return
	}
	// Let go inside the band: the spring takes it home from a standstill.
	s.vel, s.spring = 0, 1
	if s.off < 0 {
		s.spring = -1
	}
}

// returning reports a flick from inside the band back towards the content: it
// is an ordinary fling, the spring would only hold it at the end.
func (s *scroller) returning() bool {
	return (s.off < 0 && s.vel > scrollStopSpeed) || (s.off > s.max && s.vel < -scrollStopSpeed)
}

// glideBy scrolls by delta pixels with an eased approach (crown, keys).
func (s *scroller) glideBy(delta float64) {
	if !s.gliding {
		s.target = s.off
	}
	s.target = clampF(s.target+delta, 0, s.max)
	s.gliding = true
	s.vel, s.spring = 0, 0
}

// springStep moves x (distance from the end) and v along a damped oscillation.
func springStep(x, v, damp, dt float64) (float64, float64) {
	const w = scrollSpringRate
	if damp >= 1 { // critically damped: straight back, never past the end
		k := math.Exp(-w * dt)
		return (x + (v+w*x)*dt) * k, (v - w*(v+w*x)*dt) * k
	}
	wd := w * math.Sqrt(1-damp*damp)
	sin, cos := math.Sincos(wd * dt)
	k := math.Exp(-damp * w * dt)
	return k * (x*cos + (v+damp*w*x)/wd*sin), k * (v*cos - (w*w*x+damp*w*v)/wd*sin)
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
	case s.spring != 0:
		goal, damp := s.end(), scrollSpringDamp
		if s.calm {
			damp, s.vel = 1, 0
		}
		x, v := springStep(s.off-goal, s.vel, damp, dt)
		x = clampF(x, -scrollOverscrollPx, scrollOverscrollPx)
		if s.max < scrollOverscrollPx { // a short list does not bounce off its other end
			if s.spring < 0 {
				x = math.Min(x, s.max)
			} else {
				x = math.Max(x, -s.max)
			}
		}
		if math.Abs(x) < 0.4 && math.Abs(v) < scrollStopSpeed {
			s.off, s.vel, s.spring = goal, 0, 0
		} else {
			s.off, s.vel = goal+x, v
			moving = true
		}
	case math.Abs(s.vel) > scrollStopSpeed:
		s.off += s.vel * dt
		s.vel *= math.Exp(-scrollFriction * dt)
		moving = true
		if s.stretch() == 0 || s.returning() {
			break
		}
		outward := (s.off < 0) == (s.vel < 0)
		s.spring = 1
		if s.off < 0 {
			s.spring = -1
		}
		if outward {
			// Hit an end: what is left of the speed goes into the band, which
			// gives and springs back. With reduced motion it just stops there.
			s.off = clampF(s.off, 0, s.max)
			s.vel = clampF(s.vel, -scrollImpactSpeed, scrollImpactSpeed)
			if s.calm {
				s.vel, s.spring, moving = 0, 0, false
			}
		}
	default:
		s.vel = 0
	}
	return moving
}

// moving reports whether step still has work to do.
func (s *scroller) moving() bool {
	return !s.dragging && (s.gliding || s.spring != 0 || math.Abs(s.vel) > scrollStopSpeed)
}

// stretch is how far the content is pulled past an end: negative past the top,
// positive past the bottom, 0 inside the range.
func (s *scroller) stretch() float64 { return s.off - clampF(s.off, 0, s.max) }

// frac is the scroll position in [0,1] for indicators.
func (s *scroller) frac() float64 {
	if s.max <= 0 {
		return 0
	}
	return clampF(s.off/s.max, 0, 1)
}
