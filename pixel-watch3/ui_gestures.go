//go:build linux

package main

import (
	"math"
	"time"
)

// Gesture arena. A touch is owned by exactly one handler, chosen once: while the
// finger stays inside the slop radius the touch is "pending" and can still
// become a tap or a long press; the first movement beyond the slop asks the
// sink who claims it (scrolling, a slider, the shade, a page swipe ...) and from
// then on only that owner sees the movement. A tap and a drag are exclusive, a
// long press suppresses the tap, and a drag never produces a tap on release.
//
// All timing uses the monotonic clock carried by the events.

type gOwner uint8

const (
	ownNone    gOwner = iota // undecided: may still become a tap or long press
	ownScroll                // vertical scroll of the current list
	ownPage                  // horizontal page swipe (tiles, back)
	ownSlider                // a slider thumb or track
	ownShade                 // pulling the Quick Settings shade
	ownNotif                 // pulling the notification centre
	ownDismiss               // horizontal swipe on a dismissable card
	ownApp                   // an installed app follows the finger
	ownIgnore                // swallowed: woke the screen, touch lock, modal
)

const (
	gestureSlopDP     = 10 // dp of travel before a touch becomes a drag
	gestureLongPress  = 500 * time.Millisecond
	gestureRestWindow = 90 * time.Millisecond // a finger that rested this long releases with zero velocity
)

type gesture struct {
	id        uint64
	x0, y0    int
	x, y      int
	t0, t     uiTime
	vx, vy    float64 // px/s, smoothed
	owner     gOwner
	target    string // id of the item under the finger at touch-down
	long      bool   // a long press has fired
	woke      bool   // this touch woke the display
	startOff  float64
	lastMoveT uiTime
}

// dx and dy are the travel since touch-down.
func (g *gesture) dx() int { return g.x - g.x0 }
func (g *gesture) dy() int { return g.y - g.y0 }

// gestureSink receives the arbitrated events.
type gestureSink interface {
	// claim picks the owner once the slop is exceeded; ownNone cancels the touch.
	claim(g *gesture) gOwner
	// hasLongPress says whether the item under the finger reacts to a long press.
	hasLongPress(g *gesture) bool
	pressed(g *gesture, down bool)
	tap(g *gesture)
	longPress(g *gesture)
	dragStart(g *gesture)
	dragMove(g *gesture)
	dragEnd(g *gesture)
	cancelled(g *gesture)
}

type gestureArena struct {
	sink   gestureSink
	slop   int
	cur    *gesture
	nextID uint64
}

func newGestureArena(sink gestureSink, slop int) *gestureArena {
	return &gestureArena{sink: sink, slop: max(4, slop)}
}

func (a *gestureArena) active() bool { return a.cur != nil }

// pending reports whether a touch is down and still undecided (a long press
// timer is worth running).
func (a *gestureArena) pending() bool {
	return a.cur != nil && a.cur.owner == ownNone && !a.cur.long
}

func (a *gestureArena) down(x, y int, t uiTime, woke bool, target string) {
	if a.cur != nil {
		a.cancel() // a second touch-down without an up: treat the old one as lost
	}
	a.nextID++
	g := &gesture{id: a.nextID, x0: x, y0: y, x: x, y: y, t0: t, t: t, lastMoveT: t, target: target, woke: woke}
	a.cur = g
	if woke {
		g.owner = ownIgnore
		return
	}
	a.sink.pressed(g, true)
}

func (a *gestureArena) move(x, y int, t uiTime) {
	g := a.cur
	if g == nil {
		return
	}
	if dt := (t - g.t).Seconds(); dt > 0 && (x != g.x || y != g.y) {
		ivx, ivy := float64(x-g.x)/dt, float64(y-g.y)/dt
		const k = 0.55
		g.vx, g.vy = k*ivx+(1-k)*g.vx, k*ivy+(1-k)*g.vy
		g.lastMoveT = t
	}
	g.x, g.y, g.t = x, y, t
	switch g.owner {
	case ownIgnore:
		return
	case ownNone:
		if g.long {
			return // held: the long press already fired, movement does not start a drag
		}
		dx, dy := float64(g.dx()), float64(g.dy())
		if math.Hypot(dx, dy) <= float64(a.slop) {
			a.checkLong(t)
			return
		}
		a.sink.pressed(g, false)
		g.owner = a.sink.claim(g)
		if g.owner == ownNone {
			a.cur = nil
			a.sink.cancelled(g)
			return
		}
		a.sink.dragStart(g)
		a.sink.dragMove(g)
	default:
		a.sink.dragMove(g)
	}
}

// checkLong fires the long press if the finger has stayed put long enough.
func (a *gestureArena) checkLong(t uiTime) {
	g := a.cur
	if g == nil || g.owner != ownNone || g.long || !a.sink.hasLongPress(g) {
		return
	}
	if t-g.t0 >= gestureLongPress {
		g.long = true
		a.sink.pressed(g, false)
		a.sink.longPress(g)
	}
}

// tick lets a held finger fire its long press without further movement.
func (a *gestureArena) tick(t uiTime) {
	if a.cur != nil {
		a.checkLong(t)
	}
}

func (a *gestureArena) up(x, y int, t uiTime) {
	g := a.cur
	if g == nil {
		return
	}
	a.cur = nil
	g.x, g.y = x, y
	if t-g.lastMoveT >= gestureRestWindow {
		g.vx, g.vy = 0, 0
	}
	g.t = t
	switch g.owner {
	case ownIgnore:
		return
	case ownNone:
		a.sink.pressed(g, false)
		if g.long {
			return
		}
		a.sink.tap(g)
	default:
		a.sink.dragEnd(g)
	}
}

// cancel abandons the touch (screen off, overlay change, lost input).
func (a *gestureArena) cancel() {
	g := a.cur
	if g == nil {
		return
	}
	a.cur = nil
	if g.owner == ownIgnore {
		return
	}
	a.sink.pressed(g, false)
	a.sink.cancelled(g)
}
