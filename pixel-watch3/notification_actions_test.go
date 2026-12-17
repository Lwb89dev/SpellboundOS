//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func encodeTestNotify(id uint32, app, title, body string, actions []string, category byte, mask byte, withMask bool) []byte {
	p := binary.LittleEndian.AppendUint32(nil, id)
	p = binary.LittleEndian.AppendUint32(p, 1765700000)
	for _, s := range []string{app, title, body} {
		p = append(p, byte(len(s)))
		p = append(p, s...)
	}
	p = append(p, byte(len(actions)))
	for _, a := range actions {
		p = append(p, byte(len(a)))
		p = append(p, a...)
	}
	if category != 0 || withMask {
		p = append(p, category, 0, 0, 0, 0)
		if withMask {
			p = append(p, mask)
		}
	}
	return p
}

func TestDecodeNotifyPostReplyMaskAndCall(t *testing.T) {
	n, err := decodeNotifyPost(encodeTestNotify(7, "WhatsApp", "Anna", "ci sei?", []string{"Rispondi", "Segna come letto"}, 0, 0xFF, true))
	if err != nil {
		t.Fatal(err)
	}
	if n.App != "WhatsApp" || n.ReplyMask != 0b11 || n.Category != "generic" {
		t.Fatalf("mask is cut to the actions present: %+v", n)
	}
	n, err = decodeNotifyPost(encodeTestNotify(8, "Telefono", "Mamma", "Chiamata in arrivo", []string{"Rifiuta", "Rispondi"}, 4, 0, false))
	if err != nil || n.Category != "call" || n.ReplyMask != 0 {
		t.Fatalf("call: %+v %v", n, err)
	}
	// Old phones send neither trailer nor mask.
	n, err = decodeNotifyPost(encodeTestNotify(9, "Mail", "Boss", "hi", nil, 0, 0, false))
	if err != nil || n.ReplyMask != 0 || n.Category != "generic" {
		t.Fatalf("plain: %+v %v", n, err)
	}
}

func TestNotifyMoreAndReplyEncoding(t *testing.T) {
	p := binary.LittleEndian.AppendUint32(nil, 42)
	p = append(p, "resto del testo \xe2\x82"...) // a split euro sign at the end
	id, more, err := decodeNotifyMore(p)
	if err != nil || id != 42 || !utf8.ValidString(more) || !strings.HasPrefix(more, "resto del testo") {
		t.Fatalf("more: %d %q %v", id, more, err)
	}
	long := strings.Repeat("è", 200) // 400 bytes
	r := encodeNotifyReply(5, 1, long)
	if binary.LittleEndian.Uint32(r) != 5 || r[4] != 1 || int(r[5]) != len(r)-6 || len(r)-6 > maxReplyBytes || !utf8.Valid(r[6:]) {
		t.Fatalf("reply payload: len=%d n=%d", len(r), r[5])
	}
	if a := encodeNotifyAction(3, 2); binary.LittleEndian.Uint32(a) != 3 || a[4] != 2 {
		t.Fatal("action payload")
	}
}

func TestAlertStoreByPhoneID(t *testing.T) {
	s := newStateStore(t.TempDir(), "", nil)
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	_ = s.AppendAlert(CachedAlert{Timestamp: t0, Category: "generic", PhoneID: 3, Summary: "old", Actions: []string{"x"}})
	_ = s.AppendAlert(CachedAlert{Timestamp: t0.Add(time.Second), Category: "generic", PhoneID: 3, Summary: "Ciao "})
	if alerts := s.Alerts(); len(alerts) != 1 || alerts[0].Summary != "Ciao " {
		t.Fatalf("a notification posted again replaces the old one, got %+v", alerts)
	}
	if !s.AppendAlertBody(3, "mondo") {
		t.Fatal("body not appended")
	}
	if a, ok := s.AlertByPhoneID(3); !ok || a.Summary != "Ciao mondo" {
		t.Fatalf("got %+v", a)
	}
	_ = s.AppendAlertBody(3, strings.Repeat("x", 3000))
	if a, _ := s.AlertByPhoneID(3); len(a.Summary) > maxAlertBody {
		t.Fatal("body not bounded")
	}
	if !s.RemoveAlertByPhoneID(3) || len(s.Alerts()) != 0 || s.RemoveAlertByPhoneID(3) {
		t.Fatal("removal by phone id")
	}
}

