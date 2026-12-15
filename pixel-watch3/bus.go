//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultBusSocketPath = "/run/spellbound/bus.sock"
	defaultBusHistoryCap = 64
	defaultSubBufSize    = 32
)

// OSEvent is the canonical message envelope routed between watch subsystems and IPC peers.
type OSEvent struct {
	Seq       uint64         `json:"seq"`
	Timestamp time.Time      `json:"ts"`
	Topic     string         `json:"topic"`
	Type      string         `json:"type"`
	Source    string         `json:"source"`
	Payload   map[string]any `json:"payload,omitempty"`
}

type busSubscription struct {
	id    uint64
	topic string // "" matches all topics
	ch    chan OSEvent
}

// EventBus is a lightweight, non-blocking pub/sub router for watch OS subsystems.
type EventBus struct {
	mu        sync.Mutex
	seq       atomic.Uint64
	subSeq    atomic.Uint64
	dropped   atomic.Uint64
	subs      map[uint64]*busSubscription
	hooks     map[string]func(OSEvent)
	hookOrder []string
	history   []OSEvent
	histCap   int
	logs      *RingLog
}

func newEventBus(historyCap int, logs *RingLog) *EventBus {
	if historyCap <= 0 {
		historyCap = defaultBusHistoryCap
	}
	return &EventBus{
		subs:    make(map[uint64]*busSubscription),
		hooks:   make(map[string]func(OSEvent)),
		history: make([]OSEvent, 0, historyCap),
		histCap: historyCap,
		logs:    logs,
	}
}

func (b *EventBus) SetHook(name string, fn func(OSEvent)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fn == nil {
		if _, exists := b.hooks[name]; exists {
			delete(b.hooks, name)
			for i, n := range b.hookOrder {
				if n == name {
					b.hookOrder = append(b.hookOrder[:i], b.hookOrder[i+1:]...)
					break
				}
			}
		}
		return
	}
	if _, exists := b.hooks[name]; !exists {
		b.hookOrder = append(b.hookOrder, name)
	}
	b.hooks[name] = fn
}

func (b *EventBus) Subscribe(topic string) (<-chan OSEvent, func()) {
	id := b.subSeq.Add(1)
	sub := &busSubscription{
		id:    id,
		topic: topic,
		ch:    make(chan OSEvent, defaultSubBufSize),
	}
	b.mu.Lock()
	b.subs[id] = sub
	b.mu.Unlock()

	unsubscribe := func() {
		b.mu.Lock()
		if _, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(sub.ch)
		}
		b.mu.Unlock()
	}
	return sub.ch, unsubscribe
}

func (b *EventBus) Publish(ev OSEvent) OSEvent {
	ev.Seq = b.seq.Add(1)
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.Topic == "" {
		ev.Topic = "system"
	}

	b.mu.Lock()
	if len(b.history) >= b.histCap {
		copy(b.history, b.history[1:])
		b.history[len(b.history)-1] = ev
	} else {
		b.history = append(b.history, ev)
	}
	hooks := make([]func(OSEvent), 0, len(b.hookOrder))
	for _, name := range b.hookOrder {
		if fn := b.hooks[name]; fn != nil {
			hooks = append(hooks, fn)
		}
	}
	for _, sub := range b.subs {
		if sub.topic != "" && sub.topic != ev.Topic {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			b.dropped.Add(1)
		}
	}
	b.mu.Unlock()

	for _, fn := range hooks {
		fn(ev)
	}
	return ev
}

func (b *EventBus) History(limit int) []OSEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit <= 0 || limit >= len(b.history) {
		out := make([]OSEvent, len(b.history))
		copy(out, b.history)
		return out
	}
	start := len(b.history) - limit
	out := make([]OSEvent, limit)
	copy(out, b.history[start:])
	return out
}

func (b *EventBus) Dropped() uint64 {
	return b.dropped.Load()
}

// IPCRequest and IPCResponse define the line-delimited JSON protocol over /run/spellbound/bus.sock.
type IPCRequest struct {
	Cmd   string   `json:"cmd"`
	Topic string   `json:"topic,omitempty"`
	Event *OSEvent `json:"event,omitempty"`
}

type IPCResponse struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Result any    `json:"result,omitempty"`
}

