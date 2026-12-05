//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"fiatjaf.com/nostr"
)

// RelayHealth tracks recent latency, success/error counts, and backoff for one Nostr relay.
type RelayHealth struct {
	URL           string        `json:"url"`
	SuccessCount  uint64        `json:"success_count"`
	ErrorCount    uint64        `json:"error_count"`
	LastLatency   time.Duration `json:"last_latency,omitempty"`
	LastSuccessAt time.Time     `json:"last_success_at,omitempty"`
	LastError     string        `json:"last_error,omitempty"`
	BackoffUntil  time.Time     `json:"backoff_until,omitempty"`
}

// RelayPool fans out Nostr reads and writes across multiple configured relays with deduplication.
type RelayPool struct {
	mu     sync.Mutex
	health map[string]*RelayHealth
	now    func() time.Time
}

func newRelayPool() *RelayPool {
	return &RelayPool{
		health: make(map[string]*RelayHealth),
		now:    time.Now,
	}
}

func (p *RelayPool) entryLocked(url string) *RelayHealth {
	h, ok := p.health[url]
	if !ok {
		h = &RelayHealth{URL: url}
		p.health[url] = h
	}
	return h
}

func (p *RelayPool) recordResult(url string, latency time.Duration, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now().UTC()
	h := p.entryLocked(url)
	if err == nil {
		h.SuccessCount++
		h.LastLatency = latency
		h.LastSuccessAt = now
		h.LastError = ""
		h.BackoffUntil = time.Time{}
		return
	}
	h.ErrorCount++
	h.LastError = err.Error()
	// Exponential backoff capped at 5 minutes when a relay repeatedly fails.
	shift := min(h.ErrorCount-1, 4)
	backoff := (15 * time.Second) << shift
	if backoff > 5*time.Minute {
		backoff = 5 * time.Minute
	}
	h.BackoffUntil = now.Add(backoff)
}

func (p *RelayPool) Snapshot() []RelayHealth {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]RelayHealth, 0, len(p.health))
	for _, h := range p.health {
		out = append(out, *h)
	}
	slices.SortFunc(out, func(a, b RelayHealth) int { return strings.Compare(a.URL, b.URL) })
	return out
}

func configuredRelays(cfg OSConfig) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	if cfg.RelayURL != "" {
		add(cfg.RelayURL)
	}
	for _, u := range cfg.RelayURLs {
		add(u)
	}
	return out
}

// Query fans out filters across all provided relays in parallel, deduplicating verified events.
func (p *RelayPool) Query(ctx context.Context, relays []string, filters ...nostr.Filter) ([]nostr.Event, error) {
	if len(relays) == 0 {
		return nil, errors.New("no relays configured")
	}
	type result struct {
		events []nostr.Event
		err    error
	}
	ch := make(chan result, len(relays))
	for _, relay := range relays {
		go func(url string) {
			start := time.Now()
			evs, err := queryRelay(ctx, url, filters...)
			p.recordResult(url, time.Since(start), err)
			ch <- result{events: evs, err: err}
		}(relay)
	}

	seen := make(map[nostr.ID]bool)
	var merged []nostr.Event
	var errs []error
	succeeded := 0
	for range relays {
		res := <-ch
		if res.err != nil {
			errs = append(errs, res.err)
			continue
		}
		succeeded++
		for _, ev := range res.events {
			if !seen[ev.ID] {
				seen[ev.ID] = true
				merged = append(merged, ev)
			}
		}
	}
	slices.SortFunc(merged, newestFirst)
	if succeeded == 0 {
		return nil, errors.Join(errs...)
	}
	return merged, nil
}

// Publish sends a signed event to all configured relays in parallel and succeeds if at least one accepts it.
func (p *RelayPool) Publish(ctx context.Context, relays []string, ev nostr.Event) (accepted int, err error) {
	if len(relays) == 0 {
		return 0, errors.New("no relays configured")
	}
	if !ev.CheckID() || !ev.VerifySignature() {
		return 0, errors.New("refusing to publish invalid Nostr event")
	}
	type res struct {
		err error
	}
	ch := make(chan res, len(relays))
	for _, relay := range relays {
		go func(url string) {
			start := time.Now()
			e := publishRelayEvent(ctx, url, ev)
			p.recordResult(url, time.Since(start), e)
			ch <- res{err: e}
		}(relay)
	}
	var errs []error
	for range relays {
		r := <-ch
		if r.err != nil {
			errs = append(errs, r.err)
		} else {
			accepted++
		}
	}
	if accepted == 0 {
		return 0, errors.Join(errs...)
	}
	return accepted, nil
}

func runRelayCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.store == nil || rt.relays == nil {
		return errors.New("relay pool unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "list") {
		list := configuredRelays(rt.store.Config())
		if len(list) == 0 {
			fmt.Fprintln(out, "Relays: none configured (use: relay add wss://...)")
			return nil
		}
		for _, u := range list {
			fmt.Fprintln(out, u)
		}
		return nil
	}
	switch args[0] {
	case "add":
		if len(args) != 2 {
			return errors.New("usage: relay add <wss://...>")
		}
		if _, err := validateRelayURL(args[1]); err != nil {
			return err
		}
		_, err := rt.store.UpdateConfig(func(c *OSConfig) error {
			if c.RelayURL == "" {
				c.RelayURL = args[1]
			}
			for _, existing := range c.RelayURLs {
				if existing == args[1] {
					return nil
				}
			}
			c.RelayURLs = append(c.RelayURLs, args[1])
			return nil
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Added relay %s\n", args[1])
		return nil
	case "remove":
		if len(args) != 2 {
			return errors.New("usage: relay remove <url>")
		}
		_, err := rt.store.UpdateConfig(func(c *OSConfig) error {
			if c.RelayURL == args[1] {
				c.RelayURL = ""
			}
			filtered := c.RelayURLs[:0]
			for _, u := range c.RelayURLs {
				if u != args[1] {
					filtered = append(filtered, u)
				}
			}
			c.RelayURLs = filtered
			if c.RelayURL == "" && len(c.RelayURLs) > 0 {
				c.RelayURL = c.RelayURLs[0]
			}
			return nil
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Removed relay %s\n", args[1])
		return nil
	case "health":
		snaps := rt.relays.Snapshot()
		if len(snaps) == 0 {
			fmt.Fprintln(out, "No relay health telemetry yet.")
			return nil
		}
		for _, h := range snaps {
			fmt.Fprintf(out, "%s ok=%d err=%d latency=%s",
				h.URL, h.SuccessCount, h.ErrorCount, h.LastLatency.Truncate(time.Millisecond))
			if h.LastError != "" {
				fmt.Fprintf(out, " last_err=%q", h.LastError)
			}
			fmt.Fprintln(out)
		}
		return nil
	default:
		return errors.New("usage: relay list | add <url> | remove <url> | health")
	}
}
