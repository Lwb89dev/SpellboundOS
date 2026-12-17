package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
)

// The store of watch apps: the phone reads the NIP-82 events of the relays and
// downloads the files. It applies the watch's own checks, so that what is bad
// is not offered; the watch checks everything again.

const (
	maxRelayEvents = 1500     // of one relay, in one look
	maxRelayBytes  = 16 << 20 // the same
	relayWait      = 12 * time.Second
)

type storeList struct {
	Apps   []watchapps.Offer `json:"apps"`
	Failed []string          `json:"failed,omitempty"` // relays that did not answer
}

type storeFile struct {
	ID          string                 `json:"id"`
	Version     string                 `json:"version"`
	Permissions []watchapps.Permission `json:"permissions"`
	Bundle      string                 `json:"bundle"` // base64, for the watch
}

// storeClient refuses to follow a redirect to anything but https.
func storeClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   8 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Scheme != "https" || len(via) > 4 {
				return errors.New("redirect refused")
			}
			return nil
		},
	}
}

// appFilters ask for everything a relay stores about watch apps.
func appFilters() (filters []nostr.Filter) {
	for _, kind := range []nostr.Kind{watchapps.KindApp, watchapps.KindRelease, watchapps.KindAsset} {
		filters = append(filters, nostr.Filter{Kinds: []nostr.Kind{kind}, Tags: nostr.TagMap{"f": {watchapps.Platform}}, Limit: 500})
	}
	return filters
}

// relayEvents asks one relay for the stored events that match the filters. The
// signatures are for the caller to check.
func relayEvents(ctx context.Context, relay string, filters ...nostr.Filter) ([]nostr.Event, error) {
	client := storeClient()
	defer client.CloseIdleConnections()
	conn, _, err := websocket.Dial(ctx, relay, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(256 << 10)
	const sub = "spellbound"
	req := []any{"REQ", sub}
	for _, filter := range filters {
		req = append(req, filter)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		return nil, err
	}
	var out []nostr.Event
	total := 0
	for len(out) < maxRelayEvents && total < maxRelayBytes {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return out, err
		}
		total += len(data)
		var msg []json.RawMessage
		var verb, id string
		if json.Unmarshal(data, &msg) != nil || len(msg) < 2 ||
			json.Unmarshal(msg[0], &verb) != nil || json.Unmarshal(msg[1], &id) != nil || id != sub {
			continue
		}
		switch verb {
		case "EVENT":
			var ev nostr.Event
			if len(msg) == 3 && json.Unmarshal(msg[2], &ev) == nil {
				out = append(out, ev)
			}
		case "EOSE":
			return out, nil
		case "CLOSED":
			return out, errors.New("the relay refused the question")
		}
	}
	return out, nil
}

func listStore(ctx context.Context, relays []string) response {
	clean, err := relayList(relays)
	if err != nil {
		return response{Error: "bad_relays"}
	}
	ctx, cancel := context.WithTimeout(ctx, relayWait)
	defer cancel()
	found := make([][]nostr.Event, len(clean))
	failed := make([]bool, len(clean))
	var wg sync.WaitGroup
	for i, relay := range clean {
		wg.Add(1)
		go func() {
			defer wg.Done()
			events, err := relayEvents(ctx, relay, appFilters()...)
			found[i], failed[i] = events, err != nil
		}()
	}
	wg.Wait()
	var list storeList
	var events []nostr.Event
	for i := range clean {
		events = append(events, found[i]...)
		if failed[i] {
			list.Failed = append(list.Failed, clean[i])
		}
	}
	if len(list.Failed) == len(clean) && len(events) == 0 {
		return response{Error: "relays_unreachable"}
	}
	list.Apps = watchapps.Catalog(events)
	return response{Store: list}
}

func download(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	if u, err := url.Parse(address); err != nil || u.Scheme != "https" {
		return nil, errors.New("not an https address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, watchapps.MaxAppBytes+1))
	if err == nil && len(raw) > watchapps.MaxAppBytes {
		err = errors.New("larger than an app can be")
	}
	return raw, err
}

// fetchApp downloads the file of a signed asset event and packs the two for the
// watch. One server may be down or serve something else: the next one is tried.
func fetchApp(ctx context.Context, raw string) response {
	asset, urls, err := watchapps.ParseAsset(raw)
	if err != nil || len(urls) == 0 {
		return response{Error: "bad_event"}
	}
	client := storeClient()
	defer client.CloseIdleConnections()
	failure := "download_failed"
	for _, address := range urls {
		one, cancel := context.WithTimeout(ctx, 40*time.Second)
		wasm, err := download(one, client, address)
		cancel()
		if err != nil {
			continue
		}
		m, err := watchapps.VerifyAsset(asset, wasm)
		if err != nil {
			failure = "file_refused"
			continue
		}
		return response{Store: storeFile{
			ID: m.ID, Version: m.Version, Permissions: append([]watchapps.Permission{}, m.Permissions...),
			Bundle: base64.StdEncoding.EncodeToString(watchapps.EncodeBundle(asset, wasm)),
		}}
	}
	return response{Error: failure}
}
