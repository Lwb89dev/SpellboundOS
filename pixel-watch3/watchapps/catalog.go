package watchapps

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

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
	Commit      string   `json:"commit,omitempty"`      // the source the file was built from,
	SourcePath  string   `json:"source_path,omitempty"` // when the release names it
	License     string   `json:"license"`
	Tags        []string `json:"tags,omitempty"`
	Version     string   `json:"version"`
	Notes       string   `json:"notes,omitempty"`
	Published   int64    `json:"published"` // of the release, Unix time
	Bytes       int      `json:"bytes"`
	Asset       string   `json:"asset"` // the signed 3063 event, as JSON
	// Hosted: a catalogue has the file, and a catalogue builds every app again
	// from its source before it takes it. An app only on relays had no check.
	Hosted bool `json:"hosted"`
	// Lookalike: another author offers an app whose name looks the same (see
	// Skeleton). One of the two may be pretending to be the other.
	Lookalike bool `json:"lookalike,omitempty"`
}

// markLookalikes marks names that pass for each other, by different authors.
// When a catalogue has one of them, only the others are marked: a catalogue
// sends a lookalike to a person before it takes it, while anybody can put an
// app on a relay, and that must not be enough to cast doubt on the original.
func markLookalikes(out []Offer) {
	type group struct{ all, hosted map[string]bool }
	groups := map[string]*group{}
	for _, o := range out {
		k := Skeleton(o.Name)
		if k == "" {
			continue // no letter or digit: nothing to compare
		}
		g := groups[k]
		if g == nil {
			g = &group{all: map[string]bool{}, hosted: map[string]bool{}}
			groups[k] = g
		}
		g.all[o.Pubkey] = true
		if o.Hosted {
			g.hosted[o.Pubkey] = true
		}
	}
	for i, o := range out {
		g := groups[Skeleton(o.Name)]
		switch {
		case g == nil || len(g.all) < 2:
		case len(g.hosted) == 0:
			out[i].Lookalike = true
		case o.Hosted:
			out[i].Lookalike = len(g.hosted) > 1
		default:
			out[i].Lookalike = !g.hosted[o.Pubkey]
		}
	}
}

// maxFuture is how far ahead an event may be dated: a later date would keep an
// app on top of every list.
const maxFuture = time.Hour

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// maxOffers bounds the list: a relay can send any number of apps.
const maxOffers = 500

// ShownText makes a stranger's text safe to show: no control or invisible
// characters, no text-direction overrides, limited length.
func ShownText(s string, limit int, lines bool) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' && lines:
			return r
		case r == '\n' || r == '\t':
			return ' '
		case r == 0x2028 || r == 0x2029:
			return ' '
		case invisible(r):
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
// carries events of strangers. hosted holds the hashes of the files a catalogue
// has: those need no address of their own.
func Catalog(events []nostr.Event, hosted map[string]bool) []Offer {
	type key struct {
		author nostr.PubKey
		id     string
	}
	apps := map[key]nostr.Event{}
	releases := map[key][]nostr.Event{}
	assets := map[nostr.ID]nostr.Event{}
	seen := map[nostr.ID]bool{}
	latest := nostr.Timestamp(time.Now().Add(maxFuture).Unix())
	for _, ev := range events {
		if seen[ev.ID] || ev.CreatedAt > latest || !slices.Contains(all(ev.Tags, "f"), Platform) || len(ev.String()) > maxEventBytes {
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
				o, err := offer(app, rel, asset, hosted[first(asset.Tags, "x")])
				if err == nil && (best == nil || CompareVersions(o.Version, best.Version) > 0) {
					best = o
				}
			}
		}
		if best != nil {
			out = append(out, *best)
		}
	}
	markLookalikes(out)
	// What a catalogue checked comes first: a flood on the relays cannot push it out.
	slices.SortFunc(out, func(a, b Offer) int {
		if a.Hosted != b.Hosted {
			if a.Hosted {
				return -1
			}
			return 1
		}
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

func offer(app, release, asset nostr.Event, hosted bool) (*Offer, error) {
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
	case first(asset.Tags, "m") != MIMEType || (!hosted && len(assetURLs(asset)) == 0):
		return nil, errors.New("nothing to download")
	case !httpsURL(first(app.Tags, "repository")):
		return nil, errors.New("no source code")
	case GoogleMark([]byte(app.String())) != "" || GoogleMark([]byte(asset.String())) != "":
		return nil, errors.New("uses a Google service")
	}
	commit, dir, err := SourceOf(asset)
	if err != nil {
		commit, dir = "", ""
	}
	var tags []string
	for _, t := range all(app.Tags, "t") {
		if t = ShownText(t, 30, false); t != "" && len(tags) < 8 {
			tags = append(tags, t)
		}
	}
	return &Offer{
		ID: id, Name: name, Version: version, Bytes: size, Tags: tags,
		Summary:     ShownText(first(app.Tags, "summary"), 160, false),
		Description: ShownText(app.Content, 4000, true),
		Notes:       ShownText(release.Content, 2000, true),
		Author:      nip19.EncodeNpub(app.PubKey),
		Pubkey:      app.PubKey.Hex(),
		Repository:  first(app.Tags, "repository"),
		Commit:      commit,
		SourcePath:  dir,
		License:     ShownText(first(app.Tags, "license"), 64, false),
		Published:   int64(release.CreatedAt),
		Asset:       asset.String(),
		Hosted:      hosted,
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

// ---- a catalogue on the web ----------------------------------------------------

// A catalogue is a plain web directory: the signed events in CatalogIndex, and
// every file under its own hash. It needs no trust: it can leave an app out, but
// not change one. Anyone can keep a copy.

// PublicCatalog is the catalogue of the project: github.com/spellbound-os/store.
const PublicCatalog = "https://spellbound-os.github.io/store"

// CatalogIndex is the name of the list of events.
const CatalogIndex = "catalog.json"

// CatalogEvents is what CatalogIndex holds.
type CatalogEvents struct {
	Version int           `json:"version"`
	Events  []nostr.Event `json:"events"`
}

// CatalogFile is where a catalogue keeps the file of an asset, or "" if the
// event does not name one hash.
func CatalogFile(asset nostr.Event) string {
	x := all(asset.Tags, "x")
	if len(x) != 1 || !hashPattern.MatchString(x[0]) {
		return ""
	}
	return "files/" + x[0] + ".wasm"
}

// SourceFile is where a catalogue keeps the source the file of an asset was
// built from (source.tar), or "" as for CatalogFile.
func SourceFile(asset nostr.Event) string {
	if f := CatalogFile(asset); f != "" {
		return strings.TrimSuffix(f, ".wasm") + ".source.tar"
	}
	return ""
}

// Hosted returns the hashes of the assets among the events of a catalogue.
func Hosted(events []nostr.Event) map[string]bool {
	out := map[string]bool{}
	for _, ev := range events {
		if ev.Kind == KindAsset && CatalogFile(ev) != "" {
			out[first(ev.Tags, "x")] = true
		}
	}
	return out
}
