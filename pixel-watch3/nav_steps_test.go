//go:build linux

package main

import (
	"testing"
	"time"
)

func TestNavStepTracker(t *testing.T) {
	var n navStepTracker
	for i, c := range []struct {
		maneuver string
		street   string
		distance uint32
		fresh    bool
	}{
		{"right", "Via Roma", 400, true},
		{"right", "Via Roma", 380, false},
		{"right", "Via Roma", 395, false}, // GPS noise
		{"right", "Via Roma", 30, false},
		{"left", "Via Roma", 250, true},
		{"left", "Tra 200 m a sinistra", 200, true},
		{"left", "Tra 150 m a sinistra", 150, false}, // the number is in the text
		{"left", "Tra 10 m a sinistra", 10, false},
		{"left", "Tra 300 m a sinistra", 300, true}, // the same words, the next street
		{"roundabout", "", 500, true},
	} {
		if got := n.next(c.maneuver, 0, c.street, c.distance); got != c.fresh {
			t.Errorf("update %d: new=%v, want %v", i, got, c.fresh)
		}
	}
	if !n.next("roundabout", 2, "", 480) {
		t.Error("another exit of the roundabout is a new instruction")
	}
	n.reset()
	if !n.next("roundabout", 2, "", 470) {
		t.Error("the first instruction of the next trip must count")
	}
}

// Only a new instruction vibrates; the distance updates the screen silently.
func TestNavDistanceUpdatesDoNotVibrate(t *testing.T) {
	fx := newUIFixture(t, uiTestSizes[0])
	events := 0
	fx.rt.haptics.sleep = func(time.Duration) {}
	// In place of the runtime's own router, which plays from a goroutine.
	fx.rt.bus.SetHook("haptics-router", func(ev OSEvent) { events++; fx.rt.haptics.HandleBusEvent(ev) })
	b := &osWatchBridge{rt: fx.rt}
	for _, d := range []uint32{400, 390, 380, 370} {
		_ = b.updateNav(NavBanner{Active: true, Maneuver: "right", Street: "Via Roma", DistanceM: d})
	}
	_ = b.updateNav(NavBanner{Active: true, Maneuver: "left", Street: "Via Po", DistanceM: 600})
	if got := fx.rt.haptics.Status().PlayedCount; events != 5 || got != 2 {
		t.Fatalf("%d events, %d vibrations: want 5 and 2", events, got)
	}
}

// Kratos keeps one card for the workout and updates it in place.
func TestQuietUpdateRefreshesWithoutBuzzOrPopup(t *testing.T) {
	fx := newUIFixture(t, uiTestSizes[0])
	fx.rt.haptics.sleep = func(time.Duration) {}
	fx.rt.bus.SetHook("haptics-router", func(OSEvent) {}) // the hook below plays in order
	fx.rt.bus.SetHook("test", func(ev OSEvent) {
		_ = fx.rt.store.AppendAlert(alertFromNotificationEvent(ev))
		fx.ui.HandleBusEvent(ev)
		fx.rt.haptics.HandleBusEvent(ev)
	})
	b := &osWatchBridge{rt: fx.rt}
	card := CompanionNotification{ID: 9, App: "Kratos", Title: "Running • LIVE", Body: "0.00 km", Category: "generic",
		Actions: []string{"Pause", "Lap", "Stop", "Note"}, ReplyMask: 8}
	_ = b.postNotification(card)
	played := fx.rt.haptics.Status().PlayedCount
	if played == 0 || !fx.ui.Snapshot().OverlayActive {
		t.Fatal("the first card must vibrate and pop up")
	}
	card.Body, card.Quiet = "1.00 km", true
	_ = b.postNotification(card)
	if a, ok := fx.rt.store.AlertByPhoneID(9); !ok || a.Summary != "1.00 km" || fx.ui.overlay.alert.Summary != "1.00 km" {
		t.Fatal("the card was not updated")
	}
	fx.ui.mu.Lock()
	fx.ui.overlay.active = false
	fx.ui.mu.Unlock()
	card.Body = "2.00 km"
	_ = b.postNotification(card)
	if fx.ui.Snapshot().OverlayActive || fx.rt.haptics.Status().PlayedCount != played {
		t.Fatal("a silent update popped up or vibrated")
	}
}

func TestDecodeQuietFlag(t *testing.T) {
	p := []byte{9, 0, 0, 0, 1, 0, 0, 0, 1, 'K', 1, 'T', 1, 'B', 1, 1, 'P', 0, 0, 0, 0, 0, 0x81}
	n, err := decodeNotifyPost(p)
	if err != nil || !n.Quiet || n.ReplyMask != 1 {
		t.Fatalf("%+v, %v", n, err)
	}
	p[len(p)-1] = 1
	if n, _ = decodeNotifyPost(p); n.Quiet {
		t.Fatal("quiet without the flag")
	}
}