func TestCallActionsByLabel(t *testing.T) {
	cases := []struct {
		actions         []string
		answer, decline int
	}{
		{[]string{"Rifiuta", "Rispondi"}, 1, 0},
		{[]string{"Answer", "Decline"}, 0, 1},
		{[]string{"Hang up"}, -1, 0},
		{[]string{"Ignora", "Accetta videochiamata"}, 1, 0},
		{[]string{"Messaggio?", "Rispondi"}, 1, 0}, // one label known: the other button is the other answer
		{[]string{"A", "B"}, 1, 0}, // unknown words: the dialer's order
	}
	for _, c := range cases {
		a := CachedAlert{Actions: c.actions}
		if ans, dec := a.callActions(); ans != c.answer || dec != c.decline {
			t.Fatalf("%v: got answer=%d decline=%d", c.actions, ans, dec)
		}
	}
}

func TestWrapInCircleFitsTheDisc(t *testing.T) {
	m := newMetrics(456, 456, 1)
	text := strings.Repeat("Una notifica lunga che deve riempire lo schermo rotondo. ", 12)
	lines := wrapInCircle(m, tsBody, text, m.dp(150), m.H-m.dp(40), m.dp(22))
	if len(lines) < 5 {
		t.Fatalf("only %d lines", len(lines))
	}
	for i, ln := range lines {
		if w := m.TextWidth(tsBody, ln.text); w > ln.r.W {
			t.Fatalf("line %d %q is %d px in a %d px row", i, ln.text, w, ln.r.W)
		}
		if ln.r.Y+ln.r.H > m.H-m.dp(40) {
			t.Fatalf("line %d below the limit", i)
		}
	}
	if last := lines[len(lines)-1].text; !strings.HasSuffix(last, "…") {
		t.Fatalf("text left over must end with an ellipsis, got %q", last)
	}
	// The widest line is in the middle of the disc.
	if lines[0].r.W >= lines[len(lines)/2].r.W && lines[len(lines)/2].r.Y < int(m.CY) {
		t.Fatal("rows should widen towards the centre")
	}
}

// fakePhone records what the watch sends to the phone.
type fakePhone struct {
	mu     sync.Mutex
	frames [][2]any
}

func (p *fakePhone) install(t *testing.T) {
	old := phoneSender
	phoneSender = func(*osRuntime) func(uint8, []byte) error {
		return func(kind uint8, payload []byte) error {
			p.mu.Lock()
			p.frames = append(p.frames, [2]any{kind, append([]byte(nil), payload...)})
			p.mu.Unlock()
			return nil
		}
	}
	t.Cleanup(func() { phoneSender = old })
}

func (p *fakePhone) sent() [][2]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][2]any(nil), p.frames...)
}

