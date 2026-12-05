package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"fiatjaf.com/nostr"
)

// Nostr event kinds that become glanceable watch notifications.
const (
	kindComment  nostr.Kind = 1    // NIP-01 text note mentioning / replying to us
	kindReaction nostr.Kind = 7    // NIP-25 reaction ("like")
	kindZap      nostr.Kind = 9735 // NIP-57 zap receipt
)

// notifCategory mirrors kernel/notify.h notify_category so the Go reader, the
// wire protocol and the watch UI agree on which animation a notification plays.
type notifCategory uint8

const (
	notifGeneric notifCategory = 0
	notifComment notifCategory = 1
	notifLike    notifCategory = 2
	notifZap     notifCategory = 3
)

// trackedIdentity is one of the app identities whose incoming interactions we
// surface. For now the focus is Outkast and Mialuna, each tied to its own npub.
type trackedIdentity struct {
	label  string
	pubkey nostr.PubKey
}

// socialNotification is a verified interaction targeting a tracked identity.
type socialNotification struct {
	category notifCategory
	source   string       // which tracked identity was targeted (e.g. "Outkast")
	author   nostr.PubKey // who reacted, replied or zapped
	content  string       // reply text or reaction glyph
	amount   uint64       // zap amount in whole satoshis (0 for non-zaps)
	at       nostr.Timestamp
	id       nostr.ID
}

// parseIdentities reads "Label=npub" (or "Label=hex", or a bare key) arguments
// into tracked identities. A bare key keeps a short hex label.
func parseIdentities(args []string) ([]trackedIdentity, error) {
	if len(args) == 0 {
		return nil, errors.New("name at least one identity as Label=npub")
	}
	ids := make([]trackedIdentity, 0, len(args))
	seen := make(map[nostr.PubKey]bool)
	for _, arg := range args {
		label, key, found := strings.Cut(arg, "=")
		if !found {
			label, key = "", arg
		}
		pub, err := parseAuthor(key)
		if err != nil {
			return nil, fmt.Errorf("identity %q: %w", arg, err)
		}
		if seen[pub] {
			continue
		}
		seen[pub] = true
		if label == "" {
			label = pub.Hex()[:8]
		}
		ids = append(ids, trackedIdentity{label: label, pubkey: pub})
	}
	return ids, nil
}

// watchNotifications fetches comments, likes and zaps aimed at any tracked
// identity over a single multiplexed relay subscription.
func watchNotifications(ctx context.Context, relay string, ids []trackedIdentity, now nostr.Timestamp) ([]socialNotification, error) {
	targets := make([]string, len(ids))
	byKey := make(map[nostr.PubKey]string, len(ids))
	for i, id := range ids {
		targets[i] = id.pubkey.Hex()
		byKey[id.pubkey] = id.label
	}
	events, err := queryRelay(ctx, relay,
		nostr.Filter{Kinds: []nostr.Kind{kindComment}, Tags: nostr.TagMap{"p": targets}, Until: now, Limit: 24},
		nostr.Filter{Kinds: []nostr.Kind{kindReaction}, Tags: nostr.TagMap{"p": targets}, Until: now, Limit: 48},
		nostr.Filter{Kinds: []nostr.Kind{kindZap}, Tags: nostr.TagMap{"p": targets}, Until: now, Limit: 24},
	)
	if err != nil {
		return nil, err
	}
	out := make([]socialNotification, 0, len(events))
	for _, event := range events {
		source, ok := targetedIdentity(event, byKey)
		if !ok {
			continue // a relay may return extra events; keep only ours
		}
		notif := socialNotification{
			source: source, author: event.PubKey, at: event.CreatedAt, id: event.ID,
		}
		switch event.Kind {
		case kindComment:
			notif.category = notifComment
			notif.content = event.Content
		case kindReaction:
			notif.category = notifLike
			notif.content = reactionGlyph(event.Content)
		case kindZap:
			notif.category = notifZap
			notif.amount = zapAmountSats(event)
			notif.content = zapComment(event)
		default:
			continue
		}
		out = append(out, notif)
	}
	slices.SortFunc(out, func(a, b socialNotification) int {
		if a.at != b.at {
			if a.at > b.at {
				return -1
			}
			return 1
		}
		return slices.Compare(a.id[:], b.id[:])
	})
	return out, nil
}

// targetedIdentity returns the label of the first tracked identity named in the
// event's p tags. For zaps the recipient is a p tag; for replies and reactions
// the mentioned/reacted author is a p tag.
func targetedIdentity(event nostr.Event, byKey map[nostr.PubKey]string) (string, bool) {
	for _, tag := range event.Tags {
		if len(tag) < 2 || tag[0] != "p" {
			continue
		}
		if pub, err := nostr.PubKeyFromHex(tag[1]); err == nil {
			if label, ok := byKey[pub]; ok {
				return label, true
			}
		}
	}
	return "", false
}

// reactionGlyph normalizes a NIP-25 reaction content. "+" and "" both mean a
// plain like; anything else (an emoji) is kept verbatim.
func reactionGlyph(content string) string {
	if content == "" || content == "+" {
		return "+"
	}
	if content == "-" {
		return "-"
	}
	return content
}

// zapAmountSats reads the zapped amount from a NIP-57 zap receipt. The embedded
// zap request (the "description" tag) carries an "amount" tag in millisats; we
// return whole satoshis, rounding down.
func zapAmountSats(event nostr.Event) uint64 {
	desc := tagValue(event.Tags, "description")
	if desc == "" {
		return 0
	}
	var request struct {
		Tags [][]string `json:"tags"`
	}
	if json.Unmarshal([]byte(desc), &request) != nil {
		return 0
	}
	for _, tag := range request.Tags {
		if len(tag) >= 2 && tag[0] == "amount" {
			if msats, err := strconv.ParseUint(tag[1], 10, 64); err == nil {
				return msats / 1000
			}
			return 0
		}
	}
	return 0
}

// zapComment returns the optional sender comment carried by a zap request.
func zapComment(event nostr.Event) string {
	desc := tagValue(event.Tags, "description")
	if desc == "" {
		return event.Content
	}
	var request struct {
		Content string `json:"content"`
	}
	if json.Unmarshal([]byte(desc), &request) == nil && request.Content != "" {
		return request.Content
	}
	return event.Content
}

func showNotifications(out io.Writer, items []socialNotification) {
	if len(items) == 0 {
		fmt.Fprintln(out, "No verified interactions.")
		return
	}
	for _, item := range items {
		who := item.author.Hex()[:8]
		switch item.category {
		case notifZap:
			fmt.Fprintf(out, "Zap %d sats from %s on %s %s\n",
				item.amount, who, item.source, preview(item.content))
		case notifLike:
			fmt.Fprintf(out, "Like %s from %s on %s\n", item.content, who, item.source)
		case notifComment:
			fmt.Fprintf(out, "Comment from %s on %s %s\n", who, item.source, preview(item.content))
		}
	}
}
