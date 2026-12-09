package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestWatchNotifications(t *testing.T) {
	now := nostr.Timestamp(time.Now().Unix())
	outkast := nostr.Generate()
	mialuna := nostr.Generate()
	outkastPub := outkast.Public().Hex()
	mialunaPub := mialuna.Public().Hex()

	comment := nostr.Event{Kind: kindComment, CreatedAt: now - 30, Content: "Bel lavoro!",
		Tags: nostr.Tags{{"e", "deadbeef"}, {"p", outkastPub}}}
	comment.Sign(nostr.Generate())

	like := nostr.Event{Kind: kindReaction, CreatedAt: now - 20, Content: "+",
		Tags: nostr.Tags{{"e", "cafebabe"}, {"p", mialunaPub}}}
	like.Sign(nostr.Generate())

	// NIP-57 zap receipt: the amount lives in the embedded zap-request description.
	zapRequest := map[string]any{
		"kind":    9734,
		"content": "grazie per la nota",
		"tags":    [][]string{{"amount", "21000000"}, {"p", outkastPub}},
	}
	desc, _ := json.Marshal(zapRequest)
	zap := nostr.Event{Kind: kindZap, CreatedAt: now - 10, Content: "",
		Tags: nostr.Tags{{"p", outkastPub}, {"bolt11", "lnbc210u1p0testqqqqqq"}, {"description", string(desc)}}}
	zap.Sign(nostr.Generate())

	// Noise that must be dropped: targets an untracked key, and a forged comment.
	stranger := nostr.Event{Kind: kindComment, CreatedAt: now - 5, Content: "not for us",
		Tags: nostr.Tags{{"p", nostr.Generate().Public().Hex()}}}
	stranger.Sign(nostr.Generate())
	forged := comment
	forged.Content = "forged reply"
	forged.SetID() // valid id, but the signature no longer matches the content

	var gotFilters int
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
		gotFilters = len(req) - 2 // ["REQ", sub, filter...]
		var action, sub string
		if json.Unmarshal(req[0], &action) != nil || action != "REQ" || json.Unmarshal(req[1], &sub) != nil {
			t.Errorf("unexpected subscription: %s", req)
			return
		}
		for _, event := range []nostr.Event{forged, stranger, comment, like, zap} {
			if err := wsjson.Write(ctx, conn, []any{"EVENT", sub, event}); err != nil {
				t.Error(err)
				return
			}
		}
		if err := wsjson.Write(ctx, conn, []string{"EOSE", sub}); err != nil {
			t.Error(err)
		}
		var closeMsg []string
		_ = wsjson.Read(ctx, conn, &closeMsg)
	}))
	defer server.Close()
	relay := "ws" + strings.TrimPrefix(server.URL, "http")

	ids, err := parseIdentities([]string{"Outkast=" + outkastPub, "Mialuna=" + mialunaPub})
	if err != nil {
		t.Fatal(err)
	}
	items, err := watchNotifications(context.Background(), relay, ids, now)
	if err != nil {
		t.Fatal(err)
	}
	if gotFilters != 3 {
		t.Fatalf("expected one multiplexed REQ with 3 filters, saw %d", gotFilters)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 verified interactions, got %d: %+v", len(items), items)
	}
	// Newest first: zap, like, comment.
	if items[0].category != notifZap || items[0].amount != 21000 || items[0].amountMsat != 21000000 ||
		items[0].verification != VerifyVerifiedProtocol || items[0].source != "Outkast" {
		t.Fatalf("unexpected zap: %+v", items[0])
	}
	if items[1].category != notifLike || items[1].content != "+" || items[1].source != "Mialuna" {
		t.Fatalf("unexpected like: %+v", items[1])
	}
	if items[2].category != notifComment || items[2].source != "Outkast" ||
		!strings.Contains(items[2].content, "Bel lavoro") {
		t.Fatalf("unexpected comment: %+v", items[2])
	}

	var buf bytes.Buffer
	showNotifications(&buf, items)
	rendered := buf.String()
	for _, want := range []string{"Zap 21000 sats", "on Outkast", "Like + from", "on Mialuna", "Comment from"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("console output missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "forged") || strings.Contains(rendered, "not for us") {
		t.Fatalf("noise leaked into output:\n%s", rendered)
	}
}

