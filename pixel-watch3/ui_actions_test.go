//go:build linux

package main

import (
	"fmt"
	"testing"
	"time"
)

func TestActionIcons(t *testing.T) {
	for label, want := range map[string]IconID{
		"Segna come letto": IconMarkRead, "Segna come già letto": IconMarkRead, "Mark as read": IconMarkRead,
		"Silenzia": IconMute, "Mute thread": IconMute, "Archivia": IconArchive, "Elimina": IconTrash, "Delete": IconTrash,
		"Mi piace": IconThumbUp, "Richiama": IconCall, "Apri": IconOpen, "Annulla": IconClose, "OK": IconCheck,
		"Copia codice": IconCopy, "Posticipa": IconAlarms, "Qwerty": IconNone,
	} {
		if got := actionIcon(label, false); got != want {
			t.Errorf("%q: icon %d, want %d", label, got, want)
		}
	}
	if actionIcon("Scrivi", true) != IconReply {
		t.Error("an action that takes text is a reply")
	}
	for id := IconID(1); id < iconCount; id++ {
		if len(iconDefs[id]) == 0 {
			t.Errorf("icon %d has no drawing", id)
		}
	}
}

// The buttons stay inside the round screen, apart from each other and below
// the text, whatever their number; a long press names them.
func TestNotificationActionsLeaveRoomForTheText(t *testing.T) {
	phone := &fakePhone{}
	phone.install(t)
	for _, px := range []int{408, 456} {
		for n := 0; n <= 4; n++ {
			fx := newUIFixture(t, px)
			a := galleryWhatsApp
			a.Timestamp = time.Date(2026, 12, 17, 9, n, 0, 0, time.UTC)
			a.Actions = []string{"Rispondi", "Segna come letto", "Silenzia", "Qwerty"}[:n]
			_ = fx.rt.store.AppendAlert(a)
			fx.open("alerts")
			fx.tapItem(fmt.Sprintf("notif-%d", a.Timestamp.UnixNano()))
			fx.ui.mu.Lock()
			fx.ui.refreshDataLocked()
			fx.ui.layoutLocked()
			sc := fx.ui.layers[len(fx.ui.layers)-1].sc
			m := newMetrics(px, px, 1)
			var buttons []Rect
			for _, it := range sc.items {
				if it.kind != kIconBtn {
					continue
				}
				buttons = append(buttons, it.r)
				if it.r.Y < sc.vp.Bottom() {
					t.Errorf("%dpx, %d actions: %s covers the text", px, n, it.id)
				}
				dx, dy := float64(it.r.CX())-m.CX, float64(it.r.CY())-m.CY
				if r := m.R - float64(it.r.W)/2; dx*dx+dy*dy > r*r {
					t.Errorf("%dpx, %d actions: %s leaves the screen", px, n, it.id)
				}
			}
			if len(buttons) != n {
				t.Errorf("%dpx: %d buttons for %d actions", px, len(buttons), n)
			}
			for i := 1; i < len(buttons); i++ {
				if !buttons[i-1].Intersect(buttons[i]).Empty() && buttons[i-1].Right() > buttons[i].X+2 {
					t.Errorf("%dpx, %d actions: buttons overlap", px, n)
				}
			}
			if share := float64(sc.vp.H) / float64(m.H); share < 0.5 {
				t.Errorf("%dpx, %d actions: the text has only %.0f%% of the height", px, n, share*100)
			}
			fx.ui.mu.Unlock()
		}
	}
}
