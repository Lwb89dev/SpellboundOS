package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
)

// storeServer is a relay and a file server in one.
func storeServer(t *testing.T, events func(base string) []nostr.Event, files map[string][]byte) string {
	t.Helper()
	var base string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw, ok := files[r.URL.Path]; ok {
			_, _ = w.Write(raw)
			return
		}
		if r.URL.Path == "/plain" {
			http.Redirect(w, r, "http://example.org/app.wasm", http.StatusFound)
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, raw, err := ws.Read(ctx)
		var req []json.RawMessage
		if err != nil || json.Unmarshal(raw, &req) != nil || len(req) != 5 || !strings.Contains(string(raw), `"#f":["spellboundos-wasm32"]`) {
			t.Errorf("unexpected question: %s", raw)
			return
		}
		send := func(v ...any) {
			data, _ := json.Marshal(v)
			_ = ws.Write(ctx, websocket.MessageText, data)
		}
		send("NOTICE", "hello")
		for _, ev := range events(base) {
			send("EVENT", req[1], ev)
		}
		send("EOSE", req[1])
		_, _, _ = ws.Read(ctx) // until the phone hangs up
	}))
	t.Cleanup(server.Close)
	base = server.URL
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", file)
	return base
}

func TestStoreFromRelayToBundle(t *testing.T) {
	authorHostsPublic = false // the test server is on this machine
	t.Cleanup(func() { authorHostsPublic = true })
	raw, err := os.ReadFile("../../watchapps/testdata/tea.wasm")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../../sdk/examples/tea/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	wasm, err := watchapps.Pack(raw, manifest)
	if err != nil {
		t.Fatal(err)
	}
	key := nostr.Generate()
	base := storeServer(t, func(base string) []nostr.Event {
		app, rel, asset, err := watchapps.Events(wasm, watchapps.Listing{Summary: "Tea", Description: "Tea timer",
			Repository: "https://codeberg.org/example/tea",
			// The first three fail in different ways; the last one has the file.
			URLs: []string{base + "/gone.wasm", base + "/plain", base + "/other.wasm", base + "/tea.wasm"}}, key.Public(), nostr.Now())
		if err != nil {
			t.Error(err)
		}
		for _, ev := range []*nostr.Event{&app, &rel, &asset} {
			if err := ev.Sign(key); err != nil {
				t.Error(err)
			}
		}
		return []nostr.Event{asset, rel, app}
	}, map[string][]byte{"/tea.wasm": wasm, "/other.wasm": raw})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	relay := strings.Replace(base, "https:", "wss:", 1)
	res := run(ctx, request{Operation: "store_list", Relays: []string{relay, "wss://127.0.0.1:1"}}, nil)
	list, ok := res.Store.(storeList)
	if !ok || len(list.Apps) != 1 || len(list.Failed) != 1 || list.Apps[0].ID != "dev.spellbound.tea" {
		t.Fatalf("%+v", res)
	}
	res = run(ctx, request{Operation: "store_fetch", Event: list.Apps[0].Asset}, nil)
	file, ok := res.Store.(storeFile)
	if !ok || len(file.Permissions) != 1 || file.Permissions[0] != watchapps.PermVibrate {
		t.Fatalf("%+v", res)
	}
	bundle, err := base64.StdEncoding.DecodeString(file.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	asset, got, err := watchapps.DecodeBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := watchapps.VerifyAsset(asset, got); err != nil {
		t.Fatal("the watch would refuse it:", err)
	}
}

func TestStoreFromCatalogueAlone(t *testing.T) {
	raw, err := os.ReadFile("../../watchapps/testdata/tea.wasm")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../../sdk/examples/tea/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	wasm, err := watchapps.Pack(raw, manifest)
	if err != nil {
		t.Fatal(err)
	}
	key := nostr.Generate()
	app, rel, asset, err := watchapps.Events(wasm, watchapps.Listing{Summary: "Tea", Description: "Tea timer",
		Repository: "https://codeberg.org/example/tea"}, key.Public(), nostr.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []*nostr.Event{&app, &rel, &asset} {
		if err := ev.Sign(key); err != nil {
			t.Fatal(err)
		}
	}
	index, err := json.Marshal(watchapps.CatalogEvents{Version: 1, Events: []nostr.Event{app, rel, asset}})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"/store/catalog.json": index, "/store/" + watchapps.CatalogFile(asset): wasm}
	base := storeServer(t, nil, files) + "/store/"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sources := []string{"wss://127.0.0.1:1", base} // every relay may be gone
	list, ok := run(ctx, request{Operation: "store_list", Relays: sources}, nil).Store.(storeList)
	if !ok || len(list.Apps) != 1 || len(list.Failed) != 1 {
		t.Fatalf("%+v", list)
	}
	if file, ok := run(ctx, request{Operation: "store_fetch", Event: list.Apps[0].Asset, Relays: sources}, nil).Store.(storeFile); !ok || file.ID != "dev.spellbound.tea" {
		t.Fatalf("%+v", file)
	}
	files["/store/"+watchapps.CatalogFile(asset)] = raw // the catalogue changes the file
	if got := run(ctx, request{Operation: "store_fetch", Event: list.Apps[0].Asset, Relays: sources}, nil); got.Error != "file_refused" {
		t.Fatalf("%+v", got)
	}
}

// One relay that accepts and then says nothing must not hold up the rest.
func TestStoreDoesNotWaitForASilentRelay(t *testing.T) {
	release := make(chan struct{})
	silent := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer silent.Close()
	defer close(release)
	base := storeServer(t, func(string) []nostr.Event { return nil }, nil)
	start := time.Now()
	res := run(context.Background(), request{Operation: "store_list", Relays: []string{
		strings.Replace(silent.URL, "https:", "wss:", 1), strings.Replace(base, "https:", "wss:", 1)}}, nil)
	list, ok := res.Store.(storeList)
	if !ok || len(list.Failed) != 1 || time.Since(start) > relayGrace+2*time.Second {
		t.Fatalf("%+v after %v", res, time.Since(start))
	}
}

func TestStoreErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for want, req := range map[string]request{
		"bad_relays":         {Operation: "store_list", Relays: []string{"ws://relay.example.org"}},
		"relays_unreachable": {Operation: "store_list", Relays: []string{"wss://127.0.0.1:1"}},
		"bad_event":          {Operation: "store_fetch", Event: `{"kind":3063}`},
	} {
		if got := run(ctx, req, nil); got.Error != want || got.Store != nil {
			t.Errorf("%s: %+v", want, got)
		}
	}
}

