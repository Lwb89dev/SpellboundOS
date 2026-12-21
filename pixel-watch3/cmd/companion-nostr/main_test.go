package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/nostrsigner"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
	"fiatjaf.com/nostr/nip44"
	"github.com/coder/websocket"
)

func newChallenge(pk nostr.PubKey) string {
	return fmt.Sprintf(`{"pubkey":"%s","kind":20000,"created_at":1796400000,"tags":[],"content":"SpellboundFit local check test"}`, pk.Hex())
}

func TestLocalIdentityAndSignature(t *testing.T) {
	key := nostr.Generate()
	ctx := context.Background()
	for name, req := range map[string]request{
		"npub": {Operation: "public", Value: nip19.EncodeNpub(key.Public())},
		"hex":  {Operation: "public", Value: key.Public().Hex()},
	} {
		got := run(ctx, req, nil)
		if got.Pubkey != key.Public().Hex() || len(got.Npub) != 63 || len(got.Session) > 0 {
			t.Fatalf("%s login did not resolve expected public identity", name)
		}
	}
	// A private key is no way to sign in, not even in the field for the public one.
	for _, operation := range []string{"secret", "public"} {
		if got := run(ctx, request{Operation: operation, Value: nip19.EncodeNsec(key)}, nil); got.Error == "" || got.Pubkey != "" {
			t.Fatalf("%s took a private key", operation)
		}
	}
	badKeys := []string{nip19.EncodeNpub(key.Public()), nip19.EncodeNsec(nostr.SecretKey{}),
		nip19.EncodeNsec(nostr.MustSecretKeyFromHex(strings.Repeat("ff", 32)))}
	for _, bad := range badKeys {
		if got := run(ctx, request{Operation: "sign_local", Value: bad, Event: newChallenge(key.Public())}, nil); got.Error != "sign_failed" {
			t.Fatal("signed with an invalid key")
		}
	}
	challenge := newChallenge(key.Public())
	result := run(ctx, request{Operation: "sign_local", Value: nip19.EncodeNsec(key), Event: challenge}, nil)
	if result.Event == "" {
		t.Fatalf("signature failed: %s", result.Error)
	}
	if verified := run(ctx, request{Operation: "verify", Value: result.Event, Event: challenge}, nil); verified.Event == "" {
		t.Fatal("valid signer response was rejected")
	}
	if verified := run(ctx, request{Operation: "verify", Value: result.Event,
		Event: strings.Replace(challenge, "check test", "check other", 1)}, nil); verified.Error == "" {
		t.Fatal("signature for a different challenge was accepted")
	}
}

func TestBunkerIdentityThroughEncryptedRelay(t *testing.T) {
	remote, user := nostr.Generate(), nostr.Generate()
	relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		read := func() []json.RawMessage {
			_, raw, err := ws.Read(ctx)
			var decoded []json.RawMessage
			if err != nil || json.Unmarshal(raw, &decoded) != nil || len(decoded) < 2 {
				return nil
			}
			return decoded
		}
		sub, req := read(), read()
		if sub == nil || req == nil {
			t.Error("did not receive subscription and NIP-46 event")
			return
		}
		var incoming nostr.Event
		if err := json.Unmarshal(req[1], &incoming); err != nil || !incoming.CheckID() ||
			!incoming.VerifySignature() || incoming.Kind != 24133 {
			t.Error("client sent an invalid signed event")
			return
		}
		key, err := nip44.GenerateConversationKey(incoming.PubKey, remote)
		if err != nil {
			t.Error(err)
			return
		}
		plain, err := nip44.Decrypt(incoming.Content, key)
		var rpc nostrsigner.Request
		if err != nil || json.Unmarshal([]byte(plain), &rpc) != nil {
			t.Error("client request did not decrypt")
			return
		}
		result := ""
		switch rpc.Method {
		case "connect":
			if len(rpc.Params) != 4 || rpc.Params[0] != remote.Public().Hex() || rpc.Params[1] != "single-use" {
				t.Error("unexpected connect parameters")
				return
			}
			result = "ack"
		case "get_public_key":
			result = user.Public().Hex()
		case "switch_relays":
			result = "null"
		case "sign_event":
			var event nostr.Event
			if len(rpc.Params) != 1 || json.Unmarshal([]byte(rpc.Params[0]), &event) != nil || event.Sign(user) != nil {
				t.Error("invalid signing challenge")
				return
			}
			result = event.String()
		default:
			t.Errorf("unexpected method %s", rpc.Method)
			return
		}
		send := func(id, result, detail string, recipient nostr.PubKey) {
			body, _ := json.Marshal(nostrsigner.Response{ID: id, Result: result, Error: detail})
			cipher, err := nip44.Encrypt(string(body), key)
			if err != nil {
				t.Error(err)
				return
			}
			event := nostr.Event{Kind: 24133, CreatedAt: nostr.Now(), Content: cipher,
				Tags: nostr.Tags{{"p", recipient.Hex()}}}
			if err := event.Sign(remote); err != nil {
				t.Error(err)
				return
			}
			data, _ := json.Marshal([]any{"EVENT", sub[1], event})
			if err := ws.Write(ctx, websocket.MessageText, data); err != nil {
				t.Error(err)
			}
		}
		if rpc.Method == "connect" {
			send(rpc.ID, "auth_url", "https://example.test/approval", user.Public()) // wrong recipient
			send("unrelated", "auth_url", "https://example.test/approval", incoming.PubKey)
			send(rpc.ID, "auth_url", "https://example.test/approval", incoming.PubKey)
		}
		send(rpc.ID, result, "", incoming.PubKey)
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer relay.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: relay.Certificate().Raw})
	file := filepath.Join(t.TempDir(), "relay-ca.pem")
	if err := os.WriteFile(file, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", file)
	bunker := "bunker://" + remote.Public().Hex() + "?relay=" +
		url.QueryEscape(strings.Replace(relay.URL, "https:", "wss:", 1)) + "&secret=single-use"
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var approvals []string
	login := run(ctx, request{Operation: "connect", Value: bunker}, func(address string) {
		approvals = append(approvals, address)
	})
	if login.Pubkey != user.Public().Hex() || len(login.Session) == 0 ||
		len(approvals) != 1 || approvals[0] != "https://example.test/approval" {
		t.Fatalf("login did not resolve account and matched auth request: %s (approval count %d)", login.Error, len(approvals))
	}
	if strings.Contains(string(login.Session), "single-use") {
		t.Fatal("single-use connection token was retained")
	}
	signed := run(ctx, request{Operation: "sign_remote", Session: login.Session, Event: newChallenge(user.Public())}, nil)
	if signed.Event == "" {
		t.Fatalf("remote signature failed: %s", signed.Error)
	}
}