func TestNotificationPopupSwipeAndTap(t *testing.T) {
	fx := newUIFixture(t, 456)
	a := CachedAlert{Timestamp: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), Category: "generic", Source: "companion:WhatsApp",
		SourceClient: "WhatsApp", Author: "Anna", Summary: strings.Repeat("parole ", 60), PhoneID: 4}
	_ = fx.rt.store.AppendAlert(a)
	fx.ui.ShowNotificationOverlay(a)
	if !fx.snap().OverlayActive {
		t.Fatal("no pop-up")
	}
	// The pop-up stays long enough to read a long text.
	if ttl := overlayTTLFor(fx.ui.overlayTTL, a); ttl <= fx.ui.overlayTTL {
		t.Fatalf("long text keeps the base time: %s", ttl)
	}
	// A sideways swipe throws it away and deletes it.
	fx.drag(200, 228, 420, 232, 120*time.Millisecond)
	for i := 0; i < 40; i++ {
		fx.advance(16 * time.Millisecond)
		fx.ui.mu.Lock()
		fx.ui.stepFrameLocked(fx.ui.clk())
		work := fx.ui.takePostLocked()
		fx.ui.mu.Unlock()
		for _, fn := range work {
			fn()
		}
	}
	if fx.snap().OverlayActive || len(fx.rt.store.Alerts()) != 0 {
		t.Fatalf("swipe should close and delete: overlay=%v alerts=%d", fx.snap().OverlayActive, len(fx.rt.store.Alerts()))
	}
	// A tap opens the notification in full.
	b := a
	b.Timestamp = a.Timestamp.Add(time.Minute)
	_ = fx.rt.store.AppendAlert(b)
	fx.ui.ShowNotificationOverlay(b)
	fx.tap(228, 228)
	s := fx.snap()
	if s.OverlayActive || s.Sheet != sheetNotif || !strings.HasPrefix(fx.ui.navS.sheetRoute, "detail:") {
		t.Fatalf("tap should open the detail: %+v route=%q", s, fx.ui.navS.sheetRoute)
	}
}

func TestNotificationDetailActionsReplyAndSwipe(t *testing.T) {
	fx := newUIFixture(t, 456)
	phone := &fakePhone{}
	phone.install(t)
	a := CachedAlert{Timestamp: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), Category: "generic", Source: "companion:Gmail",
		SourceClient: "Gmail", Author: "Boss", Summary: "Domani alle 9?", PhoneID: 11,
		Actions: []string{"Rispondi", "Archivia"}, ReplyMask: 1}
	_ = fx.rt.store.AppendAlert(a)
	fx.ui.mu.Lock()
	fx.ui.openSheetLocked(sheetNotif, false)
	fx.ui.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, a.Timestamp.UnixNano())
	fx.ui.mu.Unlock()
	if _, _, ok := fx.find("notif-dismiss"); ok {
		t.Fatal("the Dismiss button is gone: a swipe dismisses")
	}
	// The plain action runs on the phone.
	fx.scrollToItem("notif-act-1")
	fx.tapItem("notif-act-1")
	if got := phone.sent(); len(got) != 1 || got[0][0].(uint8) != msgNotifyAction {
		t.Fatalf("archive should send msgNotifyAction, sent %v", got)
	}
	// The reply action opens the quick replies; one of them goes to the phone.
	fx.ui.mu.Lock()
	fx.ui.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, a.Timestamp.UnixNano())
	fx.ui.mu.Unlock()
	fx.scrollToItem("notif-act-0")
	fx.tapItem("notif-act-0")
	if !strings.HasPrefix(fx.ui.navS.sheetRoute, "reply:") {
		t.Fatalf("reply should open quick replies, route %q", fx.ui.navS.sheetRoute)
	}
	fx.button("side", false) // back to the notification, not the list
	if !strings.HasPrefix(fx.ui.navS.sheetRoute, "detail:") {
		t.Fatalf("back from quick replies: route %q", fx.ui.navS.sheetRoute)
	}
	fx.scrollToItem("notif-act-0")
	fx.tapItem("notif-act-0")
	fx.tapItem("reply-0")
	got := phone.sent()
	if len(got) != 2 || got[1][0].(uint8) != msgNotifyReply {
		t.Fatalf("quick reply not sent: %v", got)
	}
	if p := got[1][1].([]byte); binary.LittleEndian.Uint32(p) != 11 || p[4] != 0 || string(p[6:]) != quickReplies(fx.ui.langSnapshot())[0] {
		t.Fatalf("reply payload %q", p)
	}
	// A sideways swipe anywhere on the detail deletes it.
	fx.ui.mu.Lock()
	fx.ui.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, a.Timestamp.UnixNano())
	fx.ui.mu.Unlock()
	fx.ui.Render()
	fx.drag(150, 230, 400, 236, 120*time.Millisecond)
	for i := 0; i < 40; i++ {
		fx.advance(16 * time.Millisecond)
		fx.ui.mu.Lock()
		fx.ui.stepFrameLocked(fx.ui.clk())
		work := fx.ui.takePostLocked()
		fx.ui.mu.Unlock()
		for _, fn := range work {
			fn()
		}
	}
	if len(fx.rt.store.Alerts()) != 0 || fx.ui.navS.sheetRoute != "" {
		t.Fatalf("swipe on the detail should delete it: alerts=%d route=%q", len(fx.rt.store.Alerts()), fx.ui.navS.sheetRoute)
	}
}

