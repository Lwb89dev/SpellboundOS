//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip44"
	"github.com/coder/websocket"
)

func TestNIP46RemoteSignerEndToEnd(t *testing.T) {
	bunkerSK := nostr.Generate()
	bunkerPK := bunkerSK.Public()
	userSK := nostr.Generate()
	userPK := userSK.Public()

	// Start a local mock relay acting as a NIP-46 remote bunker.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		var subID string
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var msg []json.RawMessage
			if json.Unmarshal(data, &msg) != nil || len(msg) < 2 {
				continue
			}
			var verb string
			_ = json.Unmarshal(msg[0], &verb)
			switch verb {
			case "REQ":
				_ = json.Unmarshal(msg[1], &subID)
			case "EVENT":
				var reqEv nostr.Event
				if json.Unmarshal(msg[1], &reqEv) != nil || !reqEv.VerifySignature() {
					continue
				}
				ck, err := nip44.GenerateConversationKey(reqEv.PubKey, bunkerSK)
				if err != nil {
					continue
				}
				plain, err := nip44.Decrypt(reqEv.Content, ck)
				if err != nil {
					continue
				}
				var rpc nip46RPCRequest
				if json.Unmarshal([]byte(plain), &rpc) != nil {
					continue
				}
				resp := nip46RPCResponse{ID: rpc.ID}
				switch rpc.Method {
				case "connect":
					if len(rpc.Params) >= 2 && rpc.Params[1] == "watch-secret" {
						resp.Result = "ack"
					} else {
						resp.Error = "bad secret"
					}
				case "ping":
					resp.Result = "pong"
				case "get_public_key":
					resp.Result = userPK.Hex()
				case "sign_event":
					var draft nostr.Event
					if json.Unmarshal([]byte(rpc.Params[0]), &draft) == nil {
						_ = draft.Sign(userSK)
						raw, _ := json.Marshal(draft)
						resp.Result = string(raw)
					}
				}
				respBytes, _ := json.Marshal(resp)
				enc, _ := nip44.Encrypt(string(respBytes), ck)
				replyEv := nostr.Event{
					Kind:      kindNIP46,
					CreatedAt: nostr.Now(),
					Tags:      nostr.Tags{{"p", reqEv.PubKey.Hex()}},
					Content:   enc,
				}
				_ = replyEv.Sign(bunkerSK)
				out, _ := json.Marshal([]any{"EVENT", subID, replyEv})
				_ = conn.Write(ctx, websocket.MessageText, out)
			}
		}
	}))
	defer srv.Close()

	relayWS := "ws" + strings.TrimPrefix(srv.URL, "http")
	bunkerURI := fmt.Sprintf("bunker://%s?relay=%s&secret=watch-secret", bunkerPK.Hex(), url.QueryEscape(relayWS))

	store := newStateStore(t.TempDir(), "", nil)
	mgr := newNIP46Manager(store)

	st, err := mgr.Pair(bunkerURI)
	if err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	if !st.Configured || st.RemotePubKeyHex != bunkerPK.Hex() {
		t.Fatalf("unexpected signer status: %+v", st)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if res, err := mgr.Connect(ctx); err != nil || res != "ack" {
		t.Fatalf("Connect failed: res=%q err=%v", res, err)
	}
	if res, err := mgr.Ping(ctx); err != nil || res != "pong" {
		t.Fatalf("Ping failed: res=%q err=%v", res, err)
	}
	gotPub, err := mgr.GetPublicKey(ctx)
	if err != nil || gotPub != userPK {
		t.Fatalf("GetPublicKey mismatch: got=%s want=%s err=%v", gotPub.Hex(), userPK.Hex(), err)
	}

	// Sign a Kind 7 reaction and a Kind 1316 Roadstr vote remotely (user nsec never touched the watch!).
	reaction, err := mgr.SignReaction(ctx, strings.Repeat("a", 64), strings.Repeat("b", 64), "+")
	if err != nil || reaction.Kind != kindReaction || reaction.PubKey != userPK || !reaction.VerifySignature() {
		t.Fatalf("SignReaction failed: ev=%+v err=%v", reaction, err)
	}
	voteEv, err := mgr.SignRoadVote(ctx, strings.Repeat("c", 64), true)
	if err != nil || voteEv.Kind != roadVote || tagValue(voteEv.Tags, "status") != "still_there" || !voteEv.VerifySignature() {
		t.Fatalf("SignRoadVote failed: ev=%+v err=%v", voteEv, err)
	}

	// Reload from disk to verify persistence of client keypair & user pubkey.
	reloaded := newNIP46Manager(store)
	rst := reloaded.Status()
	if !rst.Configured || rst.ClientPubKeyHex != st.ClientPubKeyHex || rst.UserPubKeyHex != userPK.Hex() {
		t.Fatalf("reloaded signer state mismatch: %+v", rst)
	}
}

