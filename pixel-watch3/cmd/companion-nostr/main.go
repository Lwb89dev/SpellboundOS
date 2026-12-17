package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"dev.spellboundfit/watch/nostrsigner"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
	"github.com/btcsuite/btcd/btcec/v2"
)

const challengeKind nostr.Kind = 20000

type request struct {
	Operation string          `json:"operation"`
	Value     string          `json:"value"`
	Event     string          `json:"event"`
	Session   json.RawMessage `json:"session"`
	Relays    []string        `json:"relays"`
}

type response struct {
	Pubkey  string          `json:"pubkey,omitempty"`
	Npub    string          `json:"npub,omitempty"`
	Session json.RawMessage `json:"session,omitempty"`
	Event   string          `json:"event,omitempty"`
	Error   string          `json:"error,omitempty"`
	Store   any             `json:"store,omitempty"` // storeList or storeFile
	Profile *profile        `json:"profile,omitempty"`
}

type bunkerSession struct {
	Client string   `json:"client"`
	Remote string   `json:"remote"`
	Relays []string `json:"relays"`
}

func main() {}

func account(pk nostr.PubKey) response {
	return response{Pubkey: pk.Hex(), Npub: nip19.EncodeNpub(pk)}
}

func publicKey(value string) (nostr.PubKey, error) {
	if len(value) == 63 && strings.HasPrefix(strings.ToLower(value), "npub1") {
		prefix, decoded, err := nip19.Decode(value)
		if err == nil && prefix == "npub" {
			value = decoded.(nostr.PubKey).Hex()
		}
	}
	return nostr.PubKeyFromHex(value)
}

func secretKey(value string) (nostr.SecretKey, error) {
	if len(value) == 63 && strings.HasPrefix(strings.ToLower(value), "nsec1") {
		prefix, decoded, err := nip19.Decode(value)
		if err == nil && prefix == "nsec" {
			key := decoded.(nostr.SecretKey)
			var scalar btcec.ModNScalar
			overflow := scalar.SetBytes((*[32]byte)(&key))
			valid := overflow == 0 && !scalar.IsZero()
			scalar.Zero()
			if valid {
				return key, nil
			}
		}
	}
	return nostr.SecretKey{}, errors.New("invalid nsec")
}

func relayList(relays []string) ([]string, error) {
	if len(relays) == 0 || len(relays) > 5 {
		return nil, errors.New("expected one to five relays")
	}
	clean := make([]string, 0, len(relays))
	for _, address := range relays {
		u, err := nostrsigner.ValidateRelayURL(address)
		if err != nil || u.Scheme != "wss" {
			return nil, errors.New("expected a secure signer relay")
		}
		if len(address) > 1024 {
			return nil, errors.New("relay address too long")
		}
		clean = append(clean, u.String())
	}
	return clean, nil
}

func (s bunkerSession) call(ctx context.Context, method string, params []string, auth func(string)) (string, error) {
	key, err := nostr.SecretKeyFromHex(s.Client)
	if err != nil {
		return "", err
	}
	remote, err := nostr.PubKeyFromHex(s.Remote)
	if err != nil {
		return "", err
	}
	relays, err := relayList(s.Relays)
	if err != nil {
		return "", err
	}
	for i, relay := range relays {
		var result string
		var err error
		if i < len(relays)-1 {
			callCtx, cancel := context.WithTimeout(ctx, 22*time.Second)
			result, err = nostrsigner.CallRelayWithAuth(callCtx, relay, key, remote, method, params, auth)
			cancel()
		} else {
			result, err = nostrsigner.CallRelayWithAuth(ctx, relay, key, remote, method, params, auth)
		}
		if err == nil {
			return result, nil
		}
		// Avoid replaying an RPC after the signer explicitly answered with an error.
		if strings.HasPrefix(err.Error(), "remote signer error:") {
			return "", err
		}
	}
	return "", errors.New("signer unavailable")
}

