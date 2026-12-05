package main

import (
	"context"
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

func queryRelay(ctx context.Context, address string, filter nostr.Filter) ([]nostr.Event, error) {
	relay, err := url.Parse(address)
	if err != nil || relay.Hostname() == "" || relay.User != nil || relay.Fragment != "" {
		return nil, errors.New("invalid relay URL")
	}
	local := net.ParseIP(relay.Hostname()).IsLoopback() || strings.EqualFold(relay.Hostname(), "localhost")
	if relay.Scheme != "wss" && !(relay.Scheme == "ws" && local) {
		return nil, errors.New("use wss for remote relays")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	conn, _, err := websocket.Dial(ctx, relay.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, fmt.Errorf("connect to relay: %q", err.Error())
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 * 1024)
	const subscription = "spellbound"
	if err := wsjson.Write(ctx, conn, []any{"REQ", subscription, filter}); err != nil {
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
			if len(msg) != 3 || len(events) >= filter.Limit {
				continue
			}
			var event nostr.Event
			if json.Unmarshal(msg[2], &event) == nil && !seen[event.ID] &&
				event.CheckID() && filter.Matches(event) && event.VerifySignature() {
				seen[event.ID] = true
				events = append(events, event)
			}
		}
	}
	return nil, errors.New("relay message budget exceeded before EOSE")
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
