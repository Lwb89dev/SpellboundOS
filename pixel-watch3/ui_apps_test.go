//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fiatjaf.com/nostr"

	"dev.spellboundfit/watch/watchapps"
)

const probeID = "org.example.probe"

// probeBundle signs the sandbox's test module, whose first tap's x picks what it does.
func probeBundle(t *testing.T, key nostr.SecretKey, version string) []byte {
	t.Helper()
	raw, err := os.ReadFile("watchapps/testdata/probe.wasm")
	if err != nil {
		t.Fatal(err)
	}
	app, err := watchapps.Pack(raw, []byte(`{"id":"`+probeID+`","name":"Probe","names":{"it":"Sonda"},"version":"`+version+`","api":1,"permissions":["vibrate","steps"],"license":"MIT"}`))
	if err != nil {
		t.Fatal(err)
	}
	_, _, asset, err := watchapps.Events(app, watchapps.Listing{Summary: "x", Description: "x", Repository: "https://example.org/x", URLs: []string{"https://example.org/x.wasm"}}, key.Public(), 1_800_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := asset.Sign(key); err != nil {
		t.Fatal(err)
	}
	return watchapps.EncodeBundle(asset, app)
}

func (f *uiFix) wait(what string, ok func() bool) {
	f.t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		f.ui.mu.Lock()
		done := ok()
		f.ui.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(end) {
			f.t.Fatalf("timed out: %s (screen %q)", what, f.snap().Route)
		}
	}
}

var later atomic.Int64 // pushes the clock of openProbe forward

func openProbe(t *testing.T) *uiFix {
	t.Helper()
	fx := newUIFixture(t, 408)
	start := time.Now() // the app's goroutine reads the clock too, so no plain field
	later.Store(0)
	fx.ui.clock = func() uiTime { return time.Second + time.Since(start) + uiTime(later.Load()) }
	if _, err := fx.ui.installApp(probeBundle(t, nostr.Generate(), "1.0.0")); err != nil {
		t.Fatal(err)
	}
	fx.ui.with(func() { fx.ui.pushLocked(routeUserApp+probeID, false) })
	fx.wait("first frame", func() bool { return fx.ui.app != nil && fx.ui.app.app != nil && fx.ui.app.app.Frame() != nil })
	return fx
}

// stored reads a number the probe saved when it closed.
func (f *uiFix) stored(key string) int {
	f.t.Helper()
	reg, err := f.rt.apps.registry()
	if err != nil {
		f.t.Fatal(err)
	}
	_, kv, err := reg.Load(probeID)
	if err != nil {
		f.t.Fatal(err)
	}
	v, ok := kv.Get(key)
	if !ok || len(v) != 4 {
		return -999
	}
	return int(int32(binary.LittleEndian.Uint32(v)))
}

func (f *uiFix) leaveApp() {
	f.t.Helper()
	f.ui.mu.Lock()
	r := f.ui.app
	f.ui.mu.Unlock()
	f.ui.with(f.ui.goHomeLocked)
	select {
	case <-r.gone:
	case <-time.After(5 * time.Second):
		f.t.Fatal("the app did not close")
	}
}

func TestInstalledAppOpensFromTheLauncher(t *testing.T) {
	fx := newUIFixture(t, 456)
	if _, err := fx.ui.installApp(probeBundle(t, nostr.Generate(), "1.0.0")); err != nil {
		t.Fatal(err)
	}
	fx.ui.with(func() { fx.ui.pushLocked(routeLauncher, false); fx.ui.touchRecent("x-" + probeID) }) // first in the list
	x, y, ok := fx.find("app-x-" + probeID)
	if !ok {
		t.Fatal("not in the launcher")
	}
	fx.tap(x, y)
	fx.wait("frame", func() bool { return fx.ui.app != nil && fx.ui.app.app != nil && fx.ui.app.app.Frame() != nil })
	if r := fx.snap().Route; r != routeUserApp+probeID {
		t.Fatalf("route %q", r)
	}
	if err := fx.ui.Render(); err != nil {
		t.Fatal(err)
	}
}

func TestAppGetsTouchesInItsOwnUnits(t *testing.T) {
	fx := openProbe(t)
	fx.tap(204, 306) // three quarters down on a 408 px panel
	fx.leaveApp()
	if a, b := fx.stored("tap_x"), fx.stored("tap_y"); a != 228 || b != 342 {
		t.Fatalf("tap at %d,%d", a, b)
	}
}