func connect(ctx context.Context, value string, auth func(string)) response {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "bunker" || u.User != nil || u.Path != "" || u.Fragment != "" {
		return response{Error: "invalid_bunker"}
	}
	bunker, err := nostrsigner.ParseBunkerURI(value)
	if err != nil {
		return response{Error: "invalid_bunker"}
	}
	relays, err := relayList(bunker.Relays)
	if err != nil {
		return response{Error: "invalid_bunker"}
	}
	s := bunkerSession{nostr.Generate().Hex(), bunker.RemotePubKey.Hex(), relays}
	ok, err := s.call(ctx, "connect", []string{s.Remote, bunker.Secret, "", `{"name":"SpellboundFit"}`}, auth)
	if err != nil || (ok != "ack" && (bunker.Secret == "" || ok != bunker.Secret)) {
		return response{Error: "signer_connect"}
	}
	key, err := s.call(ctx, "get_public_key", nil, auth)
	pk, keyErr := publicKey(key)
	if err != nil || keyErr != nil {
		return response{Error: "signer_key"}
	}
	switchCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	newRelays, err := s.call(switchCtx, "switch_relays", nil, nil)
	cancel()
	var addresses []string
	if err == nil && json.Unmarshal([]byte(newRelays), &addresses) == nil {
		if updated, err := relayList(addresses); err == nil {
			s.Relays = updated
		}
	}
	out := account(pk)
	out.Session, _ = json.Marshal(s)
	return out
}

func parseChallenge(raw string) (nostr.Event, error) {
	var evt nostr.Event
	err := json.Unmarshal([]byte(raw), &evt)
	if err != nil || evt.Kind != challengeKind || len(evt.Tags) != 0 ||
		!strings.HasPrefix(evt.Content, "SpellboundFit local check ") || len(evt.Content) > 100 {
		return nostr.Event{}, errors.New("invalid signing challenge")
	}
	return evt, nil
}

func verifyChallenge(draft, signed nostr.Event) bool {
	return signed.PubKey == draft.PubKey && signed.Kind == draft.Kind &&
		signed.CreatedAt == draft.CreatedAt && signed.Content == draft.Content &&
		len(signed.Tags) == 0 && signed.CheckID() && signed.VerifySignature()
}

func run(ctx context.Context, req request, auth func(string)) response {
	value := strings.TrimSpace(req.Value)
	switch req.Operation {
	case "public":
		pk, err := publicKey(value)
		if err == nil {
			return account(pk)
		}
		return response{Error: "invalid_public"}
	case "secret":
		key, err := secretKey(value)
		if err == nil {
			return account(key.Public())
		}
		return response{Error: "invalid_secret"}
	case "connect":
		return connect(ctx, value, auth)
	case "profile":
		return findProfile(ctx, value, req.Relays)
	case "store_list":
		return listStore(ctx, req.Relays)
	case "store_fetch":
		return fetchApp(ctx, req.Event)
	case "verify", "sign_local", "sign_remote":
		draft, err := parseChallenge(req.Event)
		if err != nil {
			break
		}
		signed := draft
		switch req.Operation {
		case "sign_local":
			key, err := secretKey(value)
			if err != nil || signed.Sign(key) != nil {
				return response{Error: "sign_failed"}
			}
		case "sign_remote":
			var session bunkerSession
			if json.Unmarshal(req.Session, &session) != nil {
				break
			}
			raw, err := session.call(ctx, "sign_event", []string{req.Event}, auth)
			if err != nil || json.Unmarshal([]byte(raw), &signed) != nil {
				return response{Error: "sign_failed"}
			}
		case "verify":
			if json.Unmarshal([]byte(value), &signed) != nil {
				break
			}
		}
		if verifyChallenge(draft, signed) {
			return response{Event: signed.String()}
		}
	}
	return response{Error: "sign_failed"}
}
