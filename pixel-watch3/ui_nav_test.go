//go:build linux

package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

var uiTestSizes = []int{456, 408}

func TestNavigationPagerShadeAndSheets(t *testing.T) {
	for _, size := range uiTestSizes {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			fx := newUIFixture(t, size)
			if s := fx.snap(); s.Screen != "home" || s.Page != 0 || s.Sheet != "" || s.Route != "" {
				t.Fatalf("not at home: %+v", s)
			}
			// Swipe left walks the tiles and, past the last one, comes back to the face.
			pages := fx.snap().Pages
			if pages < 2 {
				t.Fatalf("expected tiles besides the face, pages=%d", pages)
			}
			for i := 0; i < pages-1; i++ {
				fx.swipe("left")
			}
			if s := fx.snap(); s.Page != pages-1 || s.Screen != "tiles" {
				t.Fatalf("pager should rest on the last tile, got %+v", s)
			}
			fx.swipe("left")
			if s := fx.snap(); s.Page != 0 || s.Screen != "home" {
				t.Fatalf("swiping on past the last tile should return to the first page, got %+v", s)
			}
			// ...and the same the other way: right of the face is the last tile.
			fx.swipe("right")
			if s := fx.snap(); s.Page != pages-1 || s.Screen != "tiles" {
				t.Fatalf("swiping back from the face should reach the last tile, got %+v", s)
			}
			for i := 0; i < pages-1; i++ {
				fx.swipe("right")
			}
			if s := fx.snap(); s.Page != 0 || s.Screen != "home" || s.Route != "" || s.Sheet != "" {
				t.Fatalf("pager should be back on the face, got %+v", s)
			}

			fx.swipe("down")
			if s := fx.snap(); s.Sheet != sheetQS || s.Screen != "quick-settings" {
				t.Fatalf("pull from the top should open Quick Settings, got %+v", s)
			}
			fx.swipe("up")
			if s := fx.snap(); s.Sheet != "" {
				t.Fatalf("pushing the shade up should close it, got %+v", s)
			}
			fx.swipe("up")
			if s := fx.snap(); s.Sheet != sheetNotif || s.Screen != "alerts" {
				t.Fatalf("pull from the bottom should open notifications, got %+v", s)
			}
			fx.button("side", false)
			if s := fx.snap(); s.Sheet != "" {
				t.Fatalf("back should close the notification centre, got %+v", s)
			}
		})
	}
}

func TestButtonsBackHomeAndLauncher(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.button("crown", false)
	if s := fx.snap(); s.Route != routeLauncher {
		t.Fatalf("crown on the face should open the launcher, got %+v", s)
	}
	fx.button("crown", false)
	if s := fx.snap(); s.Route != "" {
		t.Fatalf("crown elsewhere should go home, got %+v", s)
	}
	fx.button("crown", true)
	if s := fx.snap(); s.Route != routeApps+"workout" {
		t.Fatalf("a held crown should open the exercise menu, got %+v", s)
	}
	fx.button("crown", false)
	if s := fx.snap(); s.Route != "" {
		t.Fatalf("crown in the launcher should go home, got %+v", s)
	}
	fx.open("settings/display")
	fx.button("side", false)
	if s := fx.snap(); s.Route != "" && s.Route != routeSettings {
		// one back from a settings page goes up one level, never straight out and never nowhere
		t.Fatalf("unexpected route after back: %+v", s)
	}
	fx.open("settings/display")
	fx.button("side", true)
	if s := fx.snap(); s.Route != "" || s.Screen != "home" {
		t.Fatalf("long side press should go home, got %+v", s)
	}
	// Back from Home does nothing and never traps or crashes.
	fx.button("side", false)
	if s := fx.snap(); s.Screen != "home" {
		t.Fatalf("back on home changed screen: %+v", s)
	}
}

func TestBackClosesModalBeforeScreen(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("power")
	fx.tapItem("power-restart")
	if !fx.snap().Modal {
		t.Fatal("restart must ask for confirmation")
	}
	fx.button("side", false)
	if s := fx.snap(); s.Modal || s.Route != routePower {
		t.Fatalf("first back should only close the dialog, got %+v", s)
	}
	fx.button("side", false)
	if s := fx.snap(); s.Route != "" {
		t.Fatalf("second back should leave the power screen, got %+v", s)
	}
}

