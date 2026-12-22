// Package watchapps is the app platform of SpellboundOS: the package format,
// the checks an app must pass, the NIP-82 events that publish it and the
// sandbox that runs it. The watch, the phone app and the developer tool share
// this code, so all three apply the same rules.
//
// An app is one WebAssembly module with its manifest inside, in a custom
// section. NIP-82 wants a single installable file per asset and refuses
// generic archives, so there is no zip around it.
package watchapps

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// APILevel is the newest interface this code offers to apps (docs/WATCH_APPS.md).
	APILevel = 2
	// MIMEType and Platform are the NIP-82 "m" and "f" tags of a watch app. The
	// platform is not plain "wasm32": the module needs SpellboundOS around it.
	MIMEType = "application/wasm"
	Platform = "spellboundos-wasm32"

	// MaxAppBytes bounds the module: it travels over Bluetooth.
	MaxAppBytes = 2 << 20

	manifestSection  = "spellbound.manifest"
	maxManifestBytes = 8 << 10
)

// Permission is something an app must declare and the owner sees before installing.
type Permission string

const (
	PermVibrate     Permission = "vibrate"
	PermSteps       Permission = "steps"
	PermHeartRate   Permission = "heart_rate"
	PermScreen      Permission = "stay_lit"
	PermWorkoutLink Permission = "workout_link"
)

// Permissions lists every permission of this API level.
var Permissions = []Permission{PermVibrate, PermScreen, PermSteps, PermHeartRate, PermWorkoutLink}

// outbound holds the permissions that let an app send data off the watch:
// none so far. workout_link is not one: it passes four fixed commands (pause,
// resume, lap, stop) to the phone's workout. An app that asks for one must name
// its source commit in the signed release (VerifyAsset), and before the first
// one is added the watch must also check the catalogue's rebuild of the app:
// TestNoOutboundPermissionYet stops anyone who forgets.
var outbound = map[Permission]bool{}

// Outbound names the first permission of the app that lets data leave the watch.
func (m *Manifest) Outbound() Permission {
	for _, p := range m.Permissions {
		if outbound[p] {
			return p
		}
	}
	return ""
}

// Manifest describes an app. It lives inside the module, so the hash the
// publisher signs covers it.
type Manifest struct {
	ID          string            `json:"id"` // reverse domain, the NIP-82 "d" tag
	Name        string            `json:"name"`
	Names       map[string]string `json:"names,omitempty"` // language code -> name
	Version     string            `json:"version"`         // SemVer
	API         int               `json:"api"`             // oldest API level that can run it
	Permissions []Permission      `json:"permissions,omitempty"`
	License     string            `json:"license"` // SPDX identifier
}

