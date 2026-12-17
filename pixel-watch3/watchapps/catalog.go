package watchapps

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

// Offer is one app of a store: the newest release of one author, put together
// from events whose signatures were checked. Two authors may offer the same id;
// the store shows both with their keys, because nobody can say which is "the" app.
type Offer struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Author      string   `json:"author"` // npub
	Pubkey      string   `json:"pubkey"` // the same key in hex
	Repository  string   `json:"repository"`
	License     string   `json:"license"`
	Tags        []string `json:"tags,omitempty"`
	Version     string   `json:"version"`
	Notes       string   `json:"notes,omitempty"`
	Published   int64    `json:"published"` // of the release, Unix time
	Bytes       int      `json:"bytes"`
	Asset       string   `json:"asset"` // the signed 3063 event, as JSON
}

// maxOffers bounds the list: a relay can send any number of apps.
const maxOffers = 500

// shownText makes a stranger's text safe to show: no control characters, no
// text-direction overrides, limited length.
func shownText(s string, limit int, lines bool) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' && lines:
			return r
		case r == '\n' || r == '\t':
			return ' '
		case r < 0x20, r == 0x7f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit])) + "…"
	}
	return s
}

// Catalog puts together what can be installed from the events of any number of
// relays, newest release first. Whatever does not add up is left out: a relay
// carries events of strangers.
func Catalog(events []nostr.Event) []Offer {
	type key struct {
		author nostr.PubKey
		id     string
	}
	apps := map[key]nostr.Event{}
	releases := map[key][]nostr.Event{}
	assets := map[nostr.ID]nostr.Event{}
	seen := map[nostr.ID]bool{}
	for _, ev := range events {
		if seen[ev.ID] || !slices.Contains(all(ev.Tags, "f"), Platform) || len(ev.String()) > maxEventBytes {
			continue
		}
		if signed(ev, ev.Kind) != nil {
			continue // not marked as seen: another relay may have the true one
		}
		seen[ev.ID] = true
		switch ev.Kind {
		case KindApp:
			k := key{ev.PubKey, first(ev.Tags, "d")}
			if old, ok := apps[k]; !ok || ev.CreatedAt > old.CreatedAt {
				apps[k] = ev
			}
		case KindRelease:
			k := key{ev.PubKey, first(ev.Tags, "i")}
			releases[k] = append(releases[k], ev)
		case KindAsset:
			assets[ev.ID] = ev
		}
	}
	out := []Offer{}
	for k, app := range apps {
		var best *Offer
		for _, rel := range releases[k] {
			if c := first(rel.Tags, "c"); c != "" && c != "main" {
				continue // beta and nightly are for those who look for them
			}
			for _, e := range all(rel.Tags, "e") {
				id, err := nostr.IDFromHex(e)
				if err != nil {
					continue
				}
				asset, ok := assets[id]
				if !ok {
					continue
				}
				o, err := offer(app, rel, asset)
				if err == nil && (best == nil || CompareVersions(o.Version, best.Version) > 0) {
					best = o
				}
			}
		}
		if best != nil {
			out = append(out, *best)
		}
	}
	slices.SortFunc(out, func(a, b Offer) int {
		if a.Published != b.Published {
			if a.Published > b.Published {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID+a.Pubkey, b.ID+b.Pubkey)
	})
	return out[:min(len(out), maxOffers)]
}

func offer(app, release, asset nostr.Event) (*Offer, error) {
	if err := VerifyRelease(app, release, asset); err != nil {
		return nil, err
	}
	id, name, version := first(asset.Tags, "i"), first(app.Tags, "name"), first(asset.Tags, "version")
	size, err := strconv.Atoi(first(asset.Tags, "size"))
	level, levelErr := strconv.Atoi(first(asset.Tags, "min_platform_version"))
	switch {
	case id != first(app.Tags, "d") || version != first(release.Tags, "version"):
		return nil, errors.New("the file belongs to another release")
	case !idPattern.MatchString(id) || !validName(name) || len(version) > 64 || !semVer.MatchString(version):
		return nil, errors.New("bad id, name or version")
	case err != nil || size <= 0 || size > MaxAppBytes:
		return nil, errors.New("bad size")
	case levelErr != nil || level < 1 || level > APILevel:
		return nil, errors.New("needs a newer watch")
	case len(asset.String()) > 6<<10: // it goes back and forth inside the phone app
		return nil, errors.New("event too large")
	case first(asset.Tags, "m") != MIMEType || len(assetURLs(asset)) == 0:
		return nil, errors.New("nothing to download")
	case !httpsURL(first(app.Tags, "repository")):
		return nil, errors.New("no source code")
	case GoogleMark([]byte(app.String())) != "" || GoogleMark([]byte(asset.String())) != "":
		return nil, errors.New("uses a Google service")
	}
	var tags []string
	for _, t := range all(app.Tags, "t") {
		if t = shownText(t, 30, false); t != "" && len(tags) < 8 {
			tags = append(tags, t)
		}
	}
	return &Offer{
		ID: id, Name: name, Version: version, Bytes: size, Tags: tags,
		Summary:     shownText(first(app.Tags, "summary"), 160, false),
		Description: shownText(app.Content, 4000, true),
		Notes:       shownText(release.Content, 2000, true),
		Author:      nip19.EncodeNpub(app.PubKey),
		Pubkey:      app.PubKey.Hex(),
		Repository:  first(app.Tags, "repository"),
		License:     shownText(first(app.Tags, "license"), 64, false),
		Published:   int64(release.CreatedAt),
		Asset:       asset.String(),
	}, nil
}

func assetURLs(asset nostr.Event) []string {
	var out []string
	for _, u := range all(asset.Tags, "url") {
		if httpsURL(u) && len(out) < 5 {
			out = append(out, u)
		}
	}
	return out
}

// ParseAsset reads a signed asset event and returns where its file can be.
func ParseAsset(raw string) (asset nostr.Event, urls []string, err error) {
	if len(raw) > maxEventBytes {
		return asset, nil, errors.New("event too large")
	}
	if err := json.Unmarshal([]byte(raw), &asset); err != nil {
		return asset, nil, err
	}
	if err := signed(asset, KindAsset); err != nil {
		return asset, nil, err
	}
	return asset, assetURLs(asset), nil
}
