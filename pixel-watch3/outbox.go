//go:build linux

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
)

const (
	outboxFileName   = "outbox.json"
	maxOutboxEntries = 64
)

// PendingAction is a watch-initiated Nostr interaction queued for NIP-46 signing and relay publication.
type PendingAction struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"` // reaction, reply, road_vote
	TargetEventID   string    `json:"target_event_id"`
	TargetAuthorHex string    `json:"target_author_hex,omitempty"`
	Content         string    `json:"content,omitempty"`
	StillThere      bool      `json:"still_there,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	Attempts        int       `json:"attempts"`
	LastError       string    `json:"last_error,omitempty"`
}

// publishRelayEvent publishes a verified signed Nostr event and waits for NIP-20 OK confirmation.
func publishRelayEvent(ctx context.Context, relay string, ev nostr.Event) error {
	if !ev.CheckID() || !ev.VerifySignature() {
		return errors.New("refusing to publish unsigned or invalid Nostr event")
	}
	parsed, err := validateRelayURL(relay)
	if err != nil {
		return err
	}
	if err := requireRelayAllowed(parsed.String()); err != nil {
		return err
	}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	conn, _, err := websocket.Dial(ctx, parsed.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(nip46ReadLimit)

	msg, err := json.Marshal([]any{"EVENT", ev})
	if err != nil {
		return err
	}
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return err
	}

	wantID := ev.ID.Hex()
	for range 32 {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var frame []json.RawMessage
		if json.Unmarshal(data, &frame) != nil || len(frame) < 3 {
			continue
		}
		var verb, id string
		var accepted bool
		if json.Unmarshal(frame[0], &verb) != nil || verb != "OK" {
			continue
		}
		if json.Unmarshal(frame[1], &id) != nil || id != wantID {
			continue
		}
		if json.Unmarshal(frame[2], &accepted) != nil {
			continue
		}
		var reason string
		if len(frame) >= 4 {
			_ = json.Unmarshal(frame[3], &reason)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if !accepted {
			return fmt.Errorf("relay rejected event %s: %s", wantID[:12], reason)
		}
		return nil
	}
	return errors.New("relay did not acknowledge EVENT with OK")
}

// ErrOutboxFlushInProgress prevents concurrent Flush calls from double-sending actions.
var ErrOutboxFlushInProgress = errors.New("outbox flush already in progress")

// ActionOutbox queues offline watch reactions, replies, and Roadstr votes and flushes them via NIP-46.
type ActionOutbox struct {
	mu       sync.Mutex
	rt       *osRuntime
	entries  []PendingAction
	flushing bool
}

func newActionOutbox(rt *osRuntime) *ActionOutbox {
	o := &ActionOutbox{rt: rt}
	o.load()
	return o
}

func (o *ActionOutbox) load() {
	if o.rt == nil || o.rt.store == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, dir := range o.rt.store.SearchDirs() {
		if dir == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, outboxFileName))
		if err != nil {
			continue
		}
		var list []PendingAction
		if json.Unmarshal(raw, &list) == nil {
			if len(list) > maxOutboxEntries {
				list = list[len(list)-maxOutboxEntries:]
			}
			o.entries = list
			return
		}
	}
}

func (o *ActionOutbox) saveLocked() error {
	if o.rt == nil || o.rt.store == nil {
		return nil
	}
	dir, err := o.rt.store.StateDir()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(o.entries, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, outboxFileName), append(raw, '\n'), 0o600)
}

func (o *ActionOutbox) List() []PendingAction {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]PendingAction, len(o.entries))
	copy(out, o.entries)
	return out
}

func (o *ActionOutbox) Enqueue(action PendingAction) (PendingAction, error) {
	switch action.Kind {
	case "reaction", "reply":
		if _, err := nostr.IDFromHex(action.TargetEventID); err != nil {
			return PendingAction{}, errors.New("invalid target event ID hex")
		}
		if _, err := nostr.PubKeyFromHex(action.TargetAuthorHex); err != nil {
			return PendingAction{}, errors.New("invalid target author pubkey hex")
		}
		if action.Kind == "reaction" && action.Content == "" {
			action.Content = "+"
		}
		if action.Kind == "reply" && strings.TrimSpace(action.Content) == "" {
			return PendingAction{}, errors.New("reply text cannot be empty")
		}
	case "road_vote":
		if _, err := nostr.IDFromHex(action.TargetEventID); err != nil {
			return PendingAction{}, errors.New("invalid road report ID hex")
		}
	default:
		return PendingAction{}, fmt.Errorf("unknown action kind %q", action.Kind)
	}
	action.ID = randomRequestID()
	action.CreatedAt = time.Now().UTC()

	o.mu.Lock()
	defer o.mu.Unlock()
	o.entries = append(o.entries, action)
	if len(o.entries) > maxOutboxEntries {
		o.entries = o.entries[len(o.entries)-maxOutboxEntries:]
	}
	if err := o.saveLocked(); err != nil {
		return PendingAction{}, err
	}
	return action, nil
}

func (o *ActionOutbox) Clear() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.entries = nil
	return o.saveLocked()
}

// Flush signs queued actions through the configured NIP-46 remote signer and publishes them to the relay.
func (o *ActionOutbox) Flush(ctx context.Context) (sent int, remaining int, err error) {
	if o.rt == nil || o.rt.store == nil || o.rt.signer == nil {
		return 0, 0, errors.New("outbox dependencies unavailable")
	}
	relays := configuredRelays(o.rt.store.Config())
	if len(relays) == 0 {
		return 0, len(o.List()), errors.New("no relay configured (use: relay add wss://...)")
	}
	if o.rt.privacy != nil {
		if err := o.rt.privacy.CheckDirectNetwork("outbox.flush", relays[0]); err != nil {
			return 0, len(o.List()), err
		}
	}
	if !o.rt.signer.Status().Configured {
		return 0, len(o.List()), errors.New("no NIP-46 remote signer configured (use: signer pair bunker://...)")
	}

	o.mu.Lock()
	if o.flushing {
		rem := len(o.entries)
		o.mu.Unlock()
		return 0, rem, ErrOutboxFlushInProgress
	}
	if len(o.entries) == 0 {
		o.mu.Unlock()
		return 0, 0, nil
	}
	o.flushing = true
	pending := make([]PendingAction, len(o.entries))
	copy(pending, o.entries)
	o.mu.Unlock()

	defer func() {
		o.mu.Lock()
		o.flushing = false
		o.mu.Unlock()
	}()

	if o.rt.power != nil {
		wl := o.rt.power.AcquireWakeLock("outbox-flush", "publish nostr actions", 20*time.Second)
		defer o.rt.power.ReleaseWakeLock(wl)
	}

	sentIDs := make(map[string]bool, len(pending))
	failedByID := make(map[string]PendingAction, len(pending))
	var errs []error
	for _, act := range pending {
		var signed nostr.Event
		var signErr error
		switch act.Kind {
		case "reaction":
			signed, signErr = o.rt.signer.SignReaction(ctx, act.TargetEventID, act.TargetAuthorHex, act.Content)
		case "reply":
			signed, signErr = o.rt.signer.SignEvent(ctx, nostr.Event{
				Kind:    kindComment,
				Content: act.Content,
				Tags:    nostr.Tags{{"e", act.TargetEventID}, {"p", act.TargetAuthorHex}},
			})
		case "road_vote":
			signed, signErr = o.rt.signer.SignRoadVote(ctx, act.TargetEventID, act.StillThere)
		default:
			signErr = fmt.Errorf("unsupported kind %q", act.Kind)
		}
		if signErr != nil {
			act.Attempts++
			act.LastError = signErr.Error()
			failedByID[act.ID] = act
			errs = append(errs, signErr)
			continue
		}
		var pubErr error
		if o.rt.relays != nil {
			_, pubErr = o.rt.relays.Publish(ctx, relays, signed)
		} else {
			pubErr = publishRelayEvent(ctx, relays[0], signed)
		}
		if pubErr != nil {
			act.Attempts++
			act.LastError = pubErr.Error()
			failedByID[act.ID] = act
			errs = append(errs, pubErr)
			continue
		}
		sent++
		sentIDs[act.ID] = true
		if o.rt.bus != nil {
			o.rt.bus.Publish(OSEvent{
				Topic:  "outbox",
				Type:   "published",
				Source: "outbox",
				Payload: map[string]any{
					"action_id": act.ID,
					"kind":      act.Kind,
					"event_id":  signed.ID.Hex(),
				},
			})
		}
	}

	// Merge results without losing entries enqueued concurrently during Flush.
	o.mu.Lock()
	merged := make([]PendingAction, 0, len(o.entries))
	for _, cur := range o.entries {
		if sentIDs[cur.ID] {
			continue
		}
		if updated, ok := failedByID[cur.ID]; ok {
			merged = append(merged, updated)
		} else {
			merged = append(merged, cur)
		}
	}
	o.entries = merged
	saveErr := o.saveLocked()
	remaining = len(o.entries)
	o.mu.Unlock()
	if saveErr != nil {
		errs = append(errs, saveErr)
	}
	return sent, remaining, errors.Join(errs...)
}

func runOutboxCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.outbox == nil {
		return errors.New("outbox unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "list") {
		items := rt.outbox.List()
		if len(items) == 0 {
			fmt.Fprintln(out, "Outbox: empty")
			return nil
		}
		for _, a := range items {
			fmt.Fprintf(out, "%s %-9s target=%s attempts=%d %s\n",
				a.ID[:8], a.Kind, a.TargetEventID[:12], a.Attempts, a.Content)
		}
		return nil
	}
	switch args[0] {
	case "react":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("usage: outbox react <event-id-hex> <author-hex> [glyph]")
		}
		glyph := "+"
		if len(args) == 4 {
			glyph = args[3]
		}
		act, err := rt.outbox.Enqueue(PendingAction{
			Kind:            "reaction",
			TargetEventID:   args[1],
			TargetAuthorHex: args[2],
			Content:         glyph,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Queued reaction %s\n", act.ID[:8])
		return nil
	case "reply":
		if len(args) < 4 {
			return errors.New("usage: outbox reply <event-id-hex> <author-hex> <text...>")
		}
		act, err := rt.outbox.Enqueue(PendingAction{
			Kind:            "reply",
			TargetEventID:   args[1],
			TargetAuthorHex: args[2],
			Content:         strings.Join(args[3:], " "),
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Queued reply %s\n", act.ID[:8])
		return nil
	case "vote":
		if len(args) != 3 || (args[2] != "still" && args[2] != "gone") {
			return errors.New("usage: outbox vote <report-id-hex> <still|gone>")
		}
		act, err := rt.outbox.Enqueue(PendingAction{
			Kind:          "road_vote",
			TargetEventID: args[1],
			StillThere:    args[2] == "still",
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Queued road vote %s\n", act.ID[:8])
		return nil
	case "flush":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sent, rem, err := rt.outbox.Flush(ctx)
		fmt.Fprintf(out, "Outbox flush: sent=%d remaining=%d\n", sent, rem)
		return err
	case "clear":
		if err := rt.outbox.Clear(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Outbox cleared.")
		return nil
	default:
		return errors.New("usage: outbox list | react ... | reply ... | vote ... | flush | clear")
	}
}
