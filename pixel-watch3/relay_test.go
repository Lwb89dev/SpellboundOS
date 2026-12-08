package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestReadRelay(t *testing.T) {
	now := nostr.Timestamp(time.Now().Unix())
	key := nostr.Generate()
	note := nostr.Event{Kind: 1, CreatedAt: now - 60, Content: "Test note"}
	note.Sign(key)
	report := nostr.Event{Kind: roadReport, CreatedAt: now - 2*hour, Content: "Test traffic",
		Tags: nostr.Tags{{"g", "u09tv"}, {"t", "traffic_jam"}, {"expiration", strconv.FormatInt(int64(now+14*day), 10)}},
	}
	report.Sign(key)
	vote := nostr.Event{Kind: roadVote, CreatedAt: now - 120,
		Tags: nostr.Tags{{"e", report.ID.Hex()}, {"status", "still_there"}},
	}
	vote.Sign(nostr.Generate())
	tampered := note
	tampered.Content = "Altered note"
	tampered.SetID() // A valid ID still requires a valid signature.
	otherAuthor := note
	otherAuthor.Content = "Other author"
	otherAuthor.Sign(nostr.Generate())

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var req []json.RawMessage
		if err := wsjson.Read(ctx, conn, &req); err != nil {
			t.Error(err)
			return
		}
		var action, sub string
		var filter nostr.Filter
		if len(req) != 3 || json.Unmarshal(req[0], &action) != nil || action != "REQ" ||
			json.Unmarshal(req[1], &sub) != nil || json.Unmarshal(req[2], &filter) != nil || len(filter.Kinds) != 1 {
			t.Errorf("unexpected subscription: %s", req)
			return
		}
		for _, event := range []nostr.Event{tampered, otherAuthor, note, note, report, vote} {
			if err := wsjson.Write(ctx, conn, []any{"EVENT", sub, event}); err != nil {
				t.Error(err)
				return
			}
		}
		if err := wsjson.Write(ctx, conn, []string{"EOSE", sub}); err != nil {
			t.Error(err)
			return
		}
		var close []string
		if err := wsjson.Read(ctx, conn, &close); err != nil {
			t.Error(err)
		} else if len(close) != 2 || close[0] != "CLOSE" || close[1] != sub {
			t.Errorf("expected CLOSE, got %v", close)
		}
	}))
	defer server.Close()
	relay := "ws" + strings.TrimPrefix(server.URL, "http")

	rt := newOSRuntime(context.Background(), "")
	rt.privacy.setTestAllowDirectNet(true)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"feed", relay, note.PubKey.Hex()}, rt); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "Test note") != 1 ||
		strings.Contains(out.String(), "Altered note") || strings.Contains(out.String(), "Other author") {
		t.Fatalf("unexpected notes: %s", &out)
	}
	out.Reset()
	if err := runWithRuntime(&out, []string{"road", relay, "u09tv"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "traffic_jam") {
		t.Fatalf("expected the vote to extend the road report: %s", &out)
	}
	denial := vote
	denial.CreatedAt++
	denial.Tags = nostr.Tags{{"e", report.ID.Hex()}, {"status", "no_longer_there"}}
	if activeUntil(report, []nostr.Event{vote, denial}, now) > now {
		t.Fatal("expected the latest denial to hide the report")
	}
}