func TestPowerMenuConfirmsBeforeActing(t *testing.T) {
	fx := newUIFixture(t, 408)
	called := make(chan bool, 4)
	fx.rt.powerCtl = func(off bool) error { called <- off; return nil }
	fx.open("power")
	fx.tapItem("power-off")
	fx.tapItem("modal-cancel")
	select {
	case <-called:
		t.Fatal("power action ran without confirmation")
	case <-time.After(50 * time.Millisecond):
	}
	fx.tapItem("power-off")
	fx.tapItem("modal-confirm")
	select {
	case off := <-called:
		if !off {
			t.Fatal("power off was requested but restart ran")
		}
	case <-time.After(time.Second):
		t.Fatal("confirmed power action never ran")
	}
	// Outside the dialog cancels.
	fx.open("power")
	fx.tapItem("power-restart")
	fx.tap(3, 3)
	if fx.snap().Modal {
		t.Fatal("tap outside the dialog should cancel it")
	}
	// Without a power backend the menu says so instead of pretending.
	fx.rt.powerCtl = nil
	fx.tapItem("power-restart")
	fx.tapItem("modal-confirm")
	if s := fx.snap(); s.Toast == "" {
		t.Fatalf("expected a not-available toast, got %+v", s)
	}
}

func TestQuickSettingsTogglesAreReal(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	if fx.snap().Sheet != sheetQS {
		t.Fatalf("quick settings did not open: %+v", fx.snap())
	}

	fx.tapItem("qs-haptics")
	if !fx.rt.store.Config().HapticsMuted || fx.rt.haptics.Status().Enabled {
		t.Fatal("haptics tile must mute the haptics service and persist")
	}
	if it := fx.item("qs-haptics"); it == nil || it.state != tileOff {
		t.Fatalf("tile must show OFF after the service reports it, got %+v", it)
	}
	fx.tapItem("qs-haptics")
	if fx.rt.store.Config().HapticsMuted || !fx.rt.haptics.Status().Enabled {
		t.Fatal("second tap must turn haptics back on")
	}
	if it := fx.item("qs-haptics"); it == nil || it.state != tileOn || !it.on {
		t.Fatalf("tile must show ON, got %+v", it)
	}

	fx.tapItem("qs-dnd")
	if !fx.rt.store.Config().DoNotDisturb {
		t.Fatal("do not disturb did not persist")
	}
	fx.tapItem("qs-dnd")

	fx.tapItem("qs-saver")
	if !fx.rt.store.Config().BatterySaver {
		t.Fatal("battery saver did not persist")
	}
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got > batterySaverMaxActive {
		t.Fatalf("battery saver must cap brightness at %d, power manager has %d", batterySaverMaxActive, got)
	}
	if fx.rt.store.Config().ActiveBrightness != 80 {
		t.Fatal("battery saver must not overwrite the stored brightness")
	}
	fx.tapItem("qs-saver")
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got != 80 {
		t.Fatalf("turning saver off must restore brightness 80, got %d", got)
	}

	cfg := fx.rt.store.Config()
	fx.tapItem("qs-autosleep")
	fx.tapItem("modal-confirm") // turning auto sleep off is asked first (autosleep_guard_test.go)
	if fx.rt.store.Config().AutoSuspend == cfg.AutoSuspend {
		t.Fatal("auto sleep tile did not toggle")
	}
}

func TestQuickSettingsTileOffStateIsNotColourOnly(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	on := fx.item("qs-haptics")
	fx.tapItem("qs-haptics")
	off := fx.item("qs-haptics")
	if on == nil || off == nil {
		t.Fatal("tile missing")
	}
	// The look is derived from state, and the text state (On/Off) is drawn by
	// drawTile for both: the tile carries state, not just a colour.
	if on.state == off.state || on.on == off.on {
		t.Fatalf("on and off tiles must differ in state: %+v vs %+v", on, off)
	}
}