// IPCServer exposes the watch EventBus and runtime telemetry over a local Unix domain socket.
type IPCServer struct {
	socketPath string
	rt         *osRuntime
}

func newIPCServer(socketPath string, rt *osRuntime) *IPCServer {
	if socketPath == "" {
		socketPath = defaultBusSocketPath
	}
	return &IPCServer{socketPath: socketPath, rt: rt}
}

// maxIPCConns bounds the clients served at once on the local bus socket.
const maxIPCConns = 16

func (s *IPCServer) Run(ctx context.Context) error {
	dir := filepath.Dir(s.socketPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("ipc socket dir: %w", err)
	}
	// The socket is created with the process umask and only narrowed to 0600
	// afterwards; a private directory closes that window.
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("ipc socket dir: %w", err)
	}
	_ = os.Remove(s.socketPath)
	ln, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", s.socketPath, err)
	}
	_ = os.Chmod(s.socketPath, 0o600)
	defer func() {
		_ = ln.Close()
		_ = os.Remove(s.socketPath)
	}()

	if s.rt != nil && s.rt.logs != nil {
		s.rt.logs.Log("info", "ipc-bus", "listening on %s", s.socketPath)
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	var wg sync.WaitGroup
	slots := make(chan struct{}, maxIPCConns)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			// Every slot is taken: refuse instead of growing without bound.
			_ = conn.Close()
			continue
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			defer c.Close()
			s.serveConn(ctx, c)
		}(conn)
	}
	wg.Wait()
	return nil
}

func (s *IPCServer) serveConn(ctx context.Context, conn net.Conn) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 64*1024)
	enc := json.NewEncoder(conn)

	for scanner.Scan() {
		var req IPCRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			_ = enc.Encode(IPCResponse{OK: false, Error: "invalid json"})
			continue
		}
		switch req.Cmd {
		case "ping":
			_ = enc.Encode(IPCResponse{OK: true, Result: "pong"})
		case "status":
			res := map[string]any{
				"system": readSystemInfo(),
			}
			if s.rt.sup != nil {
				res["services"] = s.rt.sup.Snapshot()
			}
			if s.rt.power != nil {
				res["power"] = s.rt.power.Snapshot()
			}
			if s.rt.display != nil {
				res["display"] = s.rt.display.Info()
			}
			if s.rt.store != nil {
				res["alerts_count"] = len(s.rt.store.Alerts())
			}
			_ = enc.Encode(IPCResponse{OK: true, Result: res})
		case "wake":
			if s.rt.power != nil {
				s.rt.power.NotifyActivity("ipc")
			}
			_ = enc.Encode(IPCResponse{OK: true, Result: "awake"})
		case "alerts":
			var alerts []CachedAlert
			if s.rt.store != nil {
				alerts = s.rt.store.Alerts()
			}
			_ = enc.Encode(IPCResponse{OK: true, Result: alerts})
		case "publish":
			if req.Event == nil {
				_ = enc.Encode(IPCResponse{OK: false, Error: "missing event"})
				continue
			}
			if req.Event.Source == "" {
				req.Event.Source = "ipc"
			}
			published := s.rt.bus.Publish(*req.Event)
			_ = enc.Encode(IPCResponse{OK: true, Result: published})
		case "subscribe":
			ch, unsub := s.rt.bus.Subscribe(req.Topic)
			defer unsub()
			_ = enc.Encode(IPCResponse{OK: true, Result: "subscribed"})
			for {
				select {
				case <-ctx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					if err := enc.Encode(ev); err != nil {
						return
					}
				}
			}
		default:
			_ = enc.Encode(IPCResponse{OK: false, Error: "unknown cmd"})
		}
	}
}

