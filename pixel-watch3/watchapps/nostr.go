package watchapps

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"fiatjaf.com/nostr"
)

// The events of NIP-82 (Software Applications), the same ones Zapstore uses.
const (
	KindApp     nostr.Kind = 32267 // what the app is: name, description, pictures
	KindRelease nostr.Kind = 30063 // one version: notes and the assets in it
	KindAsset   nostr.Kind = 3063  // one file, by its SHA-256
)

const maxEventBytes = 16 << 10

func first(tags nostr.Tags, name string) string {
	for _, t := range tags {
		if len(t) >= 2 && t[0] == name {
			return t[1]
		}
	}
	return ""
}

func all(tags nostr.Tags, name string) []string {
	var out []string
	for _, t := range tags {
		if len(t) >= 2 && t[0] == name {
			out = append(out, t[1])
		}
	}
	return out
}

func signed(ev nostr.Event, kind nostr.Kind) error {
	switch {
	case ev.Kind != kind:
		return fmt.Errorf("event kind %d instead of %d", ev.Kind, kind)
	case !ev.CheckID():
		return errors.New("event id does not match its content")
	case !ev.VerifySignature():
		return errors.New("event signature is wrong")
	}
	return nil
}

// Listing is what the publisher writes about an app, besides its manifest.
type Listing struct {
	Summary      string   `json:"summary"`
	Description  string   `json:"description"` // markdown
	ReleaseNotes string   `json:"release_notes"`
	Repository   string   `json:"repository"`
	Website      string   `json:"website,omitempty"`
	Icon         string   `json:"icon,omitempty"`
	Images       []string `json:"images,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	URLs         []string `json:"urls,omitempty"` // where the module can be downloaded
	Channel      string   `json:"channel,omitempty"`
	Commit       string   `json:"commit,omitempty"`      // the git commit the module was built from
	SourcePath   string   `json:"source_path,omitempty"` // the app's directory in the repository
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

// Validate checks the listing; apps must be open to inspection, so the source
// repository is required here even if NIP-82 leaves it out.
func (l *Listing) Validate() error {
	if strings.TrimSpace(l.Summary) == "" || strings.TrimSpace(l.Description) == "" {
		return errors.New("listing: summary and description are required")
	}
	if !httpsURL(l.Repository) {
		return errors.New("listing: repository must be the https URL of the source code")
	}
	for _, u := range slices.Concat([]string{l.Website, l.Icon}, l.Images, l.URLs) {
		if u != "" && !httpsURL(u) {
			return fmt.Errorf("listing: %q is not an https URL", u)
		}
	}
	if l.Commit != "" && !commitPattern.MatchString(l.Commit) {
		return errors.New("listing: commit must be a full git commit id, in lower case")
	}
	if !validSourcePath(l.SourcePath) || (l.SourcePath != "" && l.Commit == "") {
		return errors.New("listing: source_path must be a plain relative directory, and needs commit")
	}
	if l.Channel != "" && !slices.Contains([]string{"main", "beta", "nightly", "dev"}, l.Channel) {
		return fmt.Errorf("listing: unknown channel %q", l.Channel)
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if m := GoogleMark(raw); m != "" {
		return fmt.Errorf("listing: Google service %q", m)
	}
	return nil
}

// Events builds the three NIP-82 events of a release: app, release, asset.
// They have their ids but no signature. The author signs them as they are: a
// different time or key would change the asset's id, which the release holds.
func Events(wasm []byte, l Listing, author nostr.PubKey, at nostr.Timestamp) (app, release, asset nostr.Event, err error) {
	m, err := Check(wasm)
	if err == nil {
		err = l.Validate()
	}
	if err != nil {
		return app, release, asset, err
	}
	channel := l.Channel
	if channel == "" {
		channel = "main"
	}
	sum := sha256.Sum256(wasm)
	asset = nostr.Event{Kind: KindAsset, PubKey: author, CreatedAt: at, Tags: nostr.Tags{
		{"i", m.ID}, {"x", hex.EncodeToString(sum[:])}, {"version", m.Version}, {"m", MIMEType}, {"f", Platform},
		{"size", strconv.Itoa(len(wasm))}, {"min_platform_version", strconv.Itoa(m.API)},
		{"filename", m.ID + "-" + m.Version + ".wasm"},
	}}
	for _, u := range l.URLs {
		asset.Tags = append(asset.Tags, nostr.Tag{"url", u})
	}
	if l.Commit != "" {
		asset.Tags = append(asset.Tags, nostr.Tag{"commit", l.Commit})
	}
	if l.SourcePath != "" {
		asset.Tags = append(asset.Tags, nostr.Tag{"source_path", l.SourcePath})
	}
	asset.SetID()
	release = nostr.Event{Kind: KindRelease, PubKey: author, CreatedAt: at, Content: l.ReleaseNotes, Tags: nostr.Tags{
		{"i", m.ID}, {"version", m.Version}, {"d", m.ID + "@" + m.Version}, {"c", channel}, {"f", Platform}, {"e", asset.ID.Hex()},
	}}
	release.SetID()
	app = nostr.Event{Kind: KindApp, PubKey: author, CreatedAt: at, Content: l.Description, Tags: nostr.Tags{
		{"d", m.ID}, {"name", m.Name}, {"f", Platform}, {"summary", l.Summary}, {"repository", l.Repository}, {"license", m.License},
	}}
	if l.Website != "" {
		app.Tags = append(app.Tags, nostr.Tag{"url", l.Website})
	}
	if l.Icon != "" {
		app.Tags = append(app.Tags, nostr.Tag{"icon", l.Icon})
	}
	for _, i := range l.Images {
		app.Tags = append(app.Tags, nostr.Tag{"image", i})
	}
	for _, t := range l.Tags {
		app.Tags = append(app.Tags, nostr.Tag{"t", t})
	}
	app.SetID()
	return app, release, asset, nil
}

// VerifyAsset checks that a signed asset event describes exactly this module.
func VerifyAsset(ev nostr.Event, wasm []byte) (*Manifest, error) {
	if err := signed(ev, KindAsset); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(wasm)
	if x := all(ev.Tags, "x"); len(x) != 1 || x[0] != hex.EncodeToString(sum[:]) {
		return nil, errors.New("the file is not the one that was signed")
	}
	if first(ev.Tags, "m") != MIMEType || !slices.Contains(all(ev.Tags, "f"), Platform) {
		return nil, errors.New("not an app for this watch")
	}
	m, err := Check(wasm)
	if err != nil {
		return nil, err
	}
	if first(ev.Tags, "i") != m.ID || first(ev.Tags, "version") != m.Version {
		return nil, errors.New("the event and the app's manifest name different versions")
	}
	if p := m.Outbound(); p != "" {
		if _, _, err := SourceOf(ev); err != nil {
			return nil, fmt.Errorf("the permission %q lets data leave the watch, so the signed release must name its source: %w", p, err)
		}
	}
	return m, nil
}

// VerifyRelease checks that the same author signed app, release and asset, and
// that they belong together.
func VerifyRelease(app, release, asset nostr.Event) error {
	for _, c := range []struct {
		ev   nostr.Event
		kind nostr.Kind
	}{{app, KindApp}, {release, KindRelease}, {asset, KindAsset}} {
		if err := signed(c.ev, c.kind); err != nil {
			return err
		}
		if c.ev.PubKey != app.PubKey {
			return errors.New("the events have different authors")
		}
	}
	id, version := first(release.Tags, "i"), first(release.Tags, "version")
	switch {
	case id == "" || first(app.Tags, "d") != id:
		return errors.New("the release belongs to another app")
	case first(release.Tags, "d") != id+"@"+version:
		return errors.New("the release has a wrong identifier")
	case !slices.Contains(all(release.Tags, "e"), asset.ID.Hex()):
		return errors.New("the release does not list this file")
	}
	return nil
}

// ---- what the phone sends to the watch ---------------------------------------

// Bundle is the asset event and the module it signs: the watch checks them
// again by itself, so it does not have to trust the phone.
//
//	u32 length of the event (little endian), the event as JSON, the module
func EncodeBundle(asset nostr.Event, wasm []byte) []byte {
	raw := []byte(asset.String())
	out := binary.LittleEndian.AppendUint32(nil, uint32(len(raw)))
	return append(append(out, raw...), wasm...)
}

// MaxBundleBytes is the largest transfer of an app.
const MaxBundleBytes = 4 + maxEventBytes + MaxAppBytes

// DecodeBundle splits a bundle. It verifies nothing: see VerifyAsset.
func DecodeBundle(raw []byte) (asset nostr.Event, wasm []byte, err error) {
	if len(raw) < 4 || len(raw) > MaxBundleBytes {
		return asset, nil, errors.New("bad bundle size")
	}
	n := binary.LittleEndian.Uint32(raw)
	if n > maxEventBytes || int(n) > len(raw)-4 {
		return asset, nil, errors.New("bad bundle event size")
	}
	if err := json.Unmarshal(raw[4:4+n], &asset); err != nil {
		return asset, nil, fmt.Errorf("bundle event: %w", err)
	}
	return asset, raw[4+n:], nil
}