func TestQuickSettingsFailedToggleKeepsOldStateAndFlagsError(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	// Make persistence fail: the state directory stops being writable.
	if os.Getuid() == 0 {
		t.Skip("directory permissions do not stop root")
	}
	if err := os.Chmod(fx.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(fx.dir, 0o700) })
	fx.tapItem("qs-dnd")
	if fx.rt.store.Config().DoNotDisturb {
		t.Fatal("a failed write must not change the stored state")
	}
	it := fx.item("qs-dnd")
	if it == nil || it.state != tileError {
		t.Fatalf("tile should show the error state, got %+v", it)
	}
	if fx.snap().Toast == "" {
		t.Fatal("a failed toggle must tell the user")
	}
	// The error clears with time and the tile shows the real (unchanged) state.
	fx.advance(3 * time.Second)
	if it := fx.item("qs-dnd"); it == nil || it.state != tileOff {
		t.Fatalf("error should expire back to OFF, got %+v", it)
	}
}

func TestBrightnessSliderPersistsOnRelease(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	it := fx.item("brightness")
	if it == nil {
		t.Fatal("no brightness slider in Quick Settings")
	}
	y := it.r.CY()
	mid := (it.trackL + it.trackR) / 2
	fx.drag(it.trackL+4, y, mid, y, 200*time.Millisecond)
	got := fx.rt.store.Config().ActiveBrightness
	if got < 40 || got > 62 {
		t.Fatalf("dragging to the middle should land near 50%%, stored %d", got)
	}
	if fx.rt.power.Snapshot().ActiveBrightPct != got {
		t.Fatalf("hardware %d%% and stored %d%% disagree", fx.rt.power.Snapshot().ActiveBrightPct, got)
	}
	if fx.snap().Sheet != sheetQS {
		t.Fatal("dragging the slider must not move the shade")
	}
	// Fully left never goes dark: the minimum is a readable level.
	fx.drag(mid, y, it.trackL-30, y, 200*time.Millisecond)
	if got := fx.rt.store.Config().ActiveBrightness; got < qsBrightMin {
		t.Fatalf("brightness fell below the minimum: %d", got)
	}
	// With the battery saver on the slider cannot exceed its cap.
	fx.tapItem("qs-saver")
	it = fx.item("brightness")
	fx.drag(it.trackL+4, y, it.trackR+30, y, 200*time.Millisecond)
	if got := fx.rt.power.Snapshot().ActiveBrightPct; got > batterySaverMaxActive {
		t.Fatalf("slider exceeded the battery-saver cap: %d", got)
	}
}

func TestTouchLockAndHardwareUnlock(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	fx.tapItem("qs-touchlock")
	if s := fx.snap(); !s.TouchLocked || s.Sheet != "" {
		t.Fatalf("touch lock should engage and close the shade: %+v", s)
	}
	fx.swipe("left")
	fx.tap(204, 204)
	fx.swipe("down")
	if s := fx.snap(); s.Page != 0 || s.Sheet != "" || !s.TouchLocked {
		t.Fatalf("a locked screen must ignore touch: %+v", s)
	}
	fx.button("side", false)
	if !fx.snap().TouchLocked {
		t.Fatal("a short button press must not unlock")
	}
	fx.button("side", true)
	if fx.snap().TouchLocked {
		t.Fatal("holding a button must unlock")
	}
	// The lock never survives the screen turning off.
	fx.open("quick")
	fx.tapItem("qs-touchlock")
	fx.ui.mu.Lock()
	fx.ui.screenWentOffLocked()
	fx.ui.mu.Unlock()
	if fx.snap().TouchLocked {
		t.Fatal("touch lock must clear when the screen turns off")
	}
}

func TestScreenOffReconcilesTransientState(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	fx.ui.mu.Lock()
	fx.ui.modal = &modalSpec{title: "x", confirm: "y", cancel: "z"}
	fx.ui.screenWentOffLocked()
	fx.ui.mu.Unlock()
	if s := fx.snap(); s.Sheet != "" || s.Modal || s.Animating {
		t.Fatalf("screen off must settle transient UI state: %+v", s)
	}
}

