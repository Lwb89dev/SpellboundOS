package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/nostrsigner"
	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip44"
	"github.com/coder/websocket"
)

// bunker is a signer behind a relay on this machine. change spoils what it signs.
func bunker(t *testing.T, user nostr.SecretKey, change func(*nostr.Event), refuse ...string) string {
	t.Helper()
	remote := nostr.Generate()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		var sub, req []json.RawMessage
		for _, into := range []*[]json.RawMessage{&sub, &req} {
			_, raw, err := ws.Read(r.Context())
			if err != nil || json.Unmarshal(raw, into) != nil || len(*into) < 2 {
				t.Error("bad message to the relay")
				return
			}
		}
		var in nostr.Event
		var rpc nostrsigner.Request
		if err := json.Unmarshal(req[1], &in); err != nil {
			t.Error(err)
			return
		}
		key, err := nip44.GenerateConversationKey(in.PubKey, remote)
		if err != nil {
			t.Error(err)
			return
		}
		plain, err := nip44.Decrypt(in.Content, key)
		if err != nil || json.Unmarshal([]byte(plain), &rpc) != nil {
			t.Error("the request did not decrypt")
			return
		}
		result := "ack"
		switch rpc.Method {
		case "get_public_key":
			result = user.Public().Hex()
		case "sign_event":
			var ev nostr.Event
			if err := json.Unmarshal([]byte(rpc.Params[0]), &ev); err != nil {
				t.Error(err)
				return
			}
			change(&ev)
			if err := ev.Sign(user); err != nil {
				t.Error(err)
			}
			result = ev.String()
		}
		answer := nostrsigner.Response{ID: rpc.ID, Result: result}
		if slices.Contains(refuse, rpc.Method) {
			answer.Result, answer.Error = "", "already connected"
		}
		body, _ := json.Marshal(answer)
		cipher, err := nip44.Encrypt(string(body), key)
		if err != nil {
			t.Error(err)
			return
		}
		out := nostr.Event{Kind: 24133, CreatedAt: nostr.Now(), Content: cipher, Tags: nostr.Tags{{"p", in.PubKey.Hex()}}}
		if err := out.Sign(remote); err != nil {
			t.Error(err)
		}
		data, _ := json.Marshal([]any{"EVENT", sub[1], out})
		_ = ws.Write(r.Context(), websocket.MessageText, data)
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(server.Close)
	return "bunker://" + remote.Public().Hex() + "?relay=" + url.QueryEscape(strings.Replace(server.URL, "http:", "ws:", 1)) + "&secret=once"
}

func TestSign(t *testing.T) {
	raw, err := os.ReadFile("../../watchapps/testdata/tea.wasm")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../../sdk/examples/tea/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	wasm, err := watchapps.Pack(raw, manifest)
	if err != nil {
		t.Fatal(err)
	}
	user, from := nostr.Generate(), t.TempDir()
	app, rel, asset, err := watchapps.Events(wasm, watchapps.Listing{Summary: "Tea", Description: "Timer", Repository: "https://codeberg.org/example/tea"}, user.Public(), nostr.Now()-60)
	if err != nil {
		t.Fatal(err)
	}
	for i, ev := range []nostr.Event{app, rel, asset} {
		if err := os.WriteFile(filepath.Join(from, names[i]), []byte(ev.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	same := func(*nostr.Event) {}

	to := filepath.Join(t.TempDir(), "signed")
	second := filepath.Join(t.TempDir(), "second")
	if err := sign(ctx, bunker(t, user, same), nil, from, to, from, second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(second, "app.json")); err != nil {
		t.Fatal(err)
	}
	var got nostr.Event
	data, err := os.ReadFile(filepath.Join(to, "asset.json"))
	if err != nil || json.Unmarshal(data, &got) != nil {
		t.Fatal(err)
	}
	if _, err := watchapps.VerifyAsset(got, wasm); err != nil {
		t.Fatal(err)
	}

	// The answer to connect was lost on another relay: the signer knows us.
	third := filepath.Join(t.TempDir(), "third")
	if err := sign(ctx, bunker(t, user, same, "connect"), nil, from, third); err != nil {
		t.Fatal(err)
	}
	// The address of an earlier run: it does not.
	if err := sign(ctx, bunker(t, user, same, "connect", "get_public_key"), nil, from, filepath.Join(t.TempDir(), "x")); err != errUsedAddress {
		t.Fatal(err)
	}

	for name, address := range map[string]string{
		"another key":  bunker(t, nostr.Generate(), same),
		"another time": bunker(t, user, func(ev *nostr.Event) { ev.CreatedAt++ }),
		"no address":   "nsec1secret",
	} {
		to := filepath.Join(t.TempDir(), "signed")
		err := sign(ctx, address, nil, from, to)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(to); !os.IsNotExist(err) {
			t.Errorf("%s: files were written", name)
		}
	}
}
