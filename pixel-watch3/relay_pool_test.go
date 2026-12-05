//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
)

func startTestNostrRelay(t *testing.T, events []nostr.Event, acceptPublish bool) (*httptest.Server, *[]nostr.Event, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var published []nostr.Event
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
			switch verb {
			case "REQ":
				var subID string
				_ = json.Unmarshal(msg[1], &subID)
				for _, ev := range events {
					raw, _ := json.Marshal([]any{"EVENT", subID, ev})
					_ = conn.Write(ctx, websocket.MessageText, raw)
				}
				eose, _ := json.Marshal([]any{"EOSE", subID})
				_ = conn.Write(ctx, websocket.MessageText, eose)
			case "EVENT":
				var ev nostr.Event
				if json.Unmarshal(msg[1], &ev) == nil {
					if acceptPublish {
						mu.Lock()
						published = append(published, ev)
						mu.Unlock()
					}
					okMsg, _ := json.Marshal([]any{"OK", ev.ID.Hex(), acceptPublish, ""})
					_ = conn.Write(ctx, websocket.MessageText, okMsg)
				}
			}
		}
	}))
	return srv, &published, &mu
}

func TestRelayPoolFanoutDedupFallbackAndPublish(t *testing.T) {
	sk := nostr.Generate()
	pk := sk.Public()
	now := nostr.Timestamp(time.Now().Unix())

	ev1 := nostr.Event{Kind: 1, CreatedAt: now - 20, Content: "note one"}
	_ = ev1.Sign(sk)
	ev2 := nostr.Event{Kind: 1, CreatedAt: now - 10, Content: "note two"}
	_ = ev2.Sign(sk)

	// Relay A has ev1+ev2; Relay B has ev2 (duplicate) and accepts publish; Relay C is unreachable.
	srvA, pubA, muA := startTestNostrRelay(t, []nostr.Event{ev1, ev2}, false)
	defer srvA.Close()
	srvB, pubB, muB := startTestNostrRelay(t, []nostr.Event{ev2}, true)
	defer srvB.Close()

	urlA := "ws" + strings.TrimPrefix(srvA.URL, "http")
	urlB := "ws" + strings.TrimPrefix(srvB.URL, "http")
	urlDead := "ws://127.0.0.1:1"

	pool := newRelayPool()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	merged, err := pool.Query(ctx, []string{urlA, urlB, urlDead}, nostr.Filter{
		Authors: []nostr.PubKey{pk},
		Kinds:   []nostr.Kind{1},
		Until:   now,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("pool.Query failed despite 2 healthy relays: %v", err)
	}
	if len(merged) != 2 || merged[0].ID != ev2.ID || merged[1].ID != ev1.ID {
		t.Fatalf("expected 2 deduplicated newest-first events, got %d", len(merged))
	}

	// Publish succeeds because Relay B accepts even though Relay A rejects and Relay C is dead.
	accepted, err := pool.Publish(ctx, []string{urlA, urlB, urlDead}, ev2)
	if err != nil || accepted != 1 {
		t.Fatalf("expected 1 accepted publish, got accepted=%d err=%v", accepted, err)
	}
	muA.Lock()
	muB.Lock()
	if len(*pubA) != 0 || len(*pubB) != 1 {
		t.Fatalf("unexpected publish counts: A=%d B=%d", len(*pubA), len(*pubB))
	}
	muB.Unlock()
	muA.Unlock()

	// Verify CLI add/list/health/remove.
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.relays = pool

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"relay", "add", urlA}, rt); err != nil {
		t.Fatal(err)
	}
	if err := runWithRuntime(&out, []string{"relay", "add", urlB}, rt); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWithRuntime(&out, []string{"relay", "health"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), urlB) || !strings.Contains(out.String(), urlDead) {
		t.Fatalf("unexpected relay health output:\n%s", out.String())
	}
	if err := runWithRuntime(&out, []string{"relay", "remove", urlA}, rt); err != nil {
		t.Fatal(err)
	}
	if got := configuredRelays(rt.store.Config()); len(got) != 1 || got[0] != urlB {
		t.Fatalf("expected only urlB remaining, got %v", got)
	}
}