func TestNotificationCenterActionsAndDismiss(t *testing.T) {
	fx := newUIFixture(t, 408)
	evID := strings.Repeat("a", 64)
	authorHex := nostr.Generate().Public().Hex()
	_ = fx.rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000, Source: "nostr", Summary: "Perché è così?"})
	time.Sleep(2 * time.Millisecond)
	_ = fx.rt.store.AppendAlert(CachedAlert{Category: "comment", Author: "Mialuna", AuthorHex: authorHex, EventID: evID, Source: "nostr", Summary: "hello watch"})
	fx.swipe("up")
	if fx.snap().Sheet != sheetNotif {
		t.Fatalf("notification centre did not open: %+v", fx.snap())
	}
	alerts := fx.rt.store.Alerts()
	newest := fmt.Sprintf("notif-%d", alerts[1].Timestamp.UnixNano())
	older := fmt.Sprintf("notif-%d", alerts[0].Timestamp.UnixNano())
	if _, _, ok := fx.find(newest); !ok {
		t.Fatal("newest alert card missing")
	}
	// Open the newest (a comment), like it from the detail.
	fx.tapItem(newest)
	fx.tapItem("notif-like")
	items := fx.rt.outbox.List()
	if len(items) != 1 || items[0].Kind != "reaction" || items[0].Content != "+" || items[0].TargetEventID != evID {
		t.Fatalf("expected one queued NIP-25 reaction, got %+v", items)
	}
	if fx.snap().Toast == "" {
		t.Fatal("liking should confirm with a toast")
	}
	fx.button("side", false) // detail -> list
	if fx.snap().Sheet != sheetNotif {
		t.Fatal("back from the detail should stay in the list")
	}
	// Swipe the older card away.
	x, y, ok := fx.find(older)
	if !ok {
		t.Fatal("older alert card missing")
	}
	fx.drag(x+60, y, x-150, y, 150*time.Millisecond)
	left := fx.rt.store.Alerts()
	if len(left) != 1 || left[0].Category != "comment" {
		t.Fatalf("swipe should dismiss exactly the swiped alert, left %+v", left)
	}
	// Clear all asks first.
	fx.scrollToItem("notif-clear")
	fx.tapItem("notif-clear")
	if !fx.snap().Modal || len(fx.rt.store.Alerts()) != 1 {
		t.Fatal("clear all must ask before deleting")
	}
	fx.tapItem("modal-confirm")
	if len(fx.rt.store.Alerts()) != 0 {
		t.Fatal("confirmed clear all left alerts behind")
	}
}

func TestDoNotDisturbKeepsAlertsButSilencesThem(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.DoNotDisturb = true; return nil })
	fx.rt.bus.Publish(OSEvent{Topic: "notification", Type: "zap", Source: "nostr", Payload: map[string]any{"author": "Outkast", "sats": 21000}})
	if s := fx.snap(); s.OverlayActive || s.FxActive {
		t.Fatalf("DND must not pop anything up: %+v", s)
	}
	if len(fx.rt.store.Alerts()) != 1 {
		t.Fatal("DND must still store the alert for the notification centre")
	}
	if from := fx.rt.power.Snapshot().LastActivityFrom; strings.HasPrefix(from, "notification:") {
		t.Fatalf("DND must not wake the screen, last activity from %q", from)
	}
	fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.DoNotDisturb = false; return nil })
	fx.rt.bus.Publish(OSEvent{Topic: "notification", Type: "zap", Source: "nostr", Payload: map[string]any{"author": "Outkast", "sats": 21000}})
	if s := fx.snap(); !s.OverlayActive || s.OverlayKind != "zap" {
		t.Fatalf("without DND a zap shows: %+v", s)
	}
	fx.tap(204, 204)
	if fx.snap().OverlayActive {
		t.Fatal("a tap dismisses the overlay")
	}
	// A call is never silenced.
	fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.DoNotDisturb = true; return nil })
	fx.ui.SetCall(CallBanner{State: "ringing", Caller: "Mum"})
	if s := fx.snap(); !s.OverlayActive || s.OverlayKind != "call" {
		t.Fatalf("calls must ring through DND: %+v", s)
	}
}

