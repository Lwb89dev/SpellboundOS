//go:build linux

package main

import (
	"fmt"
	"testing"
	"time"
)

// pointer sends one raw touch event stamped with the fixture clock.
func (f *uiFix) pointer(kind WatchInputKind, x, y int) {
	f.t.Helper()
	f.ui.OnInput(WatchInputEvent{Kind: kind, X: int32(x), Y: int32(y), Mono: f.now, Device: "touch"})
}

// dragSlow moves a finger from x0 to x1 over steps*16 ms and lifts it.
func (f *uiFix) dragSlow(x0, x1, y, steps int) {
	f.t.Helper()
	f.pointer(InputTouchDown, x0, y)
	for i := 1; i <= steps; i++ {
		f.advance(16 * time.Millisecond)
		f.pointer(InputTouchMove, x0+(x1-x0)*i/steps, y)
	}
	f.pointer(InputTouchUp, x1, y)
}

// frames steps the UI clock forward by d in 16 ms frames.
func (f *uiFix) frames(d time.Duration) {
	f.t.Helper()
	for end := f.now + d; f.now < end; {
		f.advance(16 * time.Millisecond)
		f.ui.mu.Lock()
		f.ui.stepFrameLocked(f.now)
		f.ui.mu.Unlock()
	}
}

func (f *uiFix) pagerState() (page int, off float64) {
	f.ui.mu.Lock()
	defer f.ui.mu.Unlock()
	return f.ui.navS.page, f.ui.navS.pageOff
}

// ringShift is how far the page that was under the finger moved on screen
// when the pager stepped from (pBefore, offBefore) to (pAfter, offAfter): zero
// when the content stayed where it was. A step is one page forward or back on
// the ring of n pages.
func ringShift(n, size, pBefore, pAfter int, offBefore, offAfter float64) float64 {
	step := ((pAfter-pBefore)%n + n) % n
	if step > n/2 {
		step -= n
	}
	return (offAfter - offBefore) - float64(step*size)
}

// What is on screen before the finger lifts must still be on screen right after
// it, and from there the page glides to rest without ever going backwards.
func TestPagerReleaseKeepsWhatIsOnScreenWhereItIs(t *testing.T) {
	for _, size := range uiTestSizes {
		for _, tc := range []struct {
			name      string
			start, x0 int
			x1        int
			wantPage  func(n int) int
		}{
			{"next", 0, 400, 150, func(n int) int { return 1 }},
			{"previous", 1, 60, 330, func(n int) int { return 0 }},
			{"forward from the last page", -1, 400, 150, func(n int) int { return 0 }},
			{"back from the first page", 0, 60, 330, func(n int) int { return n - 1 }},
		} {
			t.Run(fmt.Sprint(size, "/", tc.name), func(t *testing.T) {
				fx := newUIFixture(t, size)
				fx.ui.manual = true // animations move only when the test steps a frame
				n := fx.snap().Pages
				start := tc.start
				if start < 0 {
					start = n - 1
				}
				fx.ui.mu.Lock()
				fx.ui.navS.page = start
				fx.ui.mu.Unlock()
				x0, x1 := tc.x0*size/456, tc.x1*size/456
				fx.pointer(InputTouchDown, x0, size/2)
				for i := 1; i <= 12; i++ {
					fx.advance(16 * time.Millisecond)
					fx.pointer(InputTouchMove, x0+(x1-x0)*i/12, size/2)
				}
				pBefore, offBefore := fx.pagerState()
				fx.pointer(InputTouchUp, x1, size/2)
				pAfter, offAfter := fx.pagerState()
				if pAfter != tc.wantPage(n) {
					t.Fatalf("page %d -> %d, want %d (of %d)", pBefore, pAfter, tc.wantPage(n), n)
				}
				if d := ringShift(n, size, pBefore, pAfter, offBefore, offAfter); d > 1 || d < -1 {
					t.Fatalf("the content jumped by %.0f px on release: page %d off %.0f -> page %d off %.0f", d, pBefore, offBefore, pAfter, offAfter)
				}
				// The glide to rest never reverses and never overshoots.
				prev := offAfter
				for i := 0; i < 40; i++ {
					fx.frames(16 * time.Millisecond)
					_, off := fx.pagerState()
					if (prev > 0 && off > prev+0.5) || (prev < 0 && off < prev-0.5) || (prev > 0 && off < -0.5) || (prev < 0 && off > 0.5) {
						t.Fatalf("frame %d: offset went %.1f -> %.1f", i, prev, off)
					}
					prev = off
				}
				if _, off := fx.pagerState(); off != 0 {
					t.Fatalf("pager did not come to rest: offset %.1f", off)
				}
			})
		}
	}
}

// Both layers are drawn while the finger moves across the seam of the ring.
func TestPagerShowsTheFirstPageBesideTheLastOne(t *testing.T) {
	fx := newUIFixture(t, 456)
	fx.ui.manual = true
	n := fx.snap().Pages
	fx.ui.mu.Lock()
	fx.ui.navS.page = n - 1
	fx.ui.mu.Unlock()
	fx.pointer(InputTouchDown, 400, 228)
	for i := 1; i <= 6; i++ {
		fx.advance(16 * time.Millisecond)
		fx.pointer(InputTouchMove, 400-30*i, 228)
	}
	fx.ui.mu.Lock()
	fx.ui.layoutLocked()
	var names []string
	var next *uiScene
	for _, l := range fx.ui.layers {
		names = append(names, l.name)
		if l.name == "page-next" {
			next = l.sc
		}
	}
	face := fx.ui.pageScene(fx.ui.newCtxLocked(), 0)
	fx.ui.mu.Unlock()
	if next == nil || next.id != face.id {
		t.Fatalf("beside the last page the first one should follow; layers %v", names)
	}
}
