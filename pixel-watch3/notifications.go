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

// Explicit Nostr event verification levels (Section 18).
const (
	VerifyVerifiedProtocol   = "verified_protocol"
	VerifyTrustedClient      = "trusted_client"
	VerifyParsedNotification = "parsed_notification"
	VerifyUnverified         = "unverified"
	VerifyUnknown            = "unknown"
)

// trackedIdentity is one of the app identities whose incoming interactions we
// surface. For now the focus is Outkast and Mialuna, each tied to its own npub.
type trackedIdentity struct {
	label  string
	pubkey nostr.PubKey
}

// socialNotification is a normalized interaction targeting a tracked identity.
type socialNotification struct {
	category     notifCategory
	source       string       // which tracked identity was targeted (e.g. "Outkast")
	author       nostr.PubKey // who reacted, replied or zapped
	content      string       // reply text or reaction glyph
	amount       uint64       // zap amount in whole satoshis (0 for non-zaps or rejected spoofed zaps)
	amountMsat   uint64       // zap amount in integer millisatoshis
	verification string       // VerifyVerifiedProtocol, VerifyUnverified, etc.
	at           nostr.Timestamp
	id           nostr.ID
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
			notif.verification = VerifyVerifiedProtocol
		case kindReaction:
			notif.category = notifLike
			notif.content = reactionGlyph(event.Content)
			notif.verification = VerifyVerifiedProtocol
		case kindZap:
			notif.category = notifZap
			msat, sender, comment, status := verifyZapReceipt(event, nil)
			notif.amountMsat = msat
			notif.amount = msat / 1000
			if sender != (nostr.PubKey{}) {
				notif.author = sender
			}
			notif.content = comment
			notif.verification = status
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

// parseBolt11AmountMsat parses the human-readable amount from a BOLT #11 Lightning
// invoice into integer millisatoshis. Returns (0, false) for invalid or amountless invoices.
func parseBolt11AmountMsat(invoice string) (uint64, bool) {
	inv := strings.ToLower(strings.TrimSpace(invoice))
	sep := strings.LastIndexByte(inv, '1')
	if sep < 4 || len(inv)-sep-1 < 6 {
		return 0, false
	}
	hrp, data := inv[:sep], inv[sep+1:]
	// Validate bech32 data alphabet strictly.
	for i := 0; i < len(data); i++ {
		if !strings.ContainsRune("qpzry9x8gf2tvdw0s3jn54khce6mua7l", rune(data[i])) {
			return 0, false
		}
	}
	var rest string
	switch {
	case strings.HasPrefix(hrp, "lnbcrt"):
		rest = hrp[len("lnbcrt"):]
	case strings.HasPrefix(hrp, "lnbc"):
		rest = hrp[len("lnbc"):]
	case strings.HasPrefix(hrp, "lntb"):
		rest = hrp[len("lntb"):]
	case strings.HasPrefix(hrp, "lnsb"):
		rest = hrp[len("lnsb"):]
	default:
		return 0, false
	}
	if rest == "" {
		return 0, false // amountless invoice
	}
	mult := byte(0)
	last := rest[len(rest)-1]
	if last < '0' || last > '9' {
		mult = last
		rest = rest[:len(rest)-1]
	}
	if rest == "" {
		return 0, false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return 0, false
		}
	}
	val, err := strconv.ParseUint(rest, 10, 64)
	if err != nil || val == 0 {
		return 0, false
	}
	const maxUint64 = ^uint64(0)
	switch mult {
	case 0: // BTC -> 1e11 msat
		const scale = uint64(100_000_000_000)
		if val > maxUint64/scale {
			return 0, false
		}
		return val * scale, true
	case 'm': // milli-BTC -> 1e8 msat
		const scale = uint64(100_000_000)
		if val > maxUint64/scale {
			return 0, false
		}
		return val * scale, true
	case 'u': // micro-BTC -> 1e5 msat
		const scale = uint64(100_000)
		if val > maxUint64/scale {
			return 0, false
		}
		return val * scale, true
	case 'n': // nano-BTC -> 100 msat
		const scale = uint64(100)
		if val > maxUint64/scale {
			return 0, false
		}
		return val * scale, true
	case 'p': // pico-BTC -> 0.1 msat (must be a multiple of 10 for whole msat)
		if val%10 != 0 {
			return 0, false
		}
		return val / 10, true
	default:
		return 0, false
	}
}

// verifyZapReceipt validates a NIP-57 kind 9735 zap receipt against its BOLT11 invoice,
// embedded kind 9734 zap request, recipient p-tag, and optional expected LNURL zapper key.
// Never trusts the description tag amount without a matching BOLT11 invoice amount.
func verifyZapReceipt(event nostr.Event, expectedZapper *nostr.PubKey) (uint64, nostr.PubKey, string, string) {
	if event.Kind != kindZap || !event.CheckID() || !event.VerifySignature() {
		return 0, nostr.PubKey{}, "", VerifyUnverified
	}
	bolt11 := tagValue(event.Tags, "bolt11")
	bolt11Msat, boltOK := parseBolt11AmountMsat(bolt11)

	var sender nostr.PubKey
	var comment string
	var descMsat uint64
	var descRecipient string
	descValid := false

	if desc := tagValue(event.Tags, "description"); desc != "" {
		var request struct {
			Kind    int        `json:"kind"`
			PubKey  string     `json:"pubkey"`
			Content string     `json:"content"`
			Tags    [][]string `json:"tags"`
		}
		if json.Unmarshal([]byte(desc), &request) == nil {
			comment = request.Content
			if pub, err := nostr.PubKeyFromHex(request.PubKey); err == nil {
				sender = pub
			}
			if request.Kind == 9734 {
				descValid = true
				for _, tag := range request.Tags {
					if len(tag) < 2 {
						continue
					}
					if tag[0] == "amount" {
						if v, err := strconv.ParseUint(tag[1], 10, 64); err == nil {
							descMsat = v
						}
					} else if tag[0] == "p" && descRecipient == "" {
						descRecipient = strings.ToLower(tag[1])
					}
				}
			}
		}
	}
	if comment == "" {
		comment = event.Content
	}
	if !boltOK || bolt11Msat == 0 {
		return 0, sender, comment, VerifyUnverified
	}
	if descValid {
		if descMsat > 0 && descMsat != bolt11Msat {
			return 0, sender, comment, VerifyUnverified
		}
		receiptRecipient := strings.ToLower(tagValue(event.Tags, "p"))
		if descRecipient != "" && receiptRecipient != "" && descRecipient != receiptRecipient {
			return 0, sender, comment, VerifyUnverified
		}
	}
	if expectedZapper != nil && event.PubKey != *expectedZapper {
		return bolt11Msat, sender, comment, VerifyUnverified
	}
	return bolt11Msat, sender, comment, VerifyVerifiedProtocol
}

// zapAmountSats returns the verified whole-satoshi amount of a NIP-57 zap receipt.
func zapAmountSats(event nostr.Event) uint64 {
	msat, _, _, status := verifyZapReceipt(event, nil)
	if status != VerifyVerifiedProtocol {
		return 0
	}
	return msat / 1000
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