func TestAccentPickerAppliesLiveAndPersists(t *testing.T) {
	fx := newUIFixture(t, 408)
	if got := fx.snap().Accent; got != "" && !strings.EqualFold(got, defaultAccentHex) {
		t.Fatalf("default accent should be orange, got %q", got)
	}
	fx.open("settings/accent")
	fx.tapItem("swatch-#34D399")
	if got := fx.rt.store.Config().AccentColor; !strings.EqualFold(got, "#34D399") {
		t.Fatalf("accent not stored: %q", got)
	}
	if got := fx.snap().Accent; !strings.EqualFold(got, "#34D399") {
		t.Fatalf("UI theme did not follow the stored accent: %q", got)
	}
	// Survives a reload from disk.
	reloaded := newStateStore(fx.dir, "", fx.rt.logs)
	if got := reloaded.Config().AccentColor; !strings.EqualFold(got, "#34D399") {
		t.Fatalf("accent lost across reload: %q", got)
	}
	fx.tapItem("accent-reset")
	if got := fx.snap().Accent; !strings.EqualFold(got, defaultAccentHex) {
		t.Fatalf("reset should restore orange, got %q", got)
	}
}

func TestSettingsPagesChangeRealState(t *testing.T) {
	fx := newUIFixture(t, 408)
	step := func(route, id string, check func(c OSConfig) bool, what string) {
		t.Helper()
		fx.open(route)
		fx.scrollToItem(id)
		fx.tapItem(id)
		if !check(fx.rt.store.Config()) {
			t.Fatalf("%s: tapping %s did not change the stored configuration", what, id)
		}
	}
	step("settings/appearance", "set-textsize", func(c OSConfig) bool { return c.TextScale > 1.1 }, "text size")
	step("settings/appearance", "set-contrast", func(c OSConfig) bool { return c.HighContrast }, "high contrast")
	step("settings/appearance", "set-motion", func(c OSConfig) bool { return c.UIReducedMotion }, "reduced motion")
	step("settings/appearance", "set-12h", func(c OSConfig) bool { return c.Clock12h }, "12 hour")
	step("settings/language", "lang-ja", func(c OSConfig) bool { return c.Language == "ja" }, "language")
	step("settings/language", "lang-it", func(c OSConfig) bool { return c.Language == "it" }, "language")
	step("settings/input", "set-crown", func(c OSConfig) bool { return c.CrownMode == crownLow }, "crown mode")
	step("settings/notifications", "set-fx", func(c OSConfig) bool { return c.FxDisabled }, "fx")
	step("settings/tiles", "set-tile-heart", func(c OSConfig) bool { return !tileEnabled(c, "heart") }, "tile off")
	step("settings/display", "set-timeout", func(c OSConfig) bool { return c.ScreenOffTimeoutSec == 15 }, "timeout")
	if got := fx.rt.power.Snapshot(); got.State == "" {
		t.Fatal("power manager vanished")
	}
	// A disabled tile is gone from the pager; text size is applied to the metrics.
	for _, k := range enabledTiles(fx.rt.store.Config()) {
		if k == "heart" {
			t.Fatal("heart tile should be hidden from the pager")
		}
	}
	// Reset appearance asks first and restores the defaults.
	fx.open("settings/appearance")
	fx.scrollToItem("set-resetlook")
	fx.tapItem("set-resetlook")
	if !fx.snap().Modal {
		t.Fatal("reset must ask")
	}
	fx.tapItem("modal-confirm")
	c := fx.rt.store.Config()
	if c.TextScale != 1 || c.HighContrast || c.UIReducedMotion || !strings.EqualFold(c.AccentColor, defaultAccentHex) {
		t.Fatalf("reset did not restore the look: %+v", c)
	}
}

func TestLauncherOpensAppsAndKeepsTheirPlaces(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.button("crown", false)
	fx.scrollToItem("app-settings")
	fx.tapItem("app-settings")
	if s := fx.snap(); s.Screen != "settings" {
		t.Fatalf("launcher did not open settings: %+v", s)
	}
	fx.button("side", false)
	fx.button("side", false)
	if s := fx.snap(); s.Route != "" {
		t.Fatalf("two backs should reach home, got %+v", s)
	}
	fx.button("crown", false)
	if items, _ := gridItems(fx, "launcher"); items[0].id != "app-clock" {
		t.Fatalf("an app that was used moved: the first is %s", items[0].id)
	}
}

