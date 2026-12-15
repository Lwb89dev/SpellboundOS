//go:build linux

package main

import (
	"testing"
	"time"
)

// A call answered on the phone is dismissed there: its screen goes away even
// when the notification list has already lost the entry.
func TestAnsweredCallLeavesTheScreen(t *testing.T) {
	for _, stored := range []bool{true, false} {
		fx := newUIFixture(t, uiTestSizes[0])
		fx.rt.ui = fx.ui
		call := CachedAlert{Timestamp: time.Now(), Category: "call", Source: "companion:Phone", Author: "Anna", PhoneID: 77,
			Actions: []string{"Decline", "Answer"}}
		if stored {
			_ = fx.rt.store.AppendAlert(call)
		}
		fx.ui.ShowNotificationOverlay(call)
		if !fx.ui.IncomingCallRinging() {
			t.Fatal("the call does not ring")
		}
		b := &osWatchBridge{rt: fx.rt}
		_ = b.dismissNotification(78)
		if !fx.ui.IncomingCallRinging() {
			t.Fatal("another notification's dismissal closed the call")
		}
		_ = b.dismissNotification(77)
		if fx.ui.IncomingCallRinging() {
			t.Fatalf("still ringing after the dismissal (stored=%v)", stored)
		}
	}
}
