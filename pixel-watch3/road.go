package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"

	"fiatjaf.com/nostr"
)

const (
	roadReport nostr.Kind      = 1315
	roadVote   nostr.Kind      = 1316
	hour       nostr.Timestamp = 3600
	day                        = 24 * hour
	voteWindow                 = 5 * 60
)

var roadLifetime = map[string]nostr.Timestamp{
	"police": 4 * hour, "speed_camera": 30 * day, "traffic_jam": hour,
	"accident": 4 * hour, "road_closure": day, "construction": 15 * day,
	"hazard": 4 * hour, "road_condition": 15 * day, "pothole": 7 * day,
	"fog": 4 * hour, "ice": 4 * hour, "animal": hour,
	"police_station": 30 * day, "surveillance_camera": 30 * day, "other": 4 * hour,
}

func fetchRoadEvents(ctx context.Context, relay string, cells []string, now nostr.Timestamp) ([]nostr.Event, []nostr.Event, error) {
	reports, err := queryRelay(ctx, relay, nostr.Filter{
		Kinds: []nostr.Kind{roadReport}, Tags: nostr.TagMap{"g": cells},
		Since: now - 30*day, Until: now, Limit: 24,
	})
	if err != nil || len(reports) == 0 {
		return reports, nil, err
	}
	ids := make([]string, 0, len(reports))
	for _, report := range reports {
		ids = append(ids, report.ID.Hex())
	}
	votes, err := queryRelay(ctx, relay, nostr.Filter{
		Kinds: []nostr.Kind{roadVote}, Tags: nostr.TagMap{"e": ids},
		Since: now - 30*day, Until: now + voteWindow, Limit: 256,
	})
	return reports, votes, err
}

type vote struct {
	at    nostr.Timestamp
	still bool
}

func activeUntil(report nostr.Event, votes []nostr.Event, now nostr.Timestamp) nostr.Timestamp {
	lifetime := roadLifetime[tagValue(report.Tags, "t")]
	retention, err := strconv.ParseInt(tagValue(report.Tags, "expiration"), 10, 64)
	if lifetime == 0 || err != nil || nostr.Timestamp(retention) <= now || report.CreatedAt > now {
		return 0
	}

	latest := make(map[nostr.PubKey]vote)
	reportID := report.ID.Hex()
	for _, event := range votes {
		if event.Kind != roadVote || event.Content != "" || len(event.Tags) != 2 ||
			tagValue(event.Tags, "e") != reportID ||
			event.CreatedAt < report.CreatedAt || event.CreatedAt > now+voteWindow {
			continue
		}
		status := tagValue(event.Tags, "status")
		if status != "still_there" && status != "no_longer_there" {
			continue
		}
		candidate := vote{at: event.CreatedAt, still: status == "still_there"}
		old, found := latest[event.PubKey]
		if !found || voteOrder(old, candidate) < 0 {
			latest[event.PubKey] = candidate
		}
	}

	ordered := make([]vote, 0, len(latest))
	for _, item := range latest {
		ordered = append(ordered, item)
	}
	slices.SortFunc(ordered, voteOrder)
	expires := report.CreatedAt + lifetime
	recent := 0
	for _, item := range ordered {
		if item.still {
			expires = max(expires, item.at+lifetime)
		} else {
			expires = min(expires, item.at)
		}
		if item.at >= now-voteWindow {
			if item.still {
				recent++
			} else {
				recent--
			}
		}
	}
	if recent < 0 {
		return 0
	}
	return min(expires, nostr.Timestamp(retention))
}

func voteOrder(a, b vote) int {
	switch {
	case a.at < b.at || (a.at == b.at && !a.still && b.still):
		return -1
	case a.at > b.at || (a.at == b.at && a.still && !b.still):
		return 1
	default:
		return 0
	}
}

func tagValue(tags nostr.Tags, name string) string {
	for _, tag := range tags {
		if len(tag) >= 2 && tag[0] == name {
			return tag[1]
		}
	}
	return ""
}

func showRoad(out io.Writer, reports, votes []nostr.Event, now nostr.Timestamp) {
	count := 0
	for _, report := range reports {
		until := activeUntil(report, votes, now)
		if until <= now {
			continue
		}
		count++
		fmt.Fprintf(out, "Road report %s %s [%s]\n", tagValue(report.Tags, "t"), preview(report.Content), report.ID.Hex())
	}
	if count == 0 {
		fmt.Fprintln(out, "No active road reports in this snapshot.")
	}
}
