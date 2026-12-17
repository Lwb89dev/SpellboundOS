package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
)

func profileEvent(t *testing.T, key nostr.SecretKey, at nostr.Timestamp, content string) nostr.Event {
	t.Helper()
	ev := nostr.Event{Kind: nostr.KindProfileMetadata, CreatedAt: at, Content: content}
	if err := ev.Sign(key); err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestReadProfileNames(t *testing.T) {
	key := nostr.Generate()
	for content, want := range map[string]profile{
		`{"name":"luna","display_name":"Luna Park"}`: {Name: "Luna Park", Handle: "luna"},
		`{"name":"luna","display_name":"luna"}`:      {Name: "luna"},
		`{"name":" luna\n","display_name":""}`:       {Name: "luna"},
		`{"display_name":"Luna"}`:                    {Name: "Luna"},
		`{"name":7,"picture":{"a":1}}`:               {},
		"{\"name\":\"lu‮na\"}":                       {Name: "luna"},
	} {
		if got, err := readProfile(key.Public(), profileEvent(t, key, 10, content)); err != nil || got != want {
			t.Errorf("%s: %+v, %v", content, got, err)
		}
	}
	long, err := readProfile(key.Public(), profileEvent(t, key, 10, `{"name":"`+strings.Repeat("a", 500)+`"}`))
	if err != nil || len([]rune(long.Name)) > 61 {
		t.Errorf("long name: %d, %v", len(long.Name), err)
	}
	forged := profileEvent(t, key, 10, `{"name":"luna"}`)
	forged.Content = `{"name":"mallory"}`
	for name, ev := range map[string]nostr.Event{
		"changed after signing": forged,
		"another account":       profileEvent(t, nostr.Generate(), 10, `{"name":"mallory"}`),
		"not JSON":              profileEvent(t, key, 10, "luna"),
	} {
		if got, err := readProfile(key.Public(), ev); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
}

func TestFindProfileTakesTheNewestTrueOne(t *testing.T) {
	key := nostr.Generate()
	stale := profileEvent(t, key, 10, `{"name":"old"}`)
	fresh := profileEvent(t, key, 20, `{"name":"new"}`)
	forged := profileEvent(t, key, 30, `{"name":"luna"}`)
	forged.Content = `{"name":"mallory"}`
	events := []nostr.Event{fresh, stale, forged}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, raw, err := ws.Read(ctx)
		var req []json.RawMessage
		if err != nil || json.Unmarshal(raw, &req) != nil || len(req) != 3 || !strings.Contains(string(raw), key.Public().Hex()) {
			t.Errorf("unexpected question: %s", raw)
			return
		}
		send := func(v ...any) {
			data, _ := json.Marshal(v)
			_ = ws.Write(ctx, websocket.MessageText, data)
		}
		if r.URL.Path != "/empty" {
			for _, ev := range events {
				send("EVENT", req[1], ev)
			}
		}
		send("EOSE", req[1])
		_, _, _ = ws.Read(ctx) // until the phone hangs up
	}))
	t.Cleanup(server.Close)
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", file)
	base := "wss" + strings.TrimPrefix(server.URL, "https")
	const dead = "wss://127.0.0.1:1"
	ask := func(value string, relays ...string) response {
		return run(context.Background(), request{Operation: "profile", Value: value, Relays: relays}, nil)
	}
	if got := ask(key.Public().Hex(), dead, base); got.Error != "" || got.Profile == nil || got.Profile.Name != "new" {
		t.Errorf("got %+v, %+v", got, got.Profile)
	}
	if got := ask(key.Public().Hex(), base+"/empty"); got.Error != "" || got.Profile == nil || got.Profile.Name != "" {
		t.Errorf("an account without a profile: %+v", got)
	}
	if got := ask(key.Public().Hex(), dead); got.Error != "relays_unreachable" || got.Profile != nil {
		t.Errorf("no relay: %+v", got)
	}
	if got := ask("npub1x", base); got.Error != "invalid_public" {
		t.Errorf("bad key: %+v", got)
	}
	if got := ask(key.Public().Hex(), "ws://example.org"); got.Error != "bad_relays" {
		t.Errorf("bad relay: %+v", got)
	}
}
