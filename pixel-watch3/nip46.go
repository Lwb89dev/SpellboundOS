//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dev.spellboundfit/watch/nostrsigner"
	"fiatjaf.com/nostr"
)

const (
	kindNIP46      nostr.Kind = 24133
	nip46FileName             = "nip46.json"
	nip46ReadLimit            = 64 * 1024
)

var validateRelayURL = nostrsigner.ValidateRelayURL
var randomRequestID = nostrsigner.RandomRequestID

type BunkerURI = nostrsigner.BunkerURI
type nip46RPCRequest = nostrsigner.Request
type nip46RPCResponse = nostrsigner.Response

type nip46StoredConfig struct {
	ClientSecretHex string   `json:"client_secret_hex"`
	RemotePubKeyHex string   `json:"remote_pubkey_hex,omitempty"`
	Relays          []string `json:"relays,omitempty"`
	Secret          string   `json:"secret,omitempty"`
	UserPubKeyHex   string   `json:"user_pubkey_hex,omitempty"`
}

// SignerStatus is a safe read-only view of the watch's NIP-46 delegation config (no secrets).
type SignerStatus struct {
	Configured      bool     `json:"configured"`
	ClientPubKeyHex string   `json:"client_pubkey_hex,omitempty"`
	RemotePubKeyHex string   `json:"remote_pubkey_hex,omitempty"`
	UserPubKeyHex   string   `json:"user_pubkey_hex,omitempty"`
	Relays          []string `json:"relays,omitempty"`
}

// NIP46Manager delegates event signing to a remote bunker so the user's nsec never lives on the watch.
type NIP46Manager struct {
	mu       sync.Mutex
	store    *StateStore
	clientSK nostr.SecretKey
	clientPK nostr.PubKey
	bunker   *BunkerURI
	userPK   nostr.PubKey
	hasUser  bool
	hasKey   bool
}

func newNIP46Manager(store *StateStore) *NIP46Manager {
	m := &NIP46Manager{store: store}
	m.load()
	return m
}

func (m *NIP46Manager) load() {
	if m.store == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, dir := range m.store.SearchDirs() {
		if dir == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, nip46FileName))
		if err != nil {
			continue
		}
		plain, upgrade, err := openSecret(dir, nip46FileName, raw)
		if err != nil {
			m.store.logSecretError(nip46FileName, err)
			continue
		}
		var cfg nip46StoredConfig
		if json.Unmarshal(plain, &cfg) != nil {
			continue
		}
		defer func() {
			if upgrade {
				// Plain JSON from before the secrets were sealed, or the weaker
				// salt-only key: seal it again now.
				if err := m.saveLocked(); err != nil {
					m.store.logSecretError(nip46FileName, err)
				}
			}
		}()
		if sk, err := nostr.SecretKeyFromHex(cfg.ClientSecretHex); err == nil {
			m.clientSK = sk
			m.clientPK = sk.Public()
			m.hasKey = true
		}
		if cfg.RemotePubKeyHex != "" && len(cfg.Relays) > 0 {
			if pub, err := nostr.PubKeyFromHex(cfg.RemotePubKeyHex); err == nil {
				m.bunker = &BunkerURI{
					RemotePubKey: pub,
					Relays:       cfg.Relays,
					Secret:       cfg.Secret,
				}
			}
		}
		if cfg.UserPubKeyHex != "" {
			if pub, err := nostr.PubKeyFromHex(cfg.UserPubKeyHex); err == nil {
				m.userPK = pub
				m.hasUser = true
			}
		}
		return
	}
}

