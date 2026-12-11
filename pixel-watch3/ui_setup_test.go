//go:build linux

package main

import (
	"context"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

var passphraseFormat = regexp.MustCompile(`^[ACDEFHJKMNPQRTUVWXY346789]{4}-[ACDEFHJKMNPQRTUVWXY346789]{4}-[ACDEFHJKMNPQRTUVWXY346789]{4}$`)

func TestGeneratedConsolePassphrasesAreReadableAndDistinct(t *testing.T) {
	seen := map[string]bool{}
	for range 300 {
		p, err := generateConsolePassphrase()
		if err != nil {
			t.Fatal(err)
		}
		if !passphraseFormat.MatchString(p) {
			t.Fatalf("%q does not match the expected format (no characters that look alike)", p)
		}
		if len(p) < consolePINMinLen || strings.ContainsAny(p, " \t") {
			t.Fatalf("%q cannot be typed as a console passphrase", p)
		}
		seen[p] = true
	}
	if len(seen) != 300 {
		t.Fatalf("%d distinct passphrases out of 300", len(seen))
	}
}

func TestSetupIsOfferedOnlyWhenItCanBeAnswered(t *testing.T) {
	g := newConsoleGuard(t.TempDir())
	g.persistent = func() bool { return true }
	if !g.setupPending() {
		t.Fatal("a fresh install must be offered the choice")
	}
	g.persistent = func() bool { return false }
	if g.setupPending() {
		t.Fatal("without userdata the answer would be lost: it must not be asked on every boot")
	}
	g.persistent = func() bool { return true }
	if err := g.markSetupDone(); err != nil {
		t.Fatal(err)
	}
	if g.setupPending() {
		t.Fatal("an answered question was asked again")
	}
	if err := g.reopenSetup(); err != nil || !g.setupPending() {
		t.Fatalf("reopen did not ask again: %v", err)
	}
	if err := g.set("correct-horse"); err != nil {
		t.Fatal(err)
	}
	if g.setupPending() {
		t.Fatal("a console with a passphrase must not be asked")
	}
}

func TestSetupButtonsStayInsideTheCircleAtBothSizes(t *testing.T) {
	for _, size := range []int{456, 408} {
		l := newSetupLayout(size, size)
		radius := float64(size)/2 - 4
		for name, r := range map[string]uiRect{"protect": l.protect, "skip": l.skip, "confirm": l.confirm, "cancel": l.cancel} {
			for _, corner := range [][2]int{{r.x, r.y}, {r.x + r.w, r.y}, {r.x, r.y + r.h}, {r.x + r.w, r.y + r.h}} {
				dx, dy := float64(corner[0]-size/2), float64(corner[1]-size/2)
				if math.Hypot(dx, dy) > radius {
					t.Fatalf("%dpx: %s corner (%d,%d) is outside the visible circle", size, name, corner[0], corner[1])
				}
			}
			if r.h < size*40/456 {
				t.Fatalf("%dpx: %s is %d px tall, too small for a finger", size, name, r.h)
			}
		}
		if l.protect.y+l.protect.h > l.skip.y || l.confirm.y+l.confirm.h > l.cancel.y {
			t.Fatalf("%dpx: buttons overlap", size)
		}
	}
}

func TestSetupDrawingMatchesWhatCanBeTapped(t *testing.T) {
	for _, size := range []int{456, 408} {
		checkSetupDrawing(t, size)
	}
}

func checkSetupDrawing(t *testing.T, size int) {
	t.Helper()
	c := newCanvas(size, size)
	l := newSetupLayout(size, size)
	mid := size / 2
	// A point on the left cap of each pill, clear of the label.
	probe := func(r uiRect) (int, int) { return r.x + r.h/2, r.y + r.h/2 }

	renderConsoleSetup(c, mid, mid, consoleSetup{stage: setupOffer}, time.Now())
	if x, y := probe(l.protect); c.PixelAt(x, y) != colorOrange {
		t.Fatalf("PROTECT is not drawn where it is tapped: %v", c.PixelAt(x, y))
	}
	if x, y := probe(l.skip); c.PixelAt(x, y) != colorSurface {
		t.Fatalf("SKIP is not drawn where it is tapped: %v", c.PixelAt(x, y))
	}
	if c.PixelAt(l.protect.x-10, l.protect.y+l.protect.h/2) != colorBlack {
		t.Fatal("something is drawn outside the button that cannot be tapped")
	}

	c.Clear(colorBlack)
	now := time.Now()
	renderConsoleSetup(c, mid, mid, consoleSetup{stage: setupShowPassphrase, passphrase: "ABCD-EFGH-JKMN"}, now)
	if x, y := probe(l.confirm); c.PixelAt(x, y) != colorOrange {
		t.Fatalf("confirm not drawn where tapped: %v", c.PixelAt(x, y))
	}
	c.Clear(colorBlack)
	renderConsoleSetup(c, mid, mid, consoleSetup{stage: setupShowPassphrase, passphrase: "ABCD-EFGH-JKMN", armedUntil: now.Add(time.Second)}, now)
	if x, y := probe(l.confirm); c.PixelAt(x, y) != colorGreen {
		t.Fatalf("the armed state is not visible: %v", c.PixelAt(x, y))
	}
}

// setupHarness builds a UI shell whose first-boot question is up.
func setupHarness(t *testing.T) (*osRuntime, *consoleGuard, *time.Time) {
	t.Helper()
	psDir, blDir := makeFakeSysfsPower(t, "64", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.input = newInputManager(t.TempDir(), t.TempDir(), rt.power, rt.logs)
	rt.console = newConsoleGuard(t.TempDir())
	rt.console.persistent = func() bool { return true }
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	rt.ui.now = func() time.Time { return clock }
	rt.ui.initConsoleSetup()
	if !rt.ui.Snapshot().ConsoleSetup {
		t.Fatal("the question was not shown on a fresh install")
	}
	return rt, rt.console, &clock
}

// layoutFor is the layout the shell itself uses on this runtime's display.
func layoutFor(rt *osRuntime) setupLayout {
	info := rt.display.Info()
	return newSetupLayout(info.Width, info.Height)
}

func tapAt(rt *osRuntime, r uiRect) {
	rt.input.Emit(WatchInputEvent{Kind: InputTap, Device: "touch", X: int32(r.x + r.w/2), Y: int32(r.y + r.h/2)})
}

func TestSetupProtectThenTwoTapsStoresThePassphrase(t *testing.T) {
	rt, g, _ := setupHarness(t)
	l := layoutFor(rt)

	tapAt(rt, l.protect)
	rt.ui.mu.Lock()
	pass, stage := rt.ui.setup.passphrase, rt.ui.setup.stage
	rt.ui.mu.Unlock()
	if stage != setupShowPassphrase || !passphraseFormat.MatchString(pass) {
		t.Fatalf("PROTECT did not show a passphrase: stage=%d pass=%q", stage, pass)
	}
	if g.configured() || !g.setupPending() {
		t.Fatal("nothing may be stored before the owner confirms")
	}

	tapAt(rt, l.confirm) // the first tap only arms the confirmation
	if g.configured() {
		t.Fatal("a single tap stored the passphrase")
	}
	tapAt(rt, l.confirm)
	if !g.configured() {
		t.Fatal("the second tap did not store the passphrase")
	}
	if ok, _ := g.attempt(pass); !ok {
		t.Fatalf("the passphrase that was shown does not unlock the console")
	}
	if rt.ui.Snapshot().ConsoleSetup || g.setupPending() {
		t.Fatal("the question is still up after it was answered")
	}
	if raw, _ := os.ReadFile(g.path()); strings.Contains(string(raw), pass) {
		t.Fatal("the passphrase was written in clear")
	}
	rt.ui.mu.Lock()
	left := rt.ui.setup.passphrase
	rt.ui.mu.Unlock()
	if left != "" {
		t.Fatal("the passphrase stayed in the shell after it was stored")
	}
}

func TestSetupConfirmationExpiresAndCancelDiscards(t *testing.T) {
	rt, g, clock := setupHarness(t)
	l := layoutFor(rt)
	tapAt(rt, l.protect)
	first := rt.ui.setup.passphrase

	tapAt(rt, l.confirm)
	*clock = clock.Add(setupConfirmWindow + time.Second)
	tapAt(rt, l.confirm) // too late: arms again instead of confirming
	if g.configured() {
		t.Fatal("a stale first tap counted as a confirmation")
	}

	tapAt(rt, l.cancel)
	if rt.ui.Snapshot().ConsoleSetup != true || rt.ui.setup.stage != setupOffer || rt.ui.setup.passphrase != "" {
		t.Fatalf("cancel did not return to the offer and discard the passphrase: %+v", rt.ui.setup)
	}
	tapAt(rt, l.protect)
	if rt.ui.setup.passphrase == first {
		t.Fatal("a new passphrase repeated the old one")
	}
	if g.configured() {
		t.Fatal("cancelling stored something")
	}
}

func TestSetupSkipKeepsTheConsoleOpenAndStopsAsking(t *testing.T) {
	rt, g, _ := setupHarness(t)
	tapAt(rt, layoutFor(rt).skip)
	if g.configured() {
		t.Fatal("skip set a passphrase")
	}
	if g.setupPending() || rt.ui.Snapshot().ConsoleSetup {
		t.Fatal("skip did not end the question")
	}
	if allow, _ := g.newSession().gate([]string{"sys", "status"}); !allow {
		t.Fatal("skipping must leave the console as it was, open")
	}
	// `console setup` asks again.
	if err := rt.ui.OfferConsoleSetup(); err != nil || !rt.ui.Snapshot().ConsoleSetup {
		t.Fatalf("console setup did not reopen the question: %v", err)
	}
}

func TestSetupIgnoresStrayTouchesAndTheSideButtonOnlyPostpones(t *testing.T) {
	rt, g, _ := setupHarness(t)
	l := layoutFor(rt)

	// Taps outside the buttons and swipes change nothing and do not navigate.
	rt.input.Emit(WatchInputEvent{Kind: InputTap, Device: "touch", X: 20, Y: int32(l.protect.y)})
	rt.input.Emit(WatchInputEvent{Kind: InputTap, Device: "touch", X: int32(l.protect.x + l.protect.w/2), Y: int32(l.protect.y - 20)})
	rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Direction: "left", Device: "touch"})
	if snap := rt.ui.Snapshot(); !snap.ConsoleSetup || snap.Screen != "home" {
		t.Fatalf("stray input moved the shell: %+v", snap)
	}
	if g.configured() || !g.setupPending() {
		t.Fatal("stray input answered the question")
	}

	// The side button postpones: the watch is usable, the question is not marked answered.
	rt.input.Emit(WatchInputEvent{Kind: InputButton, Device: "key", Button: "side"})
	if rt.ui.Snapshot().ConsoleSetup {
		t.Fatal("the side button did not postpone the question")
	}
	if !g.setupPending() {
		t.Fatal("postponing must not record an answer")
	}

	// While a passphrase is shown the side button (which also wakes the screen) must not discard it.
	rt.ui.initConsoleSetup()
	tapAt(rt, l.protect)
	rt.input.Emit(WatchInputEvent{Kind: InputButton, Device: "key", Button: "side"})
	if rt.ui.setup.stage != setupShowPassphrase || rt.ui.setup.passphrase == "" {
		t.Fatal("the side button discarded a passphrase on screen")
	}
}

