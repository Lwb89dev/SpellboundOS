package watchapps

import (
	"slices"
	"strings"
	"testing"

	"fiatjaf.com/nostr"
)

func publish(t *testing.T, key nostr.SecretKey, version string, at nostr.Timestamp, change func(*Listing)) []nostr.Event {
	t.Helper()
	l := Listing{Summary: "Sum", Description: "Text", ReleaseNotes: "notes " + version,
		Repository: "https://codeberg.org/example/probe", URLs: []string{"https://files.example.org/a.wasm"}}
	if change != nil {
		change(&l)
	}
	app, rel, asset, err := Events(probe(t, version), l, key.Public(), at)
	if err != nil {
		t.Fatal(err)
	}
	out := []nostr.Event{app, rel, asset}
	for i := range out {
		id := out[i].ID
		if err := out[i].Sign(key); err != nil || out[i].ID != id {
			t.Fatalf("signing changed the event: %v", err)
		}
	}
	return out
}

func TestCatalogOffersTheNewestRelease(t *testing.T) {
	key := nostr.Generate()
	events := slices.Concat(
		publish(t, key, "1.10.0", 300, nil),
		publish(t, key, "1.9.0", 400, nil), // a fix of an old line, published later
		publish(t, key, "2.0.0-beta.1", 500, func(l *Listing) { l.Channel = "beta" }),
	)
	slices.Reverse(events) // relays promise no order
	events = append(events, events...)
	got := Catalog(events, nil)
	if len(got) != 1 || got[0].Version != "1.10.0" || got[0].Notes != "notes 1.10.0" ||
		got[0].Pubkey != key.Public().Hex() || !strings.HasPrefix(got[0].Author, "npub1") {
		t.Fatalf("%+v", got)
	}
	asset, urls, err := ParseAsset(got[0].Asset)
	if err != nil || len(urls) != 1 {
		t.Fatalf("%v %v", urls, err)
	}
	if _, err := VerifyAsset(asset, probe(t, "1.10.0")); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogKeepsTwoAuthorsApart(t *testing.T) {
	a, b := nostr.Generate(), nostr.Generate()
	got := Catalog(slices.Concat(publish(t, a, "1.0.0", 10, nil), publish(t, b, "9.0.0", 20, nil)), nil)
	if len(got) != 2 || got[0].Pubkey != b.Public().Hex() || got[1].Version != "1.0.0" {
		t.Fatalf("%+v", got)
	}
}

func TestCatalogLeavesOutWhatDoesNotAddUp(t *testing.T) {
	key, thief := nostr.Generate(), nostr.Generate()
	good := publish(t, key, "1.0.0", 10, nil)
	other := publish(t, thief, "9.9.9", 20, nil)
	changed := func(i int, f func(*nostr.Event)) []nostr.Event {
		out := publish(t, key, "1.0.0", 10, nil)
		f(&out[i])
		return out
	}
	for name, events := range map[string][]nostr.Event{
		"no file":        good[:2],
		"no release":     {good[0], good[2]},
		"mixed authors":  {good[0], other[1], other[2]},
		"changed text":   changed(0, func(e *nostr.Event) { e.Content = "trust me" }),
		"changed author": changed(2, func(e *nostr.Event) { e.PubKey = thief.Public() }),
		"no address":     publish(t, key, "1.0.0", 10, func(l *Listing) { l.URLs = nil }),
	} {
		if got := Catalog(events, nil); len(got) != 0 {
			t.Errorf("%s: offered %+v", name, got)
		}
	}
	// A forged copy with the id of a true event must not hide the true one.
	forged := good[2]
	forged.Content = "x"
	if got := Catalog(append([]nostr.Event{forged}, good...), nil); len(got) != 1 {
		t.Fatalf("hidden by a forgery: %+v", got)
	}
}

func TestCatalogueHostsAFileWithoutAnAddress(t *testing.T) {
	events := publish(t, nostr.Generate(), "1.0.0", 10, func(l *Listing) { l.URLs = nil })
	if got := Catalog(events, Hosted(events)); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if got := Catalog(events, Hosted(events[:2])); len(got) != 0 {
		t.Fatalf("offered without a file: %+v", got)
	}
	bad := nostr.Event{Kind: KindAsset, Tags: nostr.Tags{{"x", "../../secret"}}}
	if CatalogFile(bad) != "" || len(Hosted([]nostr.Event{bad})) != 0 {
		t.Fatal("a hash that is a path was accepted")
	}
}

func TestOpenLicense(t *testing.T) {
	for license, want := range map[string]bool{"MIT": true, "GPL-3.0-or-later": true, "MIT OR Apache-2.0": true, "MIT AND ISC": true,
		"": false, "Proprietary": false, "MIT AND Proprietary": false, "LicenseRef-Mine": false, "CC-BY-NC-4.0": false, "(MIT)": false} {
		if OpenLicense(license) != want {
			t.Errorf("%q: %v", license, !want)
		}
	}
}

func TestShownText(t *testing.T) {
	if got := ShownText(" a‮b\x00\tc\n"+strings.Repeat("x", 50), 8, false); got != "ab c xxx…" {
		t.Fatalf("%q", got)
	}
	if got := ShownText("one\ntwo", 80, true); got != "one\ntwo" {
		t.Fatalf("%q", got)
	}
}

// Two authors with one name: both are marked, unless a catalogue has one of
// them; then only the app that comes from relays alone is.
func TestCatalogMarksLookalikes(t *testing.T) {
	a, b := nostr.Generate(), nostr.Generate()
	ea, eb := publish(t, a, "1.0.0", 10, nil), publish(t, b, "1.0.1", 20, nil) // two files, two hashes
	marked := func(offers []Offer) map[string]bool {
		out := map[string]bool{}
		for _, o := range offers {
			out[o.Pubkey] = o.Lookalike
		}
		return out
	}
	if got := marked(Catalog(slices.Concat(ea, eb), nil)); !got[a.Public().Hex()] || !got[b.Public().Hex()] {
		t.Fatalf("on relays only: %v", got)
	}
	got := Catalog(slices.Concat(ea, eb), Hosted(ea))
	if len(got) != 2 || got[0].Pubkey != a.Public().Hex() || !got[0].Hosted {
		t.Fatalf("the catalogue's app does not come first: %+v", got)
	}
	if m := marked(got); m[a.Public().Hex()] || !m[b.Public().Hex()] {
		t.Fatalf("with one in a catalogue: %v", m)
	}
	if m := marked(Catalog(slices.Concat(ea, eb), Hosted(slices.Concat(ea, eb)))); !m[a.Public().Hex()] || !m[b.Public().Hex()] {
		t.Fatalf("both in a catalogue: %v", m)
	}
	one := Catalog(ea, nil)
	if one[0].Lookalike {
		t.Fatal("a single app marked")
	}
	none := []Offer{{Name: "🍵", Pubkey: "a"}, {Name: "!!", Pubkey: "b"}}
	if markLookalikes(none); none[0].Lookalike || none[1].Lookalike {
		t.Fatal("names without letters marked as alike")
	}
}