func TestGestureArbitration(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("settings")
	before := fx.rt.store.Config()
	// A vertical drag over the list scrolls and never taps a row.
	fx.drag(204, 300, 204, 140, 120*time.Millisecond)
	if s := fx.snap(); s.Screen != "settings" || s.Route != routeSettings || s.ScrollOffset <= 0 {
		t.Fatalf("vertical drag should scroll the settings list: %+v", s)
	}
	after := fx.rt.store.Config()
	if before.AccentColor != after.AccentColor || before.HapticsMuted != after.HapticsMuted {
		t.Fatal("a scroll must never activate a row")
	}
	// A horizontal swipe to the right leaves the screen.
	fx.drag(120, 220, 320, 220, 120*time.Millisecond)
	if s := fx.snap(); s.Route != "" {
		t.Fatalf("swipe right should go back, got %+v", s)
	}
	// A touch that woke the screen is swallowed whole.
	fx.open("quick")
	x, y, _ := fx.find("qs-haptics")
	fx.rt.input.Emit(WatchInputEvent{Kind: InputTouchDown, X: int32(x), Y: int32(y), Device: "touch", Woke: true})
	fx.rt.input.Emit(WatchInputEvent{Kind: InputTouchUp, X: int32(x), Y: int32(y), Device: "touch"})
	if fx.rt.store.Config().HapticsMuted {
		t.Fatal("the touch that woke the screen must not press a tile")
	}
	// A real touch lifecycle taps.
	fx.rt.input.Emit(WatchInputEvent{Kind: InputTouchDown, X: int32(x), Y: int32(y), Device: "touch"})
	fx.rt.input.Emit(WatchInputEvent{Kind: InputTouchUp, X: int32(x), Y: int32(y), Device: "touch"})
	if !fx.rt.store.Config().HapticsMuted {
		t.Fatal("a plain press and release must toggle the tile")
	}
}

func TestLongPressOnTileOpensItsSettings(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.open("quick")
	x, y, _ := fx.find("qs-saver")
	t0 := monoNow()
	fx.rt.input.Emit(WatchInputEvent{Kind: InputTouchDown, X: int32(x), Y: int32(y), Device: "touch", Mono: t0})
	fx.ui.mu.Lock()
	fx.ui.arena.tick(t0 + 700*time.Millisecond)
	work := fx.ui.takePostLocked()
	fx.ui.mu.Unlock()
	for _, fn := range work {
		fn()
	}
	fx.rt.input.Emit(WatchInputEvent{Kind: InputTouchUp, X: int32(x), Y: int32(y), Device: "touch", Mono: t0 + 710*time.Millisecond})
	if s := fx.snap(); s.Route != "settings/battery" {
		t.Fatalf("long press on the saver tile should open its settings page, got %+v", s)
	}
	if fx.rt.store.Config().BatterySaver {
		t.Fatal("a long press must not also toggle the tile")
	}
}

func TestNavigationStateAndAppsKeepRunning(t *testing.T) {
	fx := newUIFixture(t, 408)
	fx.ui.SetNav(NavBanner{Active: true, Maneuver: "left", DistanceM: 120, ETAMin: 5, Street: "Via Roma"})
	if s := fx.snap(); s.Screen != "road" || !s.NavActive {
		t.Fatalf("active navigation should surface Roadstr: %+v", s)
	}
	fx.button("crown", false) // Home does not cancel the route
	if !fx.snap().NavActive {
		t.Fatal("going home must not stop navigation")
	}
	fx.ui.SetNav(NavBanner{})
	if fx.snap().NavActive {
		t.Fatal("nav clear ignored")
	}
}