var (
	idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9][a-z0-9_]*){1,7}$`)
	semVer    = regexp.MustCompile(`^(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	langCode  = regexp.MustCompile(`^[a-z]{2}$`)
	spdxID    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]{0,63}( (AND|OR|WITH) [A-Za-z0-9][A-Za-z0-9.+-]{0,63})*$`)
)

func validName(s string) bool {
	if !utf8.ValidString(s) || strings.TrimSpace(s) != s || s == "" || utf8.RuneCountInString(s) > 30 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		// Control characters and text-direction overrides can disguise a name.
		return r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
	})
}

// Validate checks every field.
func (m *Manifest) Validate() error {
	switch {
	case len(m.ID) > 100 || !idPattern.MatchString(m.ID):
		return fmt.Errorf("manifest: id %q is not a lower-case reverse domain like com.example.app", m.ID)
	case !validName(m.Name):
		return errors.New("manifest: name must be 1 to 30 printable characters")
	case len(m.Version) > 64 || !semVer.MatchString(m.Version):
		return fmt.Errorf("manifest: version %q is not SemVer (1.2.3 or 1.2.3-beta.1)", m.Version)
	case m.API < 1:
		return errors.New("manifest: api must be 1 or more")
	case m.API > APILevel:
		return fmt.Errorf("manifest: needs API level %d, this is level %d", m.API, APILevel)
	case !spdxID.MatchString(m.License):
		return errors.New("manifest: license must be an SPDX identifier, for example MIT")
	}
	for code, name := range m.Names {
		if !langCode.MatchString(code) || !validName(name) {
			return fmt.Errorf("manifest: bad name for language %q", code)
		}
	}
	for i, p := range m.Permissions {
		if !slices.Contains(Permissions, p) {
			return fmt.Errorf("manifest: unknown permission %q", p)
		}
		if slices.Contains(m.Permissions[:i], p) {
			return fmt.Errorf("manifest: permission %q is there twice", p)
		}
	}
	return nil
}

// Has says whether the app declared p.
func (m *Manifest) Has(p Permission) bool { return slices.Contains(m.Permissions, p) }

// DisplayName is the name in the wearer's language.
func (m *Manifest) DisplayName(lang string) string {
	if n := m.Names[lang]; n != "" {
		return n
	}
	return m.Name
}

// ParseManifest reads a manifest strictly: an unknown key is a typo.
func ParseManifest(raw []byte) (*Manifest, error) {
	if len(raw) > maxManifestBytes {
		return nil, errors.New("manifest: larger than 8 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if dec.More() {
		return nil, errors.New("manifest: more than one JSON value")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// ---- the custom section -----------------------------------------------------

var wasmMagic = []byte{0, 'a', 's', 'm', 1, 0, 0, 0}

// section is one part of a module; start and end are offsets of the whole
// section, header included.
type section struct {
	id         byte
	name       string // custom sections only
	body       []byte // after the name, for custom sections
	start, end int
}

// sections walks a module without trusting any length in it.
func sections(wasm []byte) ([]section, error) {
	if !bytes.HasPrefix(wasm, wasmMagic) {
		return nil, errors.New("not a WebAssembly 1.0 module")
	}
	var out []section
	for at := len(wasmMagic); at < len(wasm); {
		s := section{id: wasm[at], start: at}
		size, n := binary.Uvarint(wasm[at+1:])
		if n <= 0 || n > 5 || size > uint64(len(wasm)-at-1-n) {
			return nil, errors.New("damaged WebAssembly module")
		}
		from := at + 1 + n
		s.end = from + int(size)
		s.body = wasm[from:s.end]
		if s.id == 0 {
			l, n := binary.Uvarint(s.body)
			if n <= 0 || n > 5 || l > uint64(len(s.body)-n) {
				return nil, errors.New("damaged WebAssembly module")
			}
			s.name, s.body = string(s.body[n:n+int(l)]), s.body[n+int(l):]
		}
		out = append(out, s)
		at = s.end
	}
	return out, nil
}

// Pack puts the manifest into a module, replacing one that was there, and
// leaves out the other custom sections (names, debug data): they only cost
// time over Bluetooth.
func Pack(wasm, manifest []byte) ([]byte, error) {
	if _, err := ParseManifest(manifest); err != nil {
		return nil, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, manifest); err != nil {
		return nil, err
	}
	secs, err := sections(wasm)
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), wasmMagic...)
	for _, s := range secs {
		if s.id != 0 {
			out = append(out, wasm[s.start:s.end]...)
		}
	}
	body := binary.AppendUvarint(nil, uint64(len(manifestSection)))
	body = append(append(body, manifestSection...), compact.Bytes()...)
	out = binary.AppendUvarint(append(out, 0), uint64(len(body)))
	return append(out, body...), nil
}

// ManifestOf reads the manifest of a packed app.
func ManifestOf(wasm []byte) (*Manifest, error) {
	secs, err := sections(wasm)
	if err != nil {
		return nil, err
	}
	var found *Manifest
	for _, s := range secs {
		if s.id != 0 || s.name != manifestSection {
			continue
		}
		if found != nil {
			return nil, errors.New("two manifests in one app")
		}
		if found, err = ParseManifest(s.body); err != nil {
			return nil, err
		}
	}
	if found == nil {
		return nil, errors.New("no manifest in this module: pack it first")
	}
	return found, nil
}

// CompareVersions orders two SemVer versions: -1, 0 or 1.
func CompareVersions(a, b string) int {
	aCore, aPre, _ := strings.Cut(a, "-")
	bCore, bPre, _ := strings.Cut(b, "-")
	if c := comparePart(strings.Split(aCore, "."), strings.Split(bCore, ".")); c != 0 {
		return c
	}
	switch {
	case aPre == bPre:
		return 0
	case aPre == "":
		return 1 // 1.0.0 comes after 1.0.0-beta
	case bPre == "":
		return -1
	}
	return comparePart(strings.Split(aPre, "."), strings.Split(bPre, "."))
}

func comparePart(a, b []string) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		x, errX := strconv.ParseUint(a[i], 10, 64)
		y, errY := strconv.ParseUint(b[i], 10, 64)
		c := 0
		switch {
		case errX == nil && errY == nil:
			c = compareUint(x, y)
		case errX == nil:
			c = -1 // numbers sort before words
		case errY == nil:
			c = 1
		default:
			c = strings.Compare(a[i], b[i])
		}
		if c != 0 {
			return c
		}
	}
	return compareUint(uint64(len(a)), uint64(len(b)))
}

func compareUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
