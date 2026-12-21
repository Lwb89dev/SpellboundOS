// Command store-sign has the three events of a watch app signed by the author's
// own signer (NIP-46: Amber on the phone, or any other bunker). The private key
// never comes near it.
//
//	store-sign <directory with the unsigned events> <directory for the signed ones>
//
// It asks for the bunker:// address, which is not shown or stored: the address
// can hold a secret, so it is not taken from the command line.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dev.spellboundfit/watch/nostrsigner"
	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"golang.org/x/term"
)

var names = []string{"app.json", "release.json", "asset.json"}

type signer struct {
	bunker nostrsigner.BunkerURI
	client nostr.SecretKey
	auth   func(string)
}

// call asks the signer, on one relay after the other. A refusal is final.
func (s signer) call(ctx context.Context, method string, params ...string) (string, error) {
	var last error
	for _, relay := range s.bunker.Relays {
		one, cancel := context.WithTimeout(ctx, 2*time.Minute) // a person has to approve
		out, err := nostrsigner.CallRelayWithAuth(one, relay, s.client, s.bunker.RemotePubKey, method, params, s.auth)
		cancel()
		if err == nil || strings.HasPrefix(err.Error(), "remote signer error:") {
			return out, err
		}
		last = err
	}
	return "", last
}

func sign(ctx context.Context, address string, auth func(string), from, to string) error {
	bunker, err := nostrsigner.ParseBunkerURI(address)
	if err != nil {
		return errors.New("that is not a bunker:// address") // never repeat it: it can hold a secret
	}
	var events [3]nostr.Event
	for i, name := range names {
		raw, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &events[i]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if !events[i].CheckID() || events[i].PubKey != events[0].PubKey {
			return fmt.Errorf("%s was changed after it was made: run apps events again", name)
		}
	}
	s := signer{bunker, nostr.Generate(), auth}
	ok, err := s.call(ctx, "connect", bunker.RemotePubKey.Hex(), bunker.Secret, "sign_event:32267,sign_event:30063,sign_event:3063", `{"name":"SpellboundOS store"}`)
	if err != nil {
		return fmt.Errorf("the signer did not connect: %w", err)
	}
	if ok != "ack" && (bunker.Secret == "" || ok != bunker.Secret) {
		return errors.New("the signer did not connect")
	}
	key, err := s.call(ctx, "get_public_key")
	if err != nil {
		return err
	}
	if key != events[0].PubKey.Hex() {
		return errors.New("the signer holds another key than the npub the events were made for")
	}
	for i := range events {
		raw, err := s.call(ctx, "sign_event", events[i].String())
		if err != nil {
			return fmt.Errorf("%s: %w", names[i], err)
		}
		var signed nostr.Event
		if err := json.Unmarshal([]byte(raw), &signed); err != nil {
			return fmt.Errorf("%s: the answer is not an event", names[i])
		}
		if signed.ID != events[i].ID || !signed.CheckID() || !signed.VerifySignature() {
			return fmt.Errorf("%s: the signer changed the event or signed it wrong", names[i])
		}
		events[i] = signed
	}
	if err := watchapps.VerifyRelease(events[0], events[1], events[2]); err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	for i, name := range names {
		if err := os.WriteFile(filepath.Join(to, name), []byte(events[i].String()+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: store-sign <unsigned directory> <signed directory>")
		os.Exit(2)
	}
	fmt.Fprint(os.Stderr, "bunker:// address (not shown): ")
	address, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err == nil {
		fmt.Fprintln(os.Stderr, "Approve the connection and three signatures in your signer.")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		err = sign(ctx, string(address), func(page string) {
			fmt.Fprintf(os.Stderr, "The signer asks you to open: %q\n", page)
		}, os.Args[1], os.Args[2])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Signed:", os.Args[2])
}