// An author's address may not lead the phone into its own network.
func TestAuthorAddressesStayOnTheInternet(t *testing.T) {
	served := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { served = true }))
	defer server.Close()
	client := storeClient(true)
	client.Transport.(*http.Transport).TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	for _, address := range []string{server.URL + "/app.wasm", "https://127.0.0.1:1/a", "https://[::1]:1/a", "https://192.168.1.1/a", "https://169.254.169.254/a", "https://10.0.0.1/a"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := download(ctx, client, address, 1<<10)
		cancel()
		if !errors.Is(err, errPrivateHost) {
			t.Errorf("%s: %v", address, err)
		}
	}
	if served {
		t.Fatal("the local server was reached")
	}
}

func TestPublicAddr(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "140.82.112.3": true, "2606:4700::1111": true, "::ffff:1.1.1.1": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.100.100.100": false, "100.64.0.1": false, "198.18.0.1": false, "0.0.0.0": false, "255.255.255.255": false,
		"224.0.0.1": false, "::1": false, "fe80::1": false, "fd00::1": false, "fec0::1": false, "::ffff:192.168.1.1": false,
		"64:ff9b::c0a8:101": false, "2002:c0a8:101::1": false, "2001:0:4136:e378::1": false, "2001:db8::1": false,
	} {
		if got := publicAddr(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}
