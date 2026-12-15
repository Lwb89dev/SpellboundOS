//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"testing"
)

func appendLenStr(dst []byte, s string) []byte {
	dst = append(dst, byte(len(s)))
	return append(dst, s...)
}

func TestCompanionBridgeNotifyNavAndCallFlow(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "92", "Charging", "1")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.ui = newWatchUIShell(rt)
	rt.wireSubsystems()

	bridge := newOSWatchBridge(rt, false)

	// 1. Live battery status reflected from PowerManager
	st := bridge.status()
	if st.battery != 92 || st.charging != 1 {
		t.Fatalf("expected battery=92 charging=1, got %d / %d", st.battery, st.charging)
	}

	// 2. PROTO_NOTIFY_POST with Nostr zap trailer (category=3, sats=42000)
	var payload []byte
	payload = binary.LittleEndian.AppendUint32(payload, 77)
	payload = binary.LittleEndian.AppendUint32(payload, 1796400100)
	payload = appendLenStr(payload, "Outkast")
	payload = appendLenStr(payload, "satoshi")
	payload = appendLenStr(payload, "zapped your note for 42000 sats")
	payload = append(payload, 1) // 1 action
	payload = appendLenStr(payload, "Reply")
	payload = append(payload, 3) // NOTIFY_CAT_ZAP
	payload = binary.LittleEndian.AppendUint32(payload, 42000)

	reply := dispatchControl(bridge, controlFrame{kind: msgNotifyPost, seq: 1, payload: payload})
	if reply.kind != msgAck {
		t.Fatalf("expected ACK for zap notify, got 0x%02x", reply.kind)
	}
	alerts := rt.store.Alerts()
	if len(alerts) != 1 || alerts[0].Category != "zap" || alerts[0].Sats != 42000 || alerts[0].Author != "satoshi" {
		t.Fatalf("unexpected cached alert from companion: %+v", alerts)
	}
	if snap := rt.ui.Snapshot(); !snap.OverlayActive || snap.OverlayKind != "zap" {
		t.Fatalf("expected zap overlay on UI shell, got %+v", snap)
	}

	// The rest of a long body is appended to the same alert.
	more := append(binary.LittleEndian.AppendUint32(nil, 77), " (more)"...)
	reply = dispatchControl(bridge, controlFrame{kind: msgNotifyMore, seq: 2, payload: more})
	if a := rt.store.Alerts(); reply.kind != msgAck || len(a) != 1 || a[0].Summary != "zapped your note for 42000 sats (more)" {
		t.Fatalf("notify-more reply=0x%02x alerts=%+v", reply.kind, a)
	}
	// Dismissed on the phone: the alert leaves the watch too.
	dismissPayload := binary.LittleEndian.AppendUint32(nil, 77)
	reply = dispatchControl(bridge, controlFrame{kind: msgNotifyDismiss, seq: 2, payload: dismissPayload})
	if reply.kind != msgAck || len(rt.store.Alerts()) != 0 {
		t.Fatalf("unexpected dismiss reply=0x%02x alerts=%d", reply.kind, len(rt.store.Alerts()))
	}

	// 3. PROTO_NAV_UPDATE -> activates Roadstr screen on watch UI
	var navPayload []byte
	navPayload = append(navPayload, 6) // NAV_RIGHT
	navPayload = append(navPayload, 0) // exit
	navPayload = binary.LittleEndian.AppendUint32(navPayload, 250)
	navPayload = binary.LittleEndian.AppendUint16(navPayload, 8)
	navPayload = appendLenStr(navPayload, "Via Garibaldi")
	navPayload = appendLenStr(navPayload, "Corso Italia")

	reply = dispatchControl(bridge, controlFrame{kind: msgNavUpdate, seq: 3, payload: navPayload})
	if reply.kind != msgAck {
		t.Fatalf("expected ACK for nav update, got 0x%02x", reply.kind)
	}
	if snap := rt.ui.Snapshot(); !snap.NavActive || snap.Screen != "road" {
		t.Fatalf("expected active nav on road screen, got %+v", snap)
	}

	// Clear nav
	reply = dispatchControl(bridge, controlFrame{kind: msgNavClear, seq: 4})
	if reply.kind != msgAck || rt.ui.Snapshot().NavActive {
		t.Fatalf("expected nav cleared, reply=0x%02x nav=%v", reply.kind, rt.ui.Snapshot().NavActive)
	}

	// 4. PROTO_CALL_STATE -> ringing call overlay, then idle clears it
	var callPayload []byte
	callPayload = append(callPayload, 1) // CALL_RINGING
	callPayload = appendLenStr(callPayload, "Giulia")
	callPayload = appendLenStr(callPayload, "+39123456")
	reply = dispatchControl(bridge, controlFrame{kind: msgCallState, seq: 5, payload: callPayload})
	if reply.kind != msgAck {
		t.Fatalf("expected ACK for call ringing, got 0x%02x", reply.kind)
	}
	if snap := rt.ui.Snapshot(); !snap.OverlayActive || snap.OverlayKind != "call" || snap.CallState != "ringing" {
		t.Fatalf("expected ringing call overlay, got %+v", snap)
	}

	var idlePayload []byte
	idlePayload = append(idlePayload, 0)
	idlePayload = appendLenStr(idlePayload, "")
	idlePayload = appendLenStr(idlePayload, "")
	reply = dispatchControl(bridge, controlFrame{kind: msgCallState, seq: 6, payload: idlePayload})
	if reply.kind != msgAck || rt.ui.Snapshot().OverlayActive {
		t.Fatalf("expected call overlay cleared on idle")
	}

	// 5. Malformed notify frame returns NACK
	bad := dispatchControl(bridge, controlFrame{kind: msgNotifyPost, seq: 7, payload: []byte{1, 2, 3}})
	if bad.kind != msgNack {
		t.Fatalf("expected NACK for truncated notify frame, got 0x%02x", bad.kind)
	}
}
