//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip44"
	"github.com/coder/websocket"
)

const (
	kindNIP46       nostr.Kind = 24133
	nip46FileName              = "nip46.json"
	nip46ReadLimit             = 64 * 1024
)

func validateRelayURL(address string) (*url.URL, error) {
	relay, err := url.Parse(address)
	if err != nil || relay.Hostname() == "" || relay.User != nil || relay.Fragment != "" {
		return nil, errors.New("invalid relay URL")
	}
	local := net.ParseIP(relay.Hostname()).IsLoopback() || strings.EqualFold(relay.Hostname(), "localhost")
	if relay.Scheme != "wss" && !(relay.Scheme == "ws" && local) {
		return nil, errors.New("use wss for remote relays")
	}
	return relay, nil
}

// BunkerURI represents a parsed NIP-46 bunker:// remote signer connection string.
type BunkerURI struct {
	RemotePubKey nostr.PubKey `json:"remote_pubkey"`
	Relays       []string     `json:"relays"`
	Secret       string       `json:"secret,omitempty"`
}

func parseBunkerURI(raw string) (BunkerURI, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return BunkerURI{}, fmt.Errorf("invalid bunker URI: %w", err)
	}
	if u.Scheme != "bunker" {
		return BunkerURI{}, errors.New("bunker URI must start with bunker://")
	}
	pub, err := nostr.PubKeyFromHex(u.Host)
	if err != nil {
		return BunkerURI{}, fmt.Errorf("invalid bunker remote pubkey: %w", err)
	}
	q := u.Query()
	relays := q["relay"]
	if len(relays) == 0 {
		return BunkerURI{}, errors.New("bunker URI requires at least one relay= parameter")
	}
	cleanRelays := make([]string, 0, len(relays))
	for _, r := range relays {
		if _, err := validateRelayURL(r); err != nil {
			return BunkerURI{}, fmt.Errorf("bunker relay %q: %w", r, err)
		}
		cleanRelays = append(cleanRelays, r)
	}
	return BunkerURI{
		RemotePubKey: pub,
		Relays:       cleanRelays,
		Secret:       q.Get("secret"),
	}, nil
}

type nip46StoredConfig struct {
	ClientSecretHex string   `json:"client_secret_hex"`
	RemotePubKeyHex string   `json:"remote_pubkey_hex,omitempty"`
	Relays          []string `json:"relays,omitempty"`
	Secret          string   `json:"secret,omitempty"`
	UserPubKeyHex   string   `json:"user_pubkey_hex,omitempty"`
}

type nip46RPCRequest struct {
	ID     string   `json:"id"`
	Method string   `json:"method"`
	Params []string `json:"params"`
}

type nip46RPCResponse struct {
	ID     string `json:"id"`
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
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
	for _, dir := range []string{m.store.dir, m.store.fallback} {
		if dir == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, nip46FileName))
		if err != nil {
			continue
		}
		var cfg nip46StoredConfig
		if json.Unmarshal(raw, &cfg) != nil {
			continue
		}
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
	dir, err := m.store.activeDirLocked()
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
	return atomicWriteFile(filepath.Join(dir, nip46FileName), append(raw, '\n'), 0o600)
}