func TestAppDragsButSwipeRightGoesBack(t *testing.T) {
	fx := openProbe(t)
	fx.drag(200, 300, 200, 200, 120*time.Millisecond)
	if fx.snap().Route == "" {
		t.Fatal("a vertical drag left the app")
	}
	fx.swipe("right")
	fx.wait("back", func() bool {
		fx.now += 50 * time.Millisecond
		fx.ui.stepFrameLocked(fx.now)
		return fx.ui.topRouteLocked() == ""
	})
	fx.ui.with(func() {})
	fx.ui.mu.Lock()
	r := fx.ui.app
	fx.ui.mu.Unlock()
	<-r.gone
	if k := fx.stored("kind"); k != watchapps.EvPause {
		t.Fatalf("last event %d", k)
	}
}

func TestAppRestsInTheDark(t *testing.T) {
	fx := openProbe(t)
	fx.ui.mu.Lock()
	fx.ui.screenWentOffLocked()
	paused := fx.ui.app.paused
	fx.ui.app.lit = math.MaxInt64
	lit := fx.ui.appLitLocked()
	fx.ui.mu.Unlock()
	if !paused || lit {
		t.Fatalf("paused=%v lit=%v", paused, lit)
	}
	fx.ui.with(func() { fx.ui.appDark = false })
	fx.ui.mu.Lock()
	defer fx.ui.mu.Unlock()
	if fx.ui.app.paused || !fx.ui.appLitLocked() {
		t.Fatal("did not wake up")
	}
	later.Store(int64(appLitMax))
	if fx.ui.appLitLocked() {
		t.Fatal("an app keeps the screen on for ever")
	}
}

// The touch that lights the screen reaches the app before the loop sees the light.
func TestAppWakesBeforeTheTouchThatLitTheScreen(t *testing.T) {
	fx := openProbe(t)
	fx.ui.mu.Lock()
	fx.ui.screenWentOffLocked()
	fx.ui.sendAppLocked(watchapps.EvTap, 33, 44)
	paused, dark := fx.ui.app.paused, fx.ui.appDark
	fx.ui.mu.Unlock()
	if paused || dark {
		t.Fatalf("paused=%v dark=%v", paused, dark)
	}
	fx.leaveApp()
	if a, b := fx.stored("tap_x"), fx.stored("tap_y"); a != 33 || b != 44 {
		t.Fatalf("tap at %d,%d", a, b)
	}
}

