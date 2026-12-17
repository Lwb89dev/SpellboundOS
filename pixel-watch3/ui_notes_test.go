//go:build linux

package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func phoneNote(app, who, text string, at time.Time, actions ...string) CachedAlert {
	return CachedAlert{Author: who, Source: "companion:" + app, SourceClient: app, Summary: text, PhoneID: 7, Actions: actions, Timestamp: at}
}

// topItems are the items of the uppermost scene.
func topItems(fx *uiFix) (*uiScene, []*uiItem) {
	fx.ui.mu.Lock()
	defer fx.ui.mu.Unlock()
	fx.ui.refreshDataLocked()
	fx.ui.layoutLocked()
	sc := fx.ui.layers[len(fx.ui.layers)-1].sc
	return sc, sc.items
}

func blockExtent(items []*uiItem) (top, bottom int, text string) {
	top = math.MaxInt
	for _, it := range items {
		if it.kind == kLine || it.kind == kBadge {
			top, bottom = min(top, it.r.Y), max(bottom, it.r.Bottom())
			if it.kind == kLine {
				text += it.label + " "
			}
		}
	}
	return
}

func TestNotificationBlockIsInTheMiddle(t *testing.T) {
	for _, size := range uiTestSizes {
		m := newMetrics(size, size, 1)
		for _, body := range []string{"", "Ok", "Domani mattina partenza alle 7 dal parco, portate acqua e una giacca"} {
			top, bottom := m.dp(28), m.H-m.dp(30)
			items, fits := noteBlock(m, noteText{letter: "W", col: RGB{0, 200, 0}, meta: "WhatsApp", head: "Giulia", body: body}, top, bottom)
			if !fits {
				t.Fatalf("%d %q does not fit", size, body)
			}
			y0, y1, _ := blockExtent(items)
			if off := (y0 + y1 - top - bottom) / 2; off < -m.dp(8) || off > m.dp(8) {
				t.Errorf("%d %q: %d px off the middle (%d..%d)", size, body, off, y0, y1)
			}
		}
	}
}

func TestOpenedNotificationIsCentredOrScrollsToItsEnd(t *testing.T) {
	for _, size := range uiTestSizes {
		for _, scale := range []float64{1, 1.5} {
			fx := newUIFixture(t, size)
			fx.rt.store.UpdateConfig(func(c *OSConfig) error { c.TextScale = scale; return nil })
			open := func(a CachedAlert) (*uiScene, []*uiItem) {
				_ = fx.rt.store.AppendAlert(a)
				fx.open("alerts")
				fx.ui.with(func() { fx.ui.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, a.Timestamp.UnixNano()) })
				return topItems(fx)
			}
			now := time.Now()
			sc, items := open(phoneNote("WhatsApp", "Giulia", "Alle 8?", now, "Rispondi"))
			y0, y1, _ := blockExtent(items)
			if mid := (y0 + y1) / 2; mid < size*2/5 || mid > size/2 || sc.scMax > 0 {
				t.Errorf("%d x%.1f: a short text sits at %d of %d, scroll %v", size, scale, mid, size, sc.scMax)
			}
			long := strings.Repeat("parola ", 160) + "fine"
			sc, items = open(phoneNote("Gmail", "Ufficio", long, now.Add(time.Second), "Archivia"))
			if sc.scMax <= 0 {
				t.Fatalf("%d x%.1f: a long text does not scroll", size, scale)
			}
			if _, _, text := blockExtent(items); strings.Contains(text, "…") {
				t.Errorf("a text that scrolls was cut: %q", text)
			}
			fx.ui.with(func() { sc.sc.off = sc.sc.max })
			sc, items = topItems(fx)
			_, y1, text := blockExtent(items)
			if !strings.HasSuffix(strings.TrimSpace(text), "fine") || y1 > sc.vp.Bottom() {
				t.Errorf("%d x%.1f: the end is not readable: ends %d, view %d, %q", size, scale, y1, sc.vp.Bottom(), text)
			}
		}
	}
}

func TestNotificationListStartsInTheMiddleAndEndsWithItsButtons(t *testing.T) {
	for _, size := range uiTestSizes {
		for _, count := range []int{1, 12} {
			fx := newUIFixture(t, size)
			_ = fx.rt.store.ClearAlerts()
			for i := 0; i < count; i++ {
				_ = fx.rt.store.AppendAlert(phoneNote("Telegram", fmt.Sprint("Persona ", i), "Un messaggio", time.Now().Add(time.Duration(i)*time.Second)))
			}
			fx.open("alerts")
			sc, items := topItems(fx)
			var first *uiItem
			for _, it := range items {
				if it.kind == kNote {
					first = it
					break
				}
			}
			if first == nil || first.label != fmt.Sprint("Persona ", count-1) {
				t.Fatalf("first card %+v", first)
			}
			if off := first.r.CY() - size/2; off < -2 || off > 2 || first.dim != 0 {
				t.Errorf("%d: the newest is %d px off the middle, dim %d", size, off, first.dim)
			}
			fx.ui.with(func() { sc.sc.off = sc.sc.max })
			for _, id := range []string{"notif-clear", "notif-close"} {
				x, y, ok := fx.find(id)
				if !ok || math.Hypot(float64(x-size/2), float64(y-size/2)) > float64(size)*0.4 {
					t.Errorf("%d, %d alerts: %s at %d,%d (%v)", size, count, id, x, y, ok)
				}
			}
			fx.tapItem("notif-close")
			if s := fx.snap(); s.Sheet != "" {
				t.Errorf("close left the sheet %q open", s.Sheet)
			}
		}
	}
}

func TestAppColoursAreStableAndReadable(t *testing.T) {
	if appColour("WhatsApp Business") != appColour("WhatsApp") {
		t.Error("WhatsApp Business is not WhatsApp green")
	}
	for _, name := range []string{"WhatsApp", "Signal", "", "Una app mai vista", "日本語"} {
		if appColour(name) != appColour(name) || contrastRatio(readable(appColour(name)), RGB{}) < 7 {
			t.Errorf("%q: %v", name, appColour(name))
		}
	}
}
