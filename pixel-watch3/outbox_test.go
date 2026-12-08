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
	"sync"
	"testing"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip44"
	"github.com/coder/websocket"
)

func TestActionOutboxOfflineQueueNIP46SignAndPublish(t *testing.T) {
	bunkerSK := nostr.Generate()
	bunkerPK := bunkerSK.Public()
	userSK := nostr.Generate()
	userPK := userSK.Public()

	var mu sync.Mutex
	var published []nostr.Event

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
				var ev nostr.Event
				if json.Unmarshal(msg[1], &ev) != nil || !ev.VerifySignature() {
					continue
				}
				if ev.Kind == kindNIP46 {
					ck, _ := nip44.GenerateConversationKey(ev.PubKey, bunkerSK)
					plain, err := nip44.Decrypt(ev.Content, ck)
					if err != nil {
						continue
					}
					var rpc nip46RPCRequest
					if json.Unmarshal([]byte(plain), &rpc) != nil {
						continue
					}
					resp := nip46RPCResponse{ID: rpc.ID}
					if rpc.Method == "sign_event" {
						var draft nostr.Event
						if json.Unmarshal([]byte(rpc.Params[0]), &draft) == nil {
							_ = draft.Sign(userSK)
							raw, _ := json.Marshal(draft)
							resp.Result = string(raw)
						}
					}
					rb, _ := json.Marshal(resp)
					enc, _ := nip44.Encrypt(string(rb), ck)
					reply := nostr.Event{
						Kind:      kindNIP46,
						CreatedAt: nostr.Now(),
						Tags:      nostr.Tags{{"p", ev.PubKey.Hex()}},
						Content:   enc,
					}
					_ = reply.Sign(bunkerSK)
					out, _ := json.Marshal([]any{"EVENT", subID, reply})
					_ = conn.Write(ctx, websocket.MessageText, out)
					continue
				}
				mu.Lock()
				published = append(published, ev)
				mu.Unlock()
				okMsg, _ := json.Marshal([]any{"OK", ev.ID.Hex(), true, ""})
				_ = conn.Write(ctx, websocket.MessageText, okMsg)
			}
		}
	}))
	defer srv.Close()

	relayWS := "ws" + strings.TrimPrefix(srv.URL, "http")
	bunkerURI := fmt.Sprintf("bunker://%s?relay=%s", bunkerPK.Hex(), url.QueryEscape(relayWS))

	rt := newOSRuntime(context.Background(), "")
	rt.privacy.setTestAllowDirectNet(true)
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.signer = newNIP46Manager(rt.store)
	rt.outbox = newActionOutbox(rt)

	// Queue 3 offline actions before relay/signer are even online.
	targetID := strings.Repeat("1", 64)
	targetAuthor := strings.Repeat("2", 64)
	reportID := strings.Repeat("3", 64)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"outbox", "react", targetID, targetAuthor, "+"}, rt); err != nil {
		t.Fatal(err)
	}
	if err := runWithRuntime(&out, []string{"outbox", "reply", targetID, targetAuthor, "gm", "from", "watch"}, rt); err != nil {
		t.Fatal(err)
	}
	if err := runWithRuntime(&out, []string{"outbox", "vote", reportID, "still"}, rt); err != nil {
		t.Fatal(err)
	}

	// Verify persistence across reload.
	reloaded := newActionOutbox(rt)
	if len(reloaded.List()) != 3 {
		t.Fatalf("expected 3 persisted outbox actions, got %d", len(reloaded.List()))
	}
	rt.outbox = reloaded

	// Configure relay + NIP-46 bunker and flush.
	_, err := rt.store.UpdateConfig(func(c *OSConfig) error {
		c.RelayURL = relayWS
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.signer.Pair(bunkerURI); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"outbox", "flush"}, rt); err != nil {
		t.Fatalf("outbox flush failed: %v", err)
	}
	if !strings.Contains(out.String(), "sent=3 remaining=0") {
		t.Fatalf("unexpected flush output: %q", out.String())
	}
	if len(rt.outbox.List()) != 0 {
		t.Fatalf("expected empty outbox after flush, got %d", len(rt.outbox.List()))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(published) != 3 {
		t.Fatalf("expected 3 published signed events, got %d", len(published))
	}
	if published[0].Kind != kindReaction || published[0].PubKey != userPK {
		t.Fatalf("unexpected reaction event: %+v", published[0])
	}
	if published[1].Kind != kindComment || published[1].Content != "gm from watch" {
		t.Fatalf("unexpected reply event: %+v", published[1])
	}
	if published[2].Kind != roadVote || tagValue(published[2].Tags, "status") != "still_there" {
		t.Fatalf("unexpected road vote event: %+v", published[2])
	}
}
