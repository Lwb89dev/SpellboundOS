//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"fiatjaf.com/nostr"
)

const (
	defaultSyncInterval = 60 * time.Second
	maxSeenNostrIDs     = 256
)

// NostrSyncStatus reports the state of the background Nostr/Roadstr sync daemon.
type NostrSyncStatus struct {
	LastSyncAt   time.Time `json:"last_sync_at,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
	NotifTotal   int       `json:"notif_total"`
	RoadActive   int       `json:"road_active"`
	SyncCount    int       `json:"sync_count"`
}

// NostrSyncService periodically pulls verified Outkast/Mialuna notifications and Roadstr reports.
type NostrSyncService struct {
	mu        sync.Mutex
	rt        *osRuntime
	interval  time.Duration
	seenOrder []nostr.ID
	seenSet   map[nostr.ID]struct{}
	status    NostrSyncStatus
}

func newNostrSyncService(rt *osRuntime, interval time.Duration) *NostrSyncService {
	if interval <= 0 {
		interval = defaultSyncInterval
	}
	return &NostrSyncService{
		rt:       rt,
		interval: interval,
		seenSet:  make(map[nostr.ID]struct{}),
	}
}

func (s *NostrSyncService) Status() NostrSyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *NostrSyncService) markSeenLocked(id nostr.ID) bool {
	if _, exists := s.seenSet[id]; exists {
		return false
	}
	s.seenSet[id] = struct{}{}
	s.seenOrder = append(s.seenOrder, id)
	if len(s.seenOrder) > maxSeenNostrIDs {
		oldest := s.seenOrder[0]
		s.seenOrder = s.seenOrder[1:]
		delete(s.seenSet, oldest)
	}
	return true
}

// SyncOnce performs a single power-aware verified sync cycle against the configured relay.
func (s *NostrSyncService) SyncOnce(ctx context.Context) error {
	if s.rt == nil || s.rt.store == nil {
		return errors.New("state store unavailable")
	}
	cfg := s.rt.store.Config()
	if cfg.RelayURL == "" || (len(cfg.Identities) == 0 && len(cfg.Geohashes) == 0) {
		return nil
	}
	if s.rt.privacy != nil {
		if err := s.rt.privacy.CheckDirectNetwork("nostr-sync", cfg.RelayURL); err != nil {
			return err
		}
	}

	var wlToken string
	if s.rt.power != nil {
		wlToken = s.rt.power.AcquireWakeLock("nostr-sync", "relay poll", 20*time.Second)
		defer s.rt.power.ReleaseWakeLock(wlToken)
	}

	now := nostr.Timestamp(time.Now().Unix())
	var syncErr error
	newNotifs := 0
	activeRoads := 0

	if len(cfg.Identities) > 0 {
		ids, err := parseIdentities(cfg.Identities)
		if err != nil {
			syncErr = errors.Join(syncErr, err)
		} else {
			items, err := watchNotifications(ctx, cfg.RelayURL, ids, now)
			if err != nil {
				syncErr = errors.Join(syncErr, err)
			} else {
				// Emit oldest-new first so newest ends up on top of the watch alert overlay.
				for i := len(items) - 1; i >= 0; i-- {
					item := items[i]
					s.mu.Lock()
					isNew := s.markSeenLocked(item.id)
					s.mu.Unlock()
					if !isNew {
						continue
					}
					newNotifs++
					if s.rt.bus != nil {
						cat := "generic"
						switch item.category {
						case notifZap:
							cat = "zap"
						case notifLike:
							cat = "like"
						case notifComment:
							cat = "comment"
						}
						s.rt.bus.Publish(OSEvent{
							Topic:  "notification",
							Type:   cat,
							Source: "nostr:" + item.source,
							Payload: map[string]any{
								"event_id":            item.id.Hex(),
								"source_client":       item.source,
								"author":              item.source,
								"author_hex":          item.author.Hex(),
								"summary":             item.content,
								"sats":                item.amount,
								"amount_msat":         item.amountMsat,
								"verification_status": item.verification,
							},
						})
					}
				}
			}
		}
	}

	if len(cfg.Geohashes) > 0 {
		reports, votes, err := fetchRoadEvents(ctx, cfg.RelayURL, cfg.Geohashes, now)
		if err != nil {
			syncErr = errors.Join(syncErr, err)
		} else {
			summaries := buildRoadSummaries(reports, votes, now)
			activeRoads = len(summaries)
			if s.rt.ui != nil {
				s.rt.ui.SetRoadReports(summaries)
			}
		}
	}

	s.mu.Lock()
	s.status.LastSyncAt = time.Now().UTC()
	s.status.SyncCount++
	s.status.NotifTotal += newNotifs
	s.status.RoadActive = activeRoads
	if syncErr != nil {
		s.status.LastError = syncErr.Error()
	} else {
		s.status.LastError = ""
	}
	s.mu.Unlock()
	return syncErr
}

func buildRoadSummaries(reports, votes []nostr.Event, now nostr.Timestamp) []RoadSummary {
	out := make([]RoadSummary, 0, len(reports))
	for _, report := range reports {
		until := activeUntil(report, votes, now)
		if until <= now {
			continue
		}
		remMin := int((until - now) / 60)
		remStr := fmt.Sprintf("%dm", remMin)
		if remMin >= 60 {
			remStr = fmt.Sprintf("%dh", remMin/60)
		}
		score := 0
		reportID := report.ID.Hex()
		for _, v := range votes {
			if v.Kind == roadVote && tagValue(v.Tags, "e") == reportID {
				switch tagValue(v.Tags, "status") {
				case "still_there":
					score++
				case "no_longer_there":
					score--
				}
			}
		}
		out = append(out, RoadSummary{
			ReportID:  reportID,
			Category:  tagValue(report.Tags, "t"),
			Geohash:   tagValue(report.Tags, "g"),
			Score:     score,
			Remaining: remStr,
			Detail:    report.Content,
		})
	}
	return out
}

func (s *NostrSyncService) Run(ctx context.Context) error {
	if s.rt != nil && s.rt.logs != nil {
		s.rt.logs.Log("info", "nostr-sync", "background sync ready (interval=%s)", s.interval)
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			pollCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			_ = s.SyncOnce(pollCtx)
			cancel()
		}
	}
}

func runSyncCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.sync == nil {
		return errors.New("nostr sync service unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.sync.Status()
		last := "never"
		if !st.LastSyncAt.IsZero() {
			last = st.LastSyncAt.Format(time.RFC3339)
		}
		fmt.Fprintf(out, "Sync: count=%d last=%s notifs=%d road_active=%d", st.SyncCount, last, st.NotifTotal, st.RoadActive)
		if st.LastError != "" {
			fmt.Fprintf(out, " err=%q", st.LastError)
		}
		fmt.Fprintln(out)
		return nil
	}
	if len(args) == 1 && args[0] == "now" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := rt.sync.SyncOnce(ctx); err != nil {
			return err
		}
		st := rt.sync.Status()
		fmt.Fprintf(out, "Synced: notifs=%d road_active=%d\n", st.NotifTotal, st.RoadActive)
		return nil
	}
	return errors.New("usage: sync status | sync now")
}