func TestSetupDiscardsAnUnconfirmedPassphraseAndKeepsTheScreenLitMeanwhile(t *testing.T) {
	rt, _, clock := setupHarness(t)
	tapAt(rt, layoutFor(rt).protect)

	*clock = clock.Add(time.Minute)
	rt.ui.mu.Lock()
	keepLit := rt.ui.setupTickLocked(*clock)
	rt.ui.mu.Unlock()
	if !keepLit {
		t.Fatal("the screen must stay lit while the passphrase is on it")
	}

	*clock = clock.Add(setupPassphraseShownFor)
	rt.ui.mu.Lock()
	keepLit = rt.ui.setupTickLocked(*clock)
	stage, pass := rt.ui.setup.stage, rt.ui.setup.passphrase
	rt.ui.mu.Unlock()
	if keepLit || stage != setupOffer || pass != "" {
		t.Fatalf("an unconfirmed passphrase was kept: keepLit=%v stage=%d pass=%q", keepLit, stage, pass)
	}
}

func TestSetupNotOfferedWhenUserdataIsNotMounted(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "64", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.console = newConsoleGuard(t.TempDir()) // persistent() is userdataMounted: false in tests
	rt.ui = newWatchUIShell(rt)
	rt.ui.initConsoleSetup()
	if rt.ui.Snapshot().ConsoleSetup {
		t.Fatal("the question must not appear when the answer cannot be kept")
	}
	if err := rt.ui.OfferConsoleSetup(); err == nil {
		t.Fatal("console setup must say why it cannot ask")
	}
}