func (m *NIP46Manager) saveLocked() error {
	if m.store == nil {
		return nil
	}
	dir, err := m.store.StateDir()
	if err != nil {
		return err
	}
	cfg := nip46StoredConfig{}
	if m.hasKey {
		cfg.ClientSecretHex = m.clientSK.Hex()
	}
	if m.bunker != nil {
		cfg.RemotePubKeyHex = m.bunker.RemotePubKey.Hex()
		cfg.Relays = m.bunker.Relays
		cfg.Secret = m.bunker.Secret
	}
	if m.hasUser {
		cfg.UserPubKeyHex = m.userPK.Hex()
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeSecretFile(dir, nip46FileName, append(raw, '\n'))
}

func (m *NIP46Manager) Pair(uri string) (SignerStatus, error) {
	parsed, err := nostrsigner.ParseBunkerURI(uri)
	if err != nil {
		return SignerStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasKey {
		m.clientSK = nostr.Generate()
		m.clientPK = m.clientSK.Public()
		m.hasKey = true
	}
	m.bunker = &parsed
	m.hasUser = false
	m.userPK = nostr.PubKey{}
	if err := m.saveLocked(); err != nil {
		return SignerStatus{}, err
	}
	return m.statusLocked(), nil
}

func (m *NIP46Manager) Clear() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bunker = nil
	m.hasUser = false
	m.userPK = nostr.PubKey{}
	return m.saveLocked()
}

func (m *NIP46Manager) Status() SignerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

func (m *NIP46Manager) statusLocked() SignerStatus {
	st := SignerStatus{Configured: m.bunker != nil && m.hasKey}
	if m.hasKey {
		st.ClientPubKeyHex = m.clientPK.Hex()
	}
	if m.bunker != nil {
		st.RemotePubKeyHex = m.bunker.RemotePubKey.Hex()
		st.Relays = append([]string(nil), m.bunker.Relays...)
	}
	if m.hasUser {
		st.UserPubKeyHex = m.userPK.Hex()
	}
	return st
}

func (m *NIP46Manager) call(ctx context.Context, method string, params []string) (string, error) {
	m.mu.Lock()
	if m.bunker == nil || !m.hasKey {
		m.mu.Unlock()
		return "", errors.New("no NIP-46 remote signer configured (use: signer pair bunker://...)")
	}
	sk := m.clientSK
	remotePK := m.bunker.RemotePubKey
	relays := append([]string(nil), m.bunker.Relays...)
	m.mu.Unlock()

	var lastErr error
	for _, relay := range relays {
		res, err := nostrsigner.CallRelay(ctx, relay, sk, remotePK, method, params)
		if err == nil {
			return res, nil
		}
		lastErr = err
	}
	return "", lastErr
}

func (m *NIP46Manager) Connect(ctx context.Context) (string, error) {
	m.mu.Lock()
	if m.bunker == nil || !m.hasKey {
		m.mu.Unlock()
		return "", errors.New("no NIP-46 remote signer configured")
	}
	params := []string{m.bunker.RemotePubKey.Hex()}
	if m.bunker.Secret != "" {
		params = append(params, m.bunker.Secret)
	}
	m.mu.Unlock()
	return m.call(ctx, "connect", params)
}

func (m *NIP46Manager) Ping(ctx context.Context) (string, error) {
	return m.call(ctx, "ping", nil)
}

func (m *NIP46Manager) GetPublicKey(ctx context.Context) (nostr.PubKey, error) {
	res, err := m.call(ctx, "get_public_key", nil)
	if err != nil {
		return nostr.PubKey{}, err
	}
	pub, err := nostr.PubKeyFromHex(res)
	if err != nil {
		return nostr.PubKey{}, fmt.Errorf("invalid pubkey from remote signer: %w", err)
	}
	m.mu.Lock()
	m.userPK = pub
	m.hasUser = true
	_ = m.saveLocked()
	m.mu.Unlock()
	return pub, nil
}

// SignEvent delegates signing of an unsigned Nostr event to the remote bunker and verifies the result.
func (m *NIP46Manager) SignEvent(ctx context.Context, unsigned nostr.Event) (nostr.Event, error) {
	if unsigned.CreatedAt == 0 {
		unsigned.CreatedAt = nostr.Now()
	}
	draft := struct {
		Kind      nostr.Kind      `json:"kind"`
		CreatedAt nostr.Timestamp `json:"created_at"`
		Tags      nostr.Tags      `json:"tags"`
		Content   string          `json:"content"`
	}{
		Kind:      unsigned.Kind,
		CreatedAt: unsigned.CreatedAt,
		Tags:      unsigned.Tags,
		Content:   unsigned.Content,
	}
	if draft.Tags == nil {
		draft.Tags = nostr.Tags{}
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return nostr.Event{}, err
	}
	signedJSON, err := m.call(ctx, "sign_event", []string{string(raw)})
	if err != nil {
		return nostr.Event{}, err
	}
	var signed nostr.Event
	if err := json.Unmarshal([]byte(signedJSON), &signed); err != nil {
		return nostr.Event{}, fmt.Errorf("invalid signed event JSON: %w", err)
	}
	if !signed.CheckID() || !signed.VerifySignature() {
		return nostr.Event{}, errors.New("signed event from remote signer failed verification")
	}
	if signed.Kind != unsigned.Kind || signed.Content != unsigned.Content {
		return nostr.Event{}, errors.New("remote signer altered event kind or content")
	}
	return signed, nil
}

func (m *NIP46Manager) SignReaction(ctx context.Context, eventIDHex, authorHex, glyph string) (nostr.Event, error) {
	if glyph == "" {
		glyph = "+"
	}
	return m.SignEvent(ctx, nostr.Event{
		Kind:    kindReaction,
		Content: glyph,
		Tags:    nostr.Tags{{"e", eventIDHex}, {"p", authorHex}},
	})
}

func (m *NIP46Manager) SignRoadVote(ctx context.Context, reportIDHex string, stillThere bool) (nostr.Event, error) {
	status := "no_longer_there"
	if stillThere {
		status = "still_there"
	}
	return m.SignEvent(ctx, nostr.Event{
		Kind:    roadVote,
		Content: "",
		Tags:    nostr.Tags{{"e", reportIDHex}, {"status", status}},
	})
}

func runSignerCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.signer == nil {
		return errors.New("NIP-46 signer manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.signer.Status()
		if !st.Configured {
			fmt.Fprintln(out, "Signer: unconfigured (use: signer pair bunker://<pubkey>?relay=wss://...)")
			return nil
		}
		fmt.Fprintf(out, "Signer: configured remote=%s client=%s\n", st.RemotePubKeyHex[:16], st.ClientPubKeyHex[:16])
		if st.UserPubKeyHex != "" {
			fmt.Fprintf(out, "User pubkey: %s\n", st.UserPubKeyHex)
		}
		fmt.Fprintf(out, "Relays: %s\n", strings.Join(st.Relays, ", "))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch args[0] {
	case "pair":
		if len(args) != 2 {
			return errors.New("usage: signer pair <bunker://...>")
		}
		st, err := rt.signer.Pair(args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Paired remote signer %s (watch client %s)\n", st.RemotePubKeyHex[:16], st.ClientPubKeyHex[:16])
		return nil
	case "clear":
		if err := rt.signer.Clear(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Cleared NIP-46 signer pairing.")
		return nil
	case "connect":
		res, err := rt.signer.Connect(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Connect: %s\n", res)
		return nil
	case "ping":
		res, err := rt.signer.Ping(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Ping: %s\n", res)
		return nil
	case "pubkey":
		pub, err := rt.signer.GetPublicKey(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, pub.Hex())
		return nil
	default:
		return errors.New("usage: signer status | pair <bunker://...> | clear | connect | ping | pubkey")
	}
}
