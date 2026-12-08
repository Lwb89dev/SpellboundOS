// Package nostrsigner shares the NIP-46 wire transport between developer tools and Android.
package nostrsigner

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip44"
	"github.com/coder/websocket"
)

const kindNIP46 nostr.Kind = 24133
const nip46ReadLimit = 64 * 1024

func ValidateRelayURL(address string) (*url.URL, error) {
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

func ParseBunkerURI(raw string) (BunkerURI, error) {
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
		if _, err := ValidateRelayURL(r); err != nil {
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

type Request struct {
	ID     string   `json:"id"`
	Method string   `json:"method"`
	Params []string `json:"params"`
}

type Response struct {
	ID     string `json:"id"`
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

func BuildRequestEvent(clientSK nostr.SecretKey, remotePK nostr.PubKey, reqID, method string, params []string) (nostr.Event, error) {
	if params == nil {
		params = []string{}
	}
	body, err := json.Marshal(Request{ID: reqID, Method: method, Params: params})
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

func DecodeResponseEvent(clientSK nostr.SecretKey, remotePK nostr.PubKey, ev nostr.Event) (Response, error) {
	if ev.Kind != kindNIP46 || ev.PubKey != remotePK {
		return Response{}, errors.New("unexpected NIP-46 response sender or kind")
	}
	if !ev.CheckID() || !ev.VerifySignature() {
		return Response{}, errors.New("NIP-46 response failed signature verification")
	}
	ck, err := nip44.GenerateConversationKey(remotePK, clientSK)
	if err != nil {
		return Response{}, err
	}
	plain, err := nip44.Decrypt(ev.Content, ck)
	if err != nil {
		return Response{}, fmt.Errorf("NIP-44 decrypt failed: %w", err)
	}
	var resp Response
	if err := json.Unmarshal([]byte(plain), &resp); err != nil {
		return Response{}, err
	}
	return resp, nil
}

func RandomRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func CallRelay(ctx context.Context, relay string, clientSK nostr.SecretKey, remotePK nostr.PubKey, method string, params []string) (string, error) {
	return CallRelayWithAuth(ctx, relay, clientSK, remotePK, method, params, nil)
}

func CallRelayWithAuth(ctx context.Context, relay string, clientSK nostr.SecretKey, remotePK nostr.PubKey, method string, params []string, auth func(string)) (string, error) {
	parsed, err := ValidateRelayURL(relay)
	if err != nil {
		return "", err
	}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 10 * time.Second, DialContext: (&net.Dialer{Timeout: 8 * time.Second}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	conn, _, err := websocket.Dial(ctx, parsed.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()
	defer conn.CloseNow()
	conn.SetReadLimit(nip46ReadLimit)

	clientPK := clientSK.Public()
	subID := "nip46-" + RandomRequestID()[:8]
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

	reqID := RandomRequestID()
	ev, err := BuildRequestEvent(clientSK, remotePK, reqID, method, params)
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
		addressed := false
		for _, tag := range replyEv.Tags {
			if len(tag) >= 2 && tag[0] == "p" && tag[1] == clientPK.Hex() {
				addressed = true
				break
			}
		}
		if !addressed {
			continue
		}
		resp, err := DecodeResponseEvent(clientSK, remotePK, replyEv)
		if err != nil || resp.ID != reqID {
			continue
		}
		if resp.Result == "auth_url" && auth != nil {
			if approval, err := url.Parse(resp.Error); err == nil && approval.Scheme == "https" && approval.Hostname() != "" && approval.User == nil {
				auth(approval.String())
				continue
			}
			return "", errors.New("invalid signer authorization address")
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