func TestParseIdentitiesRejectsBadKey(t *testing.T) {
	if _, err := parseIdentities([]string{"Outkast=not-a-key"}); err == nil {
		t.Fatal("expected a parse error for a malformed npub")
	}
	ids, err := parseIdentities([]string{nostr.Generate().Public().Hex()})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || len(ids[0].label) != 8 {
		t.Fatalf("a bare key should keep an 8-char hex label, got %+v", ids)
	}
	_ = fmt.Sprint(ids)
}

func TestNIP57Bolt11AndZapVerification(t *testing.T) {
	// 1. BOLT11 amount parser vectors
	cases := []struct {
		inv  string
		want uint64
		ok   bool
	}{
		{"lnbc210u1p0testqqqqqq", 21_000_000, true},
		{"lnbc1m1p0testqqqqqq", 100_000_000, true},
		{"lnbc100n1p0testqqqqqq", 10_000, true},
		{"lnbc21000p1p0testqqqqqq", 2_100, true},
		{"lntb11p0testqqqqqq", 100_000_000_000, true},
		{"lnbc1p0testqqqqqq", 0, false},       // amountless
		{"lnbc210u1p...", 0, false},          // invalid bech32 characters
		{"lnbc21p1p0testqqqqqq", 0, false},   // sub-msat pico value
		{"notaninvoice", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseBolt11AmountMsat(tc.inv)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseBolt11AmountMsat(%q) = (%d, %v), want (%d, %v)", tc.inv, got, ok, tc.want, tc.ok)
		}
	}

	recipient := nostr.Generate().Public().Hex()
	zapperSK := nostr.Generate()
	zapperPK := zapperSK.Public()
	senderPK := nostr.Generate().Public()

	makeReceipt := func(bolt11 string, descAmount string, descRecipient string, signer nostr.SecretKey) nostr.Event {
		req := map[string]any{
			"kind":    9734,
			"pubkey":  senderPK.Hex(),
			"content": "great work",
			"tags":    [][]string{{"amount", descAmount}, {"p", descRecipient}},
		}
		raw, _ := json.Marshal(req)
		ev := nostr.Event{
			Kind:      kindZap,
			CreatedAt: nostr.Timestamp(time.Now().Unix()),
			Tags:      nostr.Tags{{"p", recipient}, {"bolt11", bolt11}, {"description", string(raw)}},
		}
		ev.Sign(signer)
		return ev
	}

	// Valid receipt signed by expected zapper
	good := makeReceipt("lnbc210u1p0testqqqqqq", "21000000", recipient, zapperSK)
	msat, sender, comment, status := verifyZapReceipt(good, &zapperPK)
	if status != VerifyVerifiedProtocol || msat != 21_000_000 || sender != senderPK || comment != "great work" {
		t.Fatalf("expected verified zap, got msat=%d sender=%s comment=%q status=%s", msat, sender, comment, status)
	}

	// Spoofed description claiming 1,000,000 sats while bolt11 is only 21,000 sats -> REJECTED
	spoofed := makeReceipt("lnbc210u1p0testqqqqqq", "1000000000", recipient, zapperSK)
	msat, _, _, status = verifyZapReceipt(spoofed, &zapperPK)
	if status != VerifyUnverified || msat != 0 {
		t.Fatalf("spoofed description mismatch must fail verification, got msat=%d status=%s", msat, status)
	}

	// Wrong expected LNURL zapper pubkey -> marked unverified
	otherKey := nostr.Generate().Public()
	_, _, _, status = verifyZapReceipt(good, &otherKey)
	if status != VerifyUnverified {
		t.Fatalf("wrong zapper signer must not be marked verified, got %s", status)
	}

	// Missing bolt11 -> never trust description amount alone
	noBolt := makeReceipt("", "21000000", recipient, zapperSK)
	msat, _, _, status = verifyZapReceipt(noBolt, &zapperPK)
	if status != VerifyUnverified || msat != 0 {
		t.Fatalf("missing bolt11 must not yield verified amount, got msat=%d status=%s", msat, status)
	}
}
