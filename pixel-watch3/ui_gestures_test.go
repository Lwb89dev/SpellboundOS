//go:build linux

package main

import (
	"fmt"
	"testing"
	"time"
)

type recSink struct {
	log      []string
	claimTo  gOwner
	longItem bool
}

func (r *recSink) add(s string, a ...any) { r.log = append(r.log, fmt.Sprintf(s, a...)) }
func (r *recSink) claim(g *gesture) gOwner {
	r.add("claim dx=%d dy=%d", g.dx(), g.dy())
	return r.claimTo
}
func (r *recSink) hasLongPress(g *gesture) bool { return r.longItem }
func (r *recSink) pressed(g *gesture, d bool)   { r.add("pressed=%v", d) }
func (r *recSink) tap(g *gesture)               { r.add("tap") }
func (r *recSink) longPress(g *gesture)         { r.add("long") }
func (r *recSink) dragStart(g *gesture)         { r.add("dragStart") }
func (r *recSink) dragMove(g *gesture)          { r.add("dragMove") }
func (r *recSink) dragEnd(g *gesture)           { r.add("dragEnd vy=%.0f", g.vy) }
func (r *recSink) cancelled(g *gesture)         { r.add("cancel") }

func (r *recSink) has(s string) int {
	n := 0
	for _, l := range r.log {
		if len(l) >= len(s) && l[:len(s)] == s {
			n++
		}
	}
	return n
}

func ms(n int) uiTime { return time.Duration(n) * time.Millisecond }

func TestGestureTapIsNotADragAndDragIsNotATap(t *testing.T) {
	s := &recSink{claimTo: ownScroll}
	a := newGestureArena(s, 10)
	// A jittery tap stays inside the slop.
	a.down(200, 200, ms(0), false, "btn")
	a.move(203, 198, ms(20))
	a.up(203, 198, ms(60))
	if s.has("tap") != 1 || s.has("dragStart") != 0 || s.has("claim") != 0 {
		t.Fatalf("tap: %v", s.log)
	}
	// A drag past the slop never taps.
	s.log = nil
	a.down(200, 300, ms(1000), false, "btn")
	for i := 1; i <= 8; i++ {
		a.move(200, 300-i*10, ms(1000+i*16))
	}
	a.up(200, 220, ms(1140))
	if s.has("tap") != 0 || s.has("claim") != 1 || s.has("dragStart") != 1 || s.has("dragEnd") != 1 {
		t.Fatalf("drag: %v", s.log)
	}
}

func TestGestureLongPressSuppressesTap(t *testing.T) {
	s := &recSink{longItem: true}
	a := newGestureArena(s, 10)
	a.down(200, 200, ms(0), false, "face")
	a.tick(ms(300))
	if s.has("long") != 0 {
		t.Fatal("long press fired early")
	}
	a.tick(ms(520))
	if s.has("long") != 1 {
		t.Fatalf("long press missing: %v", s.log)
	}
	a.up(200, 200, ms(700))
	if s.has("tap") != 0 {
		t.Fatalf("long press also produced a tap: %v", s.log)
	}
	// Without a long-press handler a slow press is still a tap (forgiving).
	s2 := &recSink{longItem: false}
	b := newGestureArena(s2, 10)
	b.down(100, 100, ms(0), false, "x")
	b.tick(ms(900))
	b.up(100, 100, ms(1000))
	if s2.has("tap") != 1 || s2.has("long") != 0 {
		t.Fatalf("slow tap: %v", s2.log)
	}
}

func TestGestureMovementAfterLongPressDoesNotStartDrag(t *testing.T) {
	s := &recSink{longItem: true, claimTo: ownScroll}
	a := newGestureArena(s, 10)
	a.down(200, 200, ms(0), false, "face")
	a.tick(ms(550))
	a.move(200, 260, ms(600))
	a.up(200, 260, ms(650))
	if s.has("dragStart") != 0 || s.has("tap") != 0 || s.has("long") != 1 {
		t.Fatalf("%v", s.log)
	}
}

func TestGestureOwnerClaimsOnceAndCancelOnNoOwner(t *testing.T) {
	s := &recSink{claimTo: ownSlider}
	a := newGestureArena(s, 10)
	a.down(100, 200, ms(0), false, "slider")
	a.move(120, 215, ms(16))
	a.move(160, 230, ms(32))
	a.up(160, 230, ms(48))
	if s.has("claim") != 1 {
		t.Fatalf("claim asked %d times: %v", s.has("claim"), s.log)
	}
	if s.has("dragMove") < 2 {
		t.Fatalf("slider owner missed moves: %v", s.log)
	}
	// Nobody wants it: the touch is cancelled and the release does nothing.
	s2 := &recSink{claimTo: ownNone}
	b := newGestureArena(s2, 10)
	b.down(100, 200, ms(0), false, "x")
	b.move(100, 260, ms(16))
	b.up(100, 260, ms(30))
	if s2.has("cancel") != 1 || s2.has("tap") != 0 || s2.has("dragEnd") != 0 {
		t.Fatalf("%v", s2.log)
	}
}

func TestGestureWakeTouchIsSwallowed(t *testing.T) {
	s := &recSink{claimTo: ownScroll, longItem: true}
	a := newGestureArena(s, 10)
	a.down(200, 200, ms(0), true, "danger")
	a.tick(ms(900))
	a.up(200, 200, ms(950))
	if len(s.log) != 0 {
		t.Fatalf("a touch that woke the screen reached the UI: %v", s.log)
	}
	a.down(200, 200, ms(2000), true, "danger")
	a.move(200, 300, ms(2020))
	a.up(200, 300, ms(2040))
	if len(s.log) != 0 {
		t.Fatalf("a waking drag reached the UI: %v", s.log)
	}
}

func TestGestureVelocityAndRest(t *testing.T) {
	s := &recSink{claimTo: ownScroll}
	a := newGestureArena(s, 10)
	a.down(200, 400, ms(0), false, "list")
	for i := 1; i <= 10; i++ {
		a.move(200, 400-i*20, ms(i*16)) // 1250 px/s upwards
	}
	g := a.cur
	if g.vy > -900 || g.vy < -1600 {
		t.Fatalf("velocity %.0f px/s, want about -1250", g.vy)
	}
	a.up(200, 200, ms(170))
	// A finger that rested before lifting releases with no velocity.
	s2 := &recSink{claimTo: ownScroll}
	b := newGestureArena(s2, 10)
	b.down(200, 400, ms(0), false, "list")
	for i := 1; i <= 5; i++ {
		b.move(200, 400-i*20, ms(i*16))
	}
	b.up(200, 300, ms(600))
	if s2.has("dragEnd vy=0") != 1 {
		t.Fatalf("rested release kept velocity: %v", s2.log)
	}
}

func TestGestureLostTouchIsCancelled(t *testing.T) {
	s := &recSink{claimTo: ownScroll}
	a := newGestureArena(s, 10)
	a.down(200, 200, ms(0), false, "x")
	a.move(200, 260, ms(20))
	a.down(100, 100, ms(40), false, "y") // new down with no up in between
	if s.has("cancel") != 1 {
		t.Fatalf("lost touch not cancelled: %v", s.log)
	}
	a.cancel()
	a.cancel() // idempotent
	a.up(0, 0, ms(60))
}
