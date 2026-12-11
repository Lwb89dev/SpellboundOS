//go:build linux

package main

import (
	"context"
	"testing"
	"time"
)

// uiFix is a complete shell on a memory display with fake power sysfs, driven
// through the real input manager and gesture arena.
type uiFix struct {
	t    *testing.T
	rt   *osRuntime
	ui   *WatchUIShell
	size int
	now  uiTime
	dir  string
}

func newUIFixture(t *testing.T, size int) *uiFix {
	t.Helper()
	psDir, blDir := makeFakeSysfsPower(t, "64", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	dir := t.TempDir()
	rt.store = newStateStore(dir, "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = &DisplayManager{backend: newMemoryDisplayBackend(size, size, 32), canvas: newCanvas(size, size), logs: rt.logs}
	rt.haptics = newHapticsManager("/nonexistent/vib", t.TempDir(), t.TempDir(), true, rt.logs)
	rt.input = newInputManager(t.TempDir(), t.TempDir(), rt.power, rt.logs)
	rt.outbox = newActionOutbox(rt)
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()
	fx := &uiFix{t: t, rt: rt, ui: rt.ui, size: size, now: time.Second, dir: dir}
	rt.ui.clock = func() uiTime { return fx.now }
	fixed := time.Date(2026, 12, 11, 10, 9, 0, 0, time.UTC)
	rt.ui.now = func() time.Time { return fixed }
	return fx
}

func (f *uiFix) advance(d time.Duration) { f.now += d }

func (f *uiFix) snap() UIShellSnapshot { return f.ui.Snapshot() }

func (f *uiFix) tap(x, y int) {
	f.t.Helper()
	f.rt.input.Emit(WatchInputEvent{Kind: InputTap, X: int32(x), Y: int32(y), Device: "touch"})
}

func (f *uiFix) swipe(dir string) {
	f.t.Helper()
	f.rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: dir, Device: "touch"})
}

func (f *uiFix) button(name string, long bool) {
	f.t.Helper()
	f.rt.input.Emit(WatchInputEvent{Kind: InputButton, Button: name, LongPress: long, Device: "keys"})
}

// drag injects a real pointer lifecycle from (x0,y0) to (x1,y1) in steps.
func (f *uiFix) drag(x0, y0, x1, y1 int, over time.Duration) {
	f.t.Helper()
	const steps = 8
	t0 := monoNow()
	emit := func(k WatchInputKind, x, y int, at time.Duration) {
		f.rt.input.Emit(WatchInputEvent{Kind: k, X: int32(x), Y: int32(y), Device: "touch", Mono: t0 + at})
	}
	emit(InputTouchDown, x0, y0, 0)
	for i := 1; i <= steps; i++ {
		emit(InputTouchMove, x0+(x1-x0)*i/steps, y0+(y1-y0)*i/steps, over*time.Duration(i)/steps)
	}
	emit(InputTouchUp, x1, y1, over+time.Millisecond)
}

// find returns the on-screen centre of an item by id, searching top layer first.
func (f *uiFix) find(id string) (x, y int, ok bool) {
	f.ui.mu.Lock()
	defer f.ui.mu.Unlock()
	f.ui.refreshDataLocked()
	f.ui.layoutLocked()
	for i := len(f.ui.layers) - 1; i >= 0; i-- {
		l := f.ui.layers[i]
		for _, it := range l.sc.items {
			if it.id != id {
				continue
			}
			if !it.fixed && !l.sc.vp.Empty() && !l.sc.vp.Contains(it.r.CX(), it.r.CY()) {
				continue // scrolled out of the viewport: not touchable
			}
			return it.r.CX() + l.ox, it.r.CY() + l.oy, true
		}
	}
	return 0, 0, false
}

func (f *uiFix) item(id string) *uiItem {
	f.ui.mu.Lock()
	defer f.ui.mu.Unlock()
	f.ui.refreshDataLocked()
	f.ui.layoutLocked()
	for i := len(f.ui.layers) - 1; i >= 0; i-- {
		for _, it := range f.ui.layers[i].sc.items {
			if it.id == id {
				c := *it
				return &c
			}
		}
	}
	return nil
}

// scrollToItem drags the foremost list up until the item can be touched.
func (f *uiFix) scrollToItem(id string) {
	f.t.Helper()
	for i := 0; i < 14; i++ {
		if _, _, ok := f.find(id); ok {
			return
		}
		f.drag(f.size/2, f.size*3/4, f.size/2, f.size/4, 120*time.Millisecond)
	}
	f.t.Fatalf("could not scroll %q into view", id)
}

func (f *uiFix) tapItem(id string) {
	f.t.Helper()
	if _, _, ok := f.find(id); !ok {
		f.scrollToItem(id)
	}
	x, y, ok := f.find(id)
	if !ok {
		f.t.Fatalf("item %q not on screen (layers: %s)", id, f.ui.describeLayers())
	}
	f.tap(x, y)
}

func (f *uiFix) open(name string) {
	f.t.Helper()
	if err := f.ui.SetNavigation(name); err != nil {
		f.t.Fatal(err)
	}
}