func TestIncomingCallAnswerFromWatch(t *testing.T) {
	fx := newUIFixture(t, 456)
	phone := &fakePhone{}
	phone.install(t)
	a := CachedAlert{Timestamp: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), Category: "call", Source: "companion:Telefono",
		SourceClient: "Telefono", Author: "Mamma", Summary: "Chiamata in arrivo", PhoneID: 21, Actions: []string{"Rifiuta", "Rispondi"}}
	_ = fx.rt.store.AppendAlert(a)
	fx.ui.ShowNotificationOverlay(a)
	if !fx.ui.IncomingCallRinging() {
		t.Fatal("call should ring")
	}
	// A swipe does not throw a ringing call away.
	fx.drag(200, 228, 420, 232, 120*time.Millisecond)
	if !fx.ui.IncomingCallRinging() {
		t.Fatal("a swipe must not dismiss a ringing call")
	}
	m := newMetrics(456, 456, fx.ui.theme.TextScale)
	_, ar := incomingCallButtons(m)
	fx.tap(ar.CX(), ar.CY())
	got := phone.sent()
	if len(got) != 1 || got[0][0].(uint8) != msgNotifyAction || got[0][1].([]byte)[4] != 1 {
		t.Fatalf("answer should run action 1 on the phone, sent %v", got)
	}
	if fx.ui.IncomingCallRinging() {
		t.Fatal("answered: no longer ringing")
	}
	// The phone ending the call removes it.
	fx.ui.ShowNotificationOverlay(a)
	if !fx.rt.store.RemoveAlertByPhoneID(21) {
		t.Fatal("remove")
	}
	fx.ui.AlertChanged(21, true)
	if fx.ui.IncomingCallRinging() {
		t.Fatal("a call removed on the phone must stop ringing")
	}
}

func TestCallRingRepeatsWhileRinging(t *testing.T) {
	h := newHapticsManager("/nonexistent", t.TempDir(), t.TempDir(), true, nil)
	sw := h.backend.(*softwareHapticsBackend)
	rings := 3
	h.sleep = func(time.Duration) {}
	h.SetCallRinging(func() bool { rings--; return rings > 0 })
	h.ring()
	sw.mu.Lock()
	n := len(sw.pulses)
	sw.mu.Unlock()
	one := len(patternPulses(HapticCall, 0))
	if n != 3*one {
		t.Fatalf("want 3 call patterns (%d pulses), got %d pulses", 3*one, n)
	}
}

func TestHealthAlertBuzzesThroughDoNotDisturb(t *testing.T) {
	h := newHapticsManager("/nonexistent", t.TempDir(), t.TempDir(), true, nil)
	sw := h.backend.(*softwareHapticsBackend)
	h.sleep = func(time.Duration) {}
	h.SetNotificationGate(func() bool { return true })
	h.HandleBusEvent(OSEvent{Topic: "notification", Type: "comment"})
	h.HandleBusEvent(OSEvent{Topic: "notification", Type: "health"})
	sw.mu.Lock()
	n := len(sw.pulses)
	sw.mu.Unlock()
	if n != len(patternPulses(HapticCall, 0)) {
		t.Fatalf("only the health alert should buzz in Do Not Disturb, pulses=%d", n)
	}
}