func TestAppThatExitsOrCrashes(t *testing.T) {
	fx := openProbe(t)
	fx.ui.with(func() { fx.ui.sendAppLocked(watchapps.EvTap, 7, 0) })
	fx.wait("exit", func() bool { return fx.ui.topRouteLocked() == "" })

	fx = openProbe(t)
	fx.ui.with(func() { fx.ui.sendAppLocked(watchapps.EvTap, 9, 0) })
	fx.wait("crash", func() bool { return fx.ui.app.err != nil })
	if fx.snap().Route == "" {
		t.Fatal("the reason was not shown")
	}
	if err := fx.ui.Render(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fx.find("back"); !ok {
		t.Fatal("no way back")
	}
	// Open it again: it starts from scratch.
	fx.leaveApp()
	fx.ui.with(func() { fx.ui.pushLocked(routeUserApp+probeID, false) })
	fx.wait("second start", func() bool { return fx.ui.app.app != nil && fx.ui.app.err == nil && fx.ui.app.app.Frame() != nil })
}

func TestRemoveApp(t *testing.T) {
	fx := openProbe(t)
	fx.ui.removeApp(probeID)
	if r := fx.snap().Route; r != "" {
		t.Fatalf("still on %q", r)
	}
	dir, _ := fx.rt.store.StateDir()
	if _, err := os.Stat(filepath.Join(dir, "apps", probeID)); !os.IsNotExist(err) {
		t.Fatalf("files left: %v", err)
	}
}

func TestAppArrivesInChunks(t *testing.T) {
	fx := newUIFixture(t, 456)
	b := &osWatchBridge{rt: fx.rt}
	key := nostr.Generate()
	send := func(bundle []byte) error {
		total := (len(bundle) + maxChunkDataLen - 1) / maxChunkDataLen
		for i := 0; i < total; i++ {
			p := binary.LittleEndian.AppendUint16(nil, 7)
			p = append(p, chunkKindApp)
			p = binary.LittleEndian.AppendUint16(p, uint16(i))
			p = binary.LittleEndian.AppendUint16(p, uint16(total))
			p = binary.LittleEndian.AppendUint32(p, crc32.ChecksumIEEE(bundle))
			p = append(p, bundle[i*maxChunkDataLen:min(len(bundle), (i+1)*maxChunkDataLen)]...)
			if _, err := b.receiveChunk(p); err != nil {
				return err
			}
		}
		return nil
	}
	if err := send(probeBundle(t, key, "1.1.0")); err != nil {
		t.Fatal(err)
	}
	if err := send(probeBundle(t, nostr.Generate(), "2.0.0")); err == nil || !strings.Contains(err.Error(), "another author") {
		t.Fatalf("got %v", err)
	}
	reg, _ := fx.rt.apps.registry()
	if in, ok := reg.Get(probeID); !ok || in.Manifest.Version != "1.1.0" {
		t.Fatalf("%+v", in)
	}
}

// TestFillCircleMatchesThePlainScan compares the span version with the
// definition: the coverage of every pixel on its own.
func TestFillCircleMatchesThePlainScan(t *testing.T) {
	for _, v := range [][3]float64{{100, 100, 60}, {99.5, 100.3, 12.7}, {10, 190, 45}, {100, 100, 0.6}, {100, 100, 1.5}, {-30, 100, 80}, {100, 100, 400}} {
		for _, alpha := range []uint8{255, 90} {
			a, b := newCanvas(200, 200), newCanvas(200, 200)
			newPainter(a).FillCircle(v[0], v[1], v[2], RGB{200, 120, 40}, alpha)
			p := newPainter(b)
			for y := 0; y < 200; y++ {
				for x := 0; x < 200; x++ {
					if d := math.Hypot(float64(x)+0.5-v[0], float64(y)+0.5-v[1]) - v[2]; d <= 0.5 {
						p.blend(x, y, RGB{200, 120, 40}, covToAlpha(0.5-d, alpha))
					}
				}
			}
			for i := range a.Pixels {
				if d := int(a.Pixels[i]) - int(b.Pixels[i]); d < -1 || d > 1 {
					t.Fatalf("%v alpha %d: byte %d is %d, want %d", v, alpha, i, a.Pixels[i], b.Pixels[i])
				}
			}
		}
	}
}

func TestOtherScreensStartNoApp(t *testing.T) {
	fx := newUIFixture(t, 456)
	for _, name := range []string{"settings", "clock", "workout", "notif"} {
		fx.ui.with(func() { fx.ui.openNamedLocked(name, false) })
		if fx.ui.app != nil {
			t.Fatalf("%s started %q", name, fx.ui.app.id)
		}
	}
}

func TestPhoneListsAndRemovesApps(t *testing.T) {
	fx := openProbe(t)
	bridge := newOSWatchBridge(fx.rt, false)
	ask := func(kind byte, payload []byte) controlFrame {
		return dispatchControl(bridge, controlFrame{kind: kind, seq: 5, payload: payload})
	}
	in := func() watchapps.Installed { reg, _ := fx.rt.apps.registry(); a, _ := reg.Get(probeID); return a }()
	got := ask(msgAppsQuery, []byte{0})
	want := append([]byte{1, 0}, in.Author[:]...)
	want = append(append(want, byte(len(probeID))), probeID...)
	want = append(append(want, 5), "1.0.0"...)
	want = append(append(want, 5), "Probe"...)
	if got.kind != msgAppsEntry || got.seq != 5 || !bytes.Equal(got.payload, want) {
		t.Fatalf("%+v", got)
	}
	if got := ask(msgAppsQuery, []byte{1}); got.kind != msgAppsEntry || !bytes.Equal(got.payload, []byte{1, 1}) {
		t.Fatalf("past the end: %+v", got)
	}
	for _, id := range []string{"", "../apps", "org.example.none"} {
		if got := ask(msgAppRemove, []byte(id)); got.kind != msgNack {
			t.Fatalf("removed %q", id)
		}
	}
	if got := ask(msgAppRemove, []byte(probeID)); got.kind != msgAck { // while it runs
		t.Fatalf("%+v", got)
	}
	if got := ask(msgAppsQuery, []byte{0}); !bytes.Equal(got.payload, []byte{0, 0}) || fx.snap().Route != "" {
		t.Fatalf("still there: %+v route %q", got, fx.snap().Route)
	}
}