func alertFromNotificationEvent(ev OSEvent) CachedAlert {
	alert := CachedAlert{
		Timestamp: ev.Timestamp,
		Category:  ev.Type,
		Source:    ev.Source,
	}
	if alert.Category == "" {
		alert.Category = "generic"
	}
	if ev.Payload != nil {
		if client, ok := ev.Payload["app"].(string); ok && client != "" {
			alert.SourceClient = client
		}
		if client, ok := ev.Payload["source_client"].(string); ok && client != "" {
			alert.SourceClient = client
		}
		if ver, ok := ev.Payload["verification_status"].(string); ok {
			alert.VerificationStatus = ver
		}
		if author, ok := ev.Payload["author"].(string); ok {
			alert.Author = author
		}
		if authorHex, ok := ev.Payload["author_hex"].(string); ok {
			alert.AuthorHex = authorHex
		}
		if eventID, ok := ev.Payload["event_id"].(string); ok {
			alert.EventID = eventID
		}
		if summary, ok := ev.Payload["summary"].(string); ok {
			alert.Summary = summary
		}
		if id, ok := ev.Payload["id"].(uint32); ok && strings.HasPrefix(ev.Source, "companion") {
			alert.PhoneID = id
		}
		if acts, ok := ev.Payload["actions"].([]string); ok && len(acts) > 0 {
			alert.Actions = append([]string(nil), acts...)
		}
		if mask, ok := ev.Payload["reply_mask"].(uint8); ok {
			alert.ReplyMask = mask
		}
		switch v := ev.Payload["sats"].(type) {
		case float64:
			if v > 0 {
				alert.Sats = uint64(v)
			}
		case uint64:
			alert.Sats = v
		case int:
			if v > 0 {
				alert.Sats = uint64(v)
			}
		case string:
			if n, err := strconv.ParseUint(v, 10, 64); err == nil {
				alert.Sats = n
			}
		}
		switch v := ev.Payload["amount_msat"].(type) {
		case float64:
			if v > 0 {
				alert.AmountMsat = uint64(v)
			}
		case uint64:
			alert.AmountMsat = v
		case int:
			if v > 0 {
				alert.AmountMsat = uint64(v)
			}
		}
		if alert.AmountMsat == 0 && alert.Sats > 0 {
			alert.AmountMsat = alert.Sats * 1000
		}
		if alert.Sats == 0 && alert.AmountMsat >= 1000 {
			alert.Sats = alert.AmountMsat / 1000
		}
	}
	if alert.SourceClient == "" && strings.HasPrefix(alert.Source, "companion:") {
		alert.SourceClient = strings.TrimPrefix(alert.Source, "companion:")
	}
	return alert
}

func runBusCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.bus == nil {
		return errors.New("event bus unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "history") {
		return printBusHistory(out, rt.bus, 20)
	}
	switch args[0] {
	case "history":
		limit := 20
		if len(args) == 2 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n <= 0 {
				return errors.New("usage: bus history [positive-limit]")
			}
			limit = n
		} else if len(args) > 2 {
			return errors.New("usage: bus history [limit]")
		}
		return printBusHistory(out, rt.bus, limit)
	case "alerts":
		if rt.store == nil {
			fmt.Fprintln(out, "No alerts cached.")
			return nil
		}
		alerts := rt.store.Alerts()
		if len(alerts) == 0 {
			fmt.Fprintln(out, "No alerts cached.")
			return nil
		}
		for _, a := range alerts {
			fmt.Fprintf(out, "%s [%s] %s (%s)\n", a.Timestamp.Format(time.RFC3339), a.Category, a.BadgeText(), a.Source)
		}
		return nil
	case "publish":
		if len(args) < 3 {
			return errors.New("usage: bus publish <topic> <type> [key=value ...]")
		}
		payload := make(map[string]any)
		for _, kv := range args[3:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return fmt.Errorf("expected key=value, got %q", kv)
			}
			if n, err := strconv.ParseUint(v, 10, 64); err == nil && k == "sats" {
				payload[k] = n
			} else {
				payload[k] = v
			}
		}
		ev := rt.bus.Publish(OSEvent{
			Topic:   args[1],
			Type:    args[2],
			Source:  "cli",
			Payload: payload,
		})
		fmt.Fprintf(out, "Published seq=%d topic=%s type=%s\n", ev.Seq, ev.Topic, ev.Type)
		return nil
	default:
		return errors.New("usage: bus history [limit] | bus alerts | bus publish <topic> <type> [k=v...]")
	}
}

func printBusHistory(out io.Writer, bus *EventBus, limit int) error {
	events := bus.History(limit)
	if len(events) == 0 {
		fmt.Fprintln(out, "No bus events recorded.")
		return nil
	}
	for _, ev := range events {
		fmt.Fprintf(out, "#%d %s %s/%s src=%s\n",
			ev.Seq, ev.Timestamp.Format(time.RFC3339), ev.Topic, ev.Type, ev.Source)
	}
	return nil
}