func (m *NIP46Manager) Pair(uri string) (SignerStatus, error) {
	parsed, err := parseBunkerURI(uri)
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

func buildNIP46RequestEvent(clientSK nostr.SecretKey, remotePK nostr.PubKey, reqID, method string, params []string) (nostr.Event, error) {
	if params == nil {
		params = []string{}
	}
	body, err := json.Marshal(nip46RPCRequest{ID: reqID, Method: method, Params: params})
	if err != nil {
		return nostr.Event{}, err
	}
	ck, err := nip44.GenerateConversationKey(remotePK, clientSK)
	if err != nil {
		return nostr.Event{}, err
	}
	cipherText, err := nip44.Encrypt(string(body), ck)
	if err != nil {
		return nostr.Event{}, err
	}
	ev := nostr.Event{
		Kind:      kindNIP46,
		CreatedAt: nostr.Now(),
		Tags:      nostr.Tags{{"p", remotePK.Hex()}},
		Content:   cipherText,
	}
	if err := ev.Sign(clientSK); err != nil {
		return nostr.Event{}, err
	}
	return ev, nil
}

func decodeNIP46ResponseEvent(clientSK nostr.SecretKey, remotePK nostr.PubKey, ev nostr.Event) (nip46RPCResponse, error) {
	if ev.Kind != kindNIP46 || ev.PubKey != remotePK {
		return nip46RPCResponse{}, errors.New("unexpected NIP-46 response sender or kind")
	}
	if !ev.CheckID() || !ev.VerifySignature() {
		return nip46RPCResponse{}, errors.New("NIP-46 response failed signature verification")
	}
	ck, err := nip44.GenerateConversationKey(remotePK, clientSK)
	if err != nil {
		return nip46RPCResponse{}, err
	}
	plain, err := nip44.Decrypt(ev.Content, ck)
	if err != nil {
		return nip46RPCResponse{}, fmt.Errorf("NIP-44 decrypt failed: %w", err)
	}
	var resp nip46RPCResponse
	if err := json.Unmarshal([]byte(plain), &resp); err != nil {
		return nip46RPCResponse{}, err
	}
	return resp, nil
}

func randomRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func callNIP46Relay(ctx context.Context, relay string, clientSK nostr.SecretKey, remotePK nostr.PubKey, method string, params []string) (string, error) {
	parsed, err := validateRelayURL(relay)
	if err != nil {
		return "", err
	}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	conn, _, err := websocket.Dial(ctx, parsed.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return "", err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(nip46ReadLimit)

	clientPK := clientSK.Public()
	subID := "nip46-" + randomRequestID()[:8]
	filter := nostr.Filter{
		Kinds:   []nostr.Kind{kindNIP46},
		Authors: []nostr.PubKey{remotePK},
		Tags:    nostr.TagMap{"p": {clientPK.Hex()}},
		Since:   nostr.Now() - 10,
	}
	subReq, err := json.Marshal([]any{"REQ", subID, filter})
	if err != nil {
		return "", err
	}
	if err := conn.Write(ctx, websocket.MessageText, subReq); err != nil {
		return "", err
	}

	reqID := randomRequestID()
	ev, err := buildNIP46RequestEvent(clientSK, remotePK, reqID, method, params)
	if err != nil {
		return "", err
	}
	evMsg, err := json.Marshal([]any{"EVENT", ev})
	if err != nil {
		return "", err
	}
	if err := conn.Write(ctx, websocket.MessageText, evMsg); err != nil {
		return "", err
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return "", err
		}
		var message []json.RawMessage
		if json.Unmarshal(data, &message) != nil || len(message) < 2 {
			continue
		}
		var verb string
		if json.Unmarshal(message[0], &verb) != nil {
			continue
		}
		if verb != "EVENT" || len(message) < 3 {
			continue
		}
		var incomingSub string
		if json.Unmarshal(message[1], &incomingSub) != nil || incomingSub != subID {
			continue
		}
		var replyEv nostr.Event
		if json.Unmarshal(message[2], &replyEv) != nil {
			continue
		}
		resp, err := decodeNIP46ResponseEvent(clientSK, remotePK, replyEv)
		if err != nil || resp.ID != reqID {
			continue
		}
		closeMsg, _ := json.Marshal([]any{"CLOSE", subID})
		_ = conn.Write(ctx, websocket.MessageText, closeMsg)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if resp.Error != "" {
			return "", fmt.Errorf("remote signer error: %s", resp.Error)
		}
		return resp.Result, nil
	}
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
		res, err := callNIP46Relay(ctx, relay, sk, remotePK, method, params)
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
