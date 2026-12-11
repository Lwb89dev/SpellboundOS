package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// queryRelay opens one websocket to a relay and multiplexes every filter over a
// single REQ (NIP-01 allows many filters per subscription; an event is kept when
// it matches any of them). Remote relays must use wss; plaintext ws is accepted
// only for loopback. The returned events are verified, de-duplicated and sorted
// newest first.
func queryRelay(ctx context.Context, address string, filters ...nostr.Filter) ([]nostr.Event, error) {
	if len(filters) == 0 {
		return nil, errors.New("no filters")
	}
	relay, err := url.Parse(address)
	if err != nil || relay.Hostname() == "" || relay.User != nil || relay.Fragment != "" {
		return nil, errors.New("invalid relay URL")
	}
	local := net.ParseIP(relay.Hostname()).IsLoopback() || strings.EqualFold(relay.Hostname(), "localhost")
	if relay.Scheme != "wss" && !(relay.Scheme == "ws" && local) {
		return nil, errors.New("use wss for remote relays")
	}
	budget := 0
	for _, filter := range filters {
		budget += filter.Limit
	}
	if budget <= 0 || budget > 512 {
		budget = 512
	}
	if err := requireRelayAllowed(relay.String()); err != nil {
		return nil, err
	}
	client := &http.Client{
		// Enforce authenticated, modern TLS for every remote (wss) relay so the
		// Nostr read path cannot silently fall back to a weak or stripped link.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	conn, _, err := websocket.Dial(ctx, relay.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, fmt.Errorf("connect to relay: %q", err.Error())
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 * 1024)
	const subscription = "spellbound"
	req := append([]any{"REQ", subscription}, filtersAsAny(filters)...)
	if err := wsjson.Write(ctx, conn, req); err != nil {
		return nil, err
	}

	seen := make(map[nostr.ID]bool)
	var events []nostr.Event
	for range 1024 {
		var msg []json.RawMessage
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read relay response: %q", err.Error())
		}
		if len(msg) < 2 {
			continue
		}
		var action, id string
		if json.Unmarshal(msg[0], &action) != nil || json.Unmarshal(msg[1], &id) != nil || id != subscription {
			continue
		}
		switch action {
		case "EOSE":
			_ = wsjson.Write(ctx, conn, []string{"CLOSE", subscription})
			slices.SortFunc(events, newestFirst)
			return events, nil
		case "CLOSED":
			return nil, errors.New("relay closed the subscription before EOSE")
		case "EVENT":
			if len(msg) != 3 || len(events) >= budget {
				continue
			}
			var event nostr.Event
			if json.Unmarshal(msg[2], &event) == nil && !seen[event.ID] &&
				event.CheckID() && matchesAny(filters, event) && event.VerifySignature() {
				seen[event.ID] = true
				events = append(events, event)
			}
		}
	}
	return nil, errors.New("relay message budget exceeded before EOSE")
}

func filtersAsAny(filters []nostr.Filter) []any {
	out := make([]any, len(filters))
	for i, filter := range filters {
		out[i] = filter
	}
	return out
}

func matchesAny(filters []nostr.Filter, event nostr.Event) bool {
	for _, filter := range filters {
		if filter.Matches(event) {
			return true
		}
	}
	return false
}

func newestFirst(a, b nostr.Event) int {
	if a.CreatedAt != b.CreatedAt {
		if a.CreatedAt > b.CreatedAt {
			return -1
		}
		return 1
	}
	return slices.Compare(a.ID[:], b.ID[:])
}
