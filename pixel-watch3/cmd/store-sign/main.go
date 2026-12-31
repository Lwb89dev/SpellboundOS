// Command store-sign has the three events of a watch app signed by the author's
// own signer (NIP-46: Amber on the phone, or any other bunker). The private key
// never comes near it.
//
//	store-sign <directory with the unsigned events> <directory for the signed ones> …
//
// Several pairs of directories are several apps, signed over one connection.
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

var errUsedAddress = errors.New("this bunker:// address was used before, and each works for one run only: make a new connection in your signer and paste its new address")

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

// read loads the unsigned events of an app.
func read(from string) (events [3]nostr.Event, err error) {
	for i, name := range names {
		path := filepath.Join(from, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			return events, err
		}
		if err := json.Unmarshal(raw, &events[i]); err != nil {
			return events, fmt.Errorf("%s: %w", path, err)
		}
		if !events[i].CheckID() || events[i].PubKey != events[0].PubKey {
			return events, fmt.Errorf("%s was changed after it was made: run apps events again", path)
		}
	}
	return events, nil
}

// sign has the events in dirs[0], dirs[2]… signed and writes them to dirs[1], dirs[3]…
func sign(ctx context.Context, address string, auth func(string), dirs ...string) error {
	bunker, err := nostrsigner.ParseBunkerURI(address)
	if err != nil {
		return errors.New("that is not a bunker:// address") // never repeat it: it can hold a secret
	}
	var apps [][3]nostr.Event
	for i := 0; i < len(dirs); i += 2 {
		events, err := read(dirs[i])
		if err != nil {
			return err
		}
		if len(apps) > 0 && events[0].PubKey != apps[0][0].PubKey {
			return errors.New("the apps have different authors")
		}
		apps = append(apps, events)
	}
	s := signer{bunker, nostr.Generate(), auth}
	ok, err := s.call(ctx, "connect", bunker.RemotePubKey.Hex(), bunker.Secret, "sign_event:32267,sign_event:30063,sign_event:3063", `{"name":"SpellboundOS store"}`)
	// Said in two cases. The signer accepted this run on one relay, but its answer
	// got lost and the next relay was tried: then it goes on answering us. Or the
	// address was used by an earlier run, whose key is gone: then it does not.
	again := err != nil && strings.Contains(strings.ToLower(err.Error()), "already connected")
	if err != nil && !again {
		return fmt.Errorf("the signer did not connect: %w", err)
	}
	if !again && ok != "ack" && (bunker.Secret == "" || ok != bunker.Secret) {
		return errors.New("the signer did not connect")
	}
	ask, cancel := ctx, context.CancelFunc(func() {})
	if again {
		ask, cancel = context.WithTimeout(ctx, 30*time.Second)
	}
	key, err := s.call(ask, "get_public_key")
	cancel()
	if err != nil && again {
		return errUsedAddress
	}
	if err != nil {
		return err
	}
	if key != apps[0][0].PubKey.Hex() {
		return errors.New("the signer holds another key than the npub the events were made for")
	}
	for i, events := range apps {
		if err := s.signApp(ctx, events, dirs[2*i+1]); err != nil {
			return err
		}
	}
	return nil
}

// signApp writes nothing unless all three came back right.
func (s signer) signApp(ctx context.Context, events [3]nostr.Event, to string) error {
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
	if len(os.Args) < 3 || len(os.Args)%2 == 0 {
		fmt.Fprintln(os.Stderr, "usage: store-sign <unsigned directory> <signed directory> …")
		os.Exit(2)
	}
	fmt.Fprint(os.Stderr, "bunker:// address (not shown): ")
	address, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err == nil {
		fmt.Fprintln(os.Stderr, "Approve the connection and three signatures for each app in your signer.")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		err = sign(ctx, string(address), func(page string) {
			fmt.Fprintf(os.Stderr, "The signer asks you to open: %q\n", page)
		}, os.Args[1:]...)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Signed.")
}