func TestNostrSyncServicePollsDedupsAndUpdatesUI(t *testing.T) {
	outkastSK := nostr.Generate()
	outkastPK := outkastSK.Public()
	senderSK := nostr.Generate()
	now := nostr.Timestamp(time.Now().Unix())

	// Signed NIP-57 zap targeting Outkast with matching BOLT11 invoice + kind 9734 description
	zapReq := fmt.Sprintf(`{"kind":9734,"tags":[["amount","21000000"],["p","%s"]],"content":"great work"}`, outkastPK.Hex())
	zapEv := nostr.Event{
		Kind:      kindZap,
		CreatedAt: now - 5,
		Tags:      nostr.Tags{{"p", outkastPK.Hex()}, {"bolt11", "lnbc210u1p0testqqqqqq"}, {"description", zapReq}},
	}
	_ = zapEv.Sign(senderSK)

	// Signed Roadstr police report + still_there vote
	reportEv := nostr.Event{
		Kind:      roadReport,
		CreatedAt: now - 60,
		Tags: nostr.Tags{
			{"t", "police"},
			{"g", "u09tv"},
			{"expiration", fmt.Sprintf("%d", now+7200)},
		},
		Content: "checkpoint eastbound",
	}
	_ = reportEv.Sign(senderSK)

	voteEv := nostr.Event{
		Kind:      roadVote,
		CreatedAt: now - 10,
		Tags:      nostr.Tags{{"e", reportEv.ID.Hex()}, {"status", "still_there"}},
	}
	_ = voteEv.Sign(outkastSK)

	allEvents := []nostr.Event{zapEv, reportEv, voteEv}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var msg []json.RawMessage
			if json.Unmarshal(data, &msg) != nil || len(msg) < 2 {
				continue
			}
			var verb string
			_ = json.Unmarshal(msg[0], &verb)
			if verb == "REQ" {
				var subID string
				_ = json.Unmarshal(msg[1], &subID)
				for _, ev := range allEvents {
					raw, _ := json.Marshal([]any{"EVENT", subID, ev})
					_ = conn.Write(ctx, websocket.MessageText, raw)
				}
				eose, _ := json.Marshal([]any{"EOSE", subID})
				_ = conn.Write(ctx, websocket.MessageText, eose)
			}
		}
	}))
	defer srv.Close()

	relayWS := "ws" + strings.TrimPrefix(srv.URL, "http")
	psDir, blDir := makeFakeSysfsPower(t, "88", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.privacy.setTestAllowDirectNet(true)
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.ui = newWatchUIShell(rt)
	rt.sync = newNostrSyncService(rt, time.Minute)
	rt.wireSubsystems()

	_, err := rt.store.UpdateConfig(func(c *OSConfig) error {
		c.RelayURL = relayWS
		c.Identities = []string{"Outkast=" + outkastPK.Hex()}
		c.Geohashes = []string{"u09tv"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// First sync: ingests zap (21000 sats) + 1 active road report.
	if err := rt.sync.SyncOnce(ctx); err != nil {
		t.Fatalf("first SyncOnce failed: %v", err)
	}
	if len(rt.power.Snapshot().WakeLocks) != 0 {
		t.Fatalf("wake lock leaked after SyncOnce: %+v", rt.power.Snapshot().WakeLocks)
	}
	alerts := rt.store.Alerts()
	if len(alerts) != 1 || alerts[0].Category != "zap" || alerts[0].Sats != 21000 {
		t.Fatalf("expected 1 cached 21000-sat zap alert, got %+v", alerts)
	}
	if rt.ui.Snapshot().RoadCount != 1 {
		t.Fatalf("expected 1 active road report on UI, got %d", rt.ui.Snapshot().RoadCount)
	}

	// Second sync: deduplicates the already-seen zap!
	if err := rt.sync.SyncOnce(ctx); err != nil {
		t.Fatalf("second SyncOnce failed: %v", err)
	}
	if len(rt.store.Alerts()) != 1 {
		t.Fatalf("expected zap to be deduplicated, got %d alerts", len(rt.store.Alerts()))
	}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"sync", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "count=2") || !strings.Contains(out.String(), "road_active=1") {
		t.Fatalf("unexpected sync status output: %q", out.String())
	}
}
