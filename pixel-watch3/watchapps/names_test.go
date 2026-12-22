package watchapps

import (
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func TestNamesThatCanDisguiseThemselves(t *testing.T) {
	for _, name := range []string{
		"Tea\u200b", "T\u200dea", "\u202eaeT", "Tea\u0085", "Te\u00ada", "Tea\U000E0041", "Te\ufeffa", "Tea\ue000",
		"T\u0435a",            // Latin with one Cyrillic letter
		"Pay\u03c1al",         // Latin with one Greek letter
		"e\u0301\u0302\u0303", // a pile of accents
		"Tea\u2028",
	} {
		if validName(name) {
			t.Errorf("%q accepted", name)
		}
	}
	for _, name := range []string{"Tea", "Caf\u00e9", "\u0427\u0430\u0439", "\u03a4\u03c3\u03ac\u03b9", "\u304a\u8336\u30bf\u30a4\u30de\u30fc", "Tea \u30bf\u30a4\u30de\u30fc \u8336", "\ucc28 Tea", "\u091a\u093e\u092f", "\u0634\u0627\u064a", "T\u00e8 2"} {
		if !validName(name) {
			t.Errorf("%q refused", name)
		}
	}
}

func TestSkeleton(t *testing.T) {
	for _, name := range []string{"Tea", "TEA", "T e a", "\u0422\u0435\u0430", "\uff34\uff45\uff41", "T\u00e9a", "T-e-a!", "T\u00e8\u00e1"} {
		if Skeleton(name) != Skeleton("Tea") {
			t.Errorf("%q does not look like Tea: %q", name, Skeleton(name))
		}
	}
	for _, pair := range [][2]string{{"Paypal", "PayPaI"}, {"Modern", "Modem"}, {"Wallet", "VVallet"}, {"Google", "G00gle"}} {
		if Skeleton(pair[0]) != Skeleton(pair[1]) {
			t.Errorf("%q and %q: %q %q", pair[0], pair[1], Skeleton(pair[0]), Skeleton(pair[1]))
		}
	}
	for _, other := range []string{"Tee", "Timer", "Chai"} {
		if Skeleton(other) == Skeleton("Tea") {
			t.Errorf("%q looks like Tea", other)
		}
	}
}

func TestShownTextDropsInvisibleCharacters(t *testing.T) {
	got := ShownText("a\u200bb\u0085c\u2028d\U000E0041e\u202ef", 100, false)
	if got != "abc def" {
		t.Fatalf("%q", got)
	}
}

func signedRelease(t *testing.T, key nostr.SecretKey, name string, at nostr.Timestamp) []nostr.Event {
	t.Helper()
	wasm, err := Pack(module(t, "probe"), []byte(strings.Replace(string(manifestJSON("1.0.0", PermVibrate, PermSteps)), `"Probe"`, `"`+name+`"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	l := Listing{Summary: "s", Description: "d", Repository: "https://example.org/r", URLs: []string{"https://example.org/f.wasm"}}
	app, rel, asset, err := Events(wasm, l, key.Public(), at)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []*nostr.Event{&app, &rel, &asset} {
		if err := ev.Sign(key); err != nil {
			t.Fatal(err)
		}
	}
	return []nostr.Event{app, rel, asset}
}

func TestCatalogMarksLookalikesAndPutsCheckedAppsFirst(t *testing.T) {
	now := nostr.Now()
	real, fake, late := nostr.Generate(), nostr.Generate(), nostr.Generate()
	hostedEvents := signedRelease(t, real, "Tea", now-1000)
	events := append(hostedEvents, signedRelease(t, fake, "\u0422\u0435\u0430", now)...) // all Cyrillic
	events = append(events, signedRelease(t, late, "Future", nostr.Timestamp(time.Now().Add(48*time.Hour).Unix()))...)
	offers := Catalog(events, Hosted(hostedEvents))
	if len(offers) != 2 {
		t.Fatalf("the app from the future is offered: %+v", offers)
	}
	if !offers[0].Hosted || offers[0].Pubkey != real.Public().Hex() || offers[1].Hosted {
		t.Fatalf("the checked app is not first: %+v", offers)
	}
	if offers[0].Lookalike || !offers[1].Lookalike {
		t.Fatalf("only the copy from the relays should be marked: %+v", offers)
	}
}