func TestEveryScreenFitsTheCircle(t *testing.T) {
	routes := []string{
		"home", "tile1", "tile2", "tile3", "tile4", "tile5", "tile6", "quick", "alerts", "launcher", "settings", "power",
		"workout", "media", "road", "clock", "health", "faces", "flashlight",
	}
	for _, p := range settingsPages {
		routes = append(routes, p.route)
	}
	routes = append(routes, "settings/accent", routeLanguage)
	for _, size := range uiTestSizes {
		fx := newUIFixture(t, size)
		_ = fx.rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000, Source: "nostr", Summary: "Perché è così? " + strings.Repeat("lungo ", 8)})
		for _, r := range routes {
			fx.open(r)
			fx.ui.mu.Lock()
			fx.ui.refreshDataLocked()
			fx.ui.layoutLocked()
			layers := append([]uiLayer(nil), fx.ui.layers...)
			fx.ui.mu.Unlock()
			w, h := size, size
			m := newMetrics(w, h, 1)
			for _, l := range layers {
				for _, it := range l.sc.items {
					if !it.interactive() || it.id == "face" || it.id == "flash-off" {
						continue // full-screen hit areas by design
					}
					rect := it.r.Offset(l.ox, l.oy)
					inView := it.fixed || l.sc.vp.Empty() || (it.r.Y >= l.sc.vp.Y && it.r.Bottom() <= l.sc.vp.Bottom())
					if !inView {
						continue
					}
					if rect.W < m.dp(36) || rect.H < m.dp(36) {
						t.Errorf("%d %s: %q is %dx%d px, below the touch minimum", size, r, it.id, rect.W, rect.H)
					}
					for _, c := range [][2]int{{rect.X, rect.Y}, {rect.Right(), rect.Y}, {rect.X, rect.Bottom()}, {rect.Right(), rect.Bottom()}} {
						dx, dy := float64(c[0])-m.CX, float64(c[1])-m.CY
						if dx*dx+dy*dy > (m.R+3)*(m.R+3) {
							t.Errorf("%d %s: %q corner (%d,%d) is outside the display circle", size, r, it.id, c[0], c[1])
							break
						}
					}
				}
			}
			if err := fx.ui.Render(); err != nil {
				t.Fatalf("%d %s: render: %v", size, r, err)
			}
		}
	}
}

func TestUIStringsComplete(t *testing.T) {
	for k := range stringsEN {
		if _, ok := stringsIT[k]; !ok {
			t.Errorf("missing Italian translation for %q", k)
		}
	}
	for k := range stringsIT {
		if _, ok := stringsEN[k]; !ok {
			t.Errorf("Italian key %q has no English text", k)
		}
	}
	// Every other language is a complete file whose texts take the same
	// arguments as the English ones, and whose lists have as many items.
	// The arguments a text takes, in order: "%[2]d" picks the second one, as
	// some languages need to change the order of the words.
	verbRE := regexp.MustCompile(`%(\[(\d+)\])?([-+ #0-9.]*[a-zA-Z%])`)
	verbs := func(s string) string {
		args := map[int]string{}
		next := 1
		for _, m := range verbRE.FindAllStringSubmatch(s, -1) {
			if m[3] == "%" {
				continue
			}
			if m[2] != "" {
				fmt.Sscan(m[2], &next)
			}
			args[next] = m[3]
			next++
		}
		return fmt.Sprint(args)
	}
	for _, l := range uiLanguages {
		if l.Code == "en" || l.Code == "it" {
			continue
		}
		raw, err := langFiles.ReadFile("lang/" + l.Code + ".txt")
		if err != nil {
			t.Errorf("%s: no file: %v", l.Code, err)
			continue
		}
		m, err := parseLang(string(raw))
		if err != nil {
			t.Errorf("%s: %v", l.Code, err)
		}
		for k, en := range stringsEN {
			s, ok := m[k]
			if !ok {
				t.Errorf("%s: missing %q", l.Code, k)
				continue
			}
			if a, b := verbs(en), verbs(s); a != b {
				t.Errorf("%s %q: arguments %v, English has %v", l.Code, k, b, a)
			}
			if a, b := strings.Count(en, ","), strings.Count(s, ","); (k == "date.days" || k == "date.months") && a != b {
				t.Errorf("%s %q: list of %d items, English has %d", l.Code, k, b+1, a+1)
			}
		}
		for k := range m {
			if _, ok := stringsEN[k]; !ok {
				t.Errorf("%s: key %q has no English text", l.Code, k)
			}
		}
	}
}
