package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
)

// profile is the name an account chose for itself (kind 0, NIP-01 and NIP-24).
type profile struct {
	Name   string `json:"name"`             // the one to show
	Handle string `json:"handle,omitempty"` // the user name, when it is another one
}

const maxProfileBytes = 64 << 10

// readProfile checks that ev is a profile signed by pk and takes the names from it.
func readProfile(pk nostr.PubKey, ev nostr.Event) (profile, error) {
	if ev.Kind != nostr.KindProfileMetadata || ev.PubKey != pk || len(ev.Content) > maxProfileBytes ||
		!ev.CheckID() || !ev.VerifySignature() {
		return profile{}, errors.New("not a profile of this account")
	}
	var fields map[string]any // strangers' clients write all sorts of things here
	if err := json.Unmarshal([]byte(ev.Content), &fields); err != nil {
		return profile{}, err
	}
	text := func(key string) string {
		s, _ := fields[key].(string)
		return watchapps.ShownText(s, 60, false)
	}
	p := profile{Name: text("display_name"), Handle: text("name")}
	if p.Name == "" {
		p.Name = p.Handle
	}
	if p.Handle == p.Name {
		p.Handle = ""
	}
	return p, nil
}

// findProfile asks the relays for the profile of an account; the newest wins.
func findProfile(ctx context.Context, value string, relays []string) response {
	pk, err := publicKey(value)
	if err != nil {
		return response{Error: "invalid_public"}
	}
	clean, err := relayList(relays)
	if err != nil {
		return response{Error: "bad_relays"}
	}
	ctx, cancel := context.WithTimeout(ctx, relayWait)
	defer cancel()
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		best     profile
		newest   nostr.Timestamp = -1
		answered bool
	)
	filter := nostr.Filter{Kinds: []nostr.Kind{nostr.KindProfileMetadata}, Authors: []nostr.PubKey{pk}, Limit: 1}
	for _, relay := range clean {
		wg.Add(1)
		go func() {
			defer wg.Done()
			events, err := relayEvents(ctx, relay, filter)
			mu.Lock()
			defer mu.Unlock()
			answered = answered || err == nil
			for _, ev := range events {
				if ev.CreatedAt <= newest {
					continue
				}
				if p, err := readProfile(pk, ev); err == nil {
					best, newest = p, ev.CreatedAt
				}
			}
		}()
	}
	wg.Wait()
	if newest < 0 && !answered {
		return response{Error: "relays_unreachable"}
	}
	return response{Profile: &best}
}
