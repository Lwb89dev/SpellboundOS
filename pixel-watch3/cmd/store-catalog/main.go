// Command store-catalog runs the public catalogue of watch apps: it decides
// about pull requests without a person, and it builds what the phones read.
//
//	store-catalog check <repository> <base commit> <head commit>
//	store-catalog build <repository> <commit> <new directory>
//	store-catalog send <web directory> <wss://relay>...
//
// The catalogue keeps one directory per author and app, so nobody can take the
// name or the place of somebody else:
//
//	apps/<npub>/<app id>/{app.wasm,app.json,release.json,asset.json}
//
// What a pull request brings is only ever read as data, out of git's object
// store: it is not checked out and nothing in it is run.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
	"github.com/coder/websocket"
)

const (
	maxEventFile = 16 << 10
	maxAppsInPR  = 10
	maxPerDay    = 100       // accepted changes; more than that is a flood
	maxCatalog   = 700 << 20 // the web host allows 1 GB
	blockedFile  = "blocked.txt"
)

// Exit codes of check: 0 accepts.
const (
	exitRefused = 1
	exitPerson  = 3 // not a rule broken, but not for a program to decide
	exitFailed  = 4 // the check itself went wrong
)

// person is a change that a maintainer has to look at.
type person string

func (p person) Error() string { return string(p) }

// broken is a failure of the check, not of the app.
type broken struct{ error }

func (b broken) Unwrap() error { return b.error }

type repo string

func (r repo) git(args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", string(r)}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, broken{fmt.Errorf("git %s: %w %s", args[0], err, stderr.String())}
	}
	return out, nil
}

type file struct {
	mode, blob string
	size       int64
}

// tree lists the files of a commit or tree below apps/, by path.
func (r repo) tree(at string) (map[string]file, error) {
	out, err := r.git("ls-tree", "-r", "-l", "-z", at, "--", "apps/")
	if err != nil {
		return nil, err
	}
	files := map[string]file{}
	for _, line := range strings.Split(string(out), "\x00") {
		head, path, ok := strings.Cut(line, "\t")
		f := strings.Fields(head)
		if !ok || len(f) != 4 {
			continue
		}
		size, _ := strconv.ParseInt(f[3], 10, 64)
		files[path] = file{f[0], f[2], size}
	}
	return files, nil
}

func (r repo) read(files map[string]file, path string, limit int64) ([]byte, error) {
	f, ok := files[path]
	switch {
	case !ok:
		return nil, fmt.Errorf("%s is missing", filepath.Base(path))
	case f.mode != "100644":
		return nil, fmt.Errorf("%s must be a plain file, without the executable flag", filepath.Base(path))
	case f.size > limit:
		return nil, fmt.Errorf("%s is larger than %d KB", filepath.Base(path), limit>>10)
	}
	return r.git("cat-file", "blob", f.blob)
}

// blocked reads the list of the authors and apps the maintainers took down.
func (r repo) blocked(at string) (map[string]bool, error) {
	out := map[string]bool{}
	names, err := r.git("ls-tree", "--name-only", at, "--", blockedFile)
	if err != nil || len(names) == 0 {
		return out, err
	}
	raw, err := r.git("cat-file", "blob", at+":"+blockedFile)
	for _, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); line != "" {
			out[line] = true
		}
	}
	return out, err
}

type entry struct {
	app, release, asset nostr.Event
	wasm                []byte
	offer               watchapps.Offer
}

var (
	place = regexp.MustCompile(`^(apps/(npub1[0-9a-z]{58})/([a-z0-9_.-]{1,128}))/(app\.wasm|app\.json|release\.json|asset\.json)$`)
	names = []string{"app.json", "release.json", "asset.json"}
)

// load reads one app and applies every rule of the watch and of the phone: what
// passes is exactly what the phone will offer and the watch will install.
func (r repo) load(files map[string]file, dir string) (*entry, error) {
	var e entry
	for i, into := range []*nostr.Event{&e.app, &e.release, &e.asset} {
		raw, err := r.read(files, dir+"/"+names[i], maxEventFile)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, into); err != nil {
			return nil, fmt.Errorf("%s is not a Nostr event", names[i])
		}
	}
	if err := watchapps.VerifyRelease(e.app, e.release, e.asset); err != nil {
		return nil, err
	}
	var err error
	if e.wasm, err = r.read(files, dir+"/app.wasm", watchapps.MaxAppBytes); err != nil {
		return nil, err
	}
	m, err := watchapps.VerifyAsset(e.asset, e.wasm)
	if err != nil {
		return nil, err
	}
	if want := "apps/" + nip19.EncodeNpub(e.app.PubKey) + "/" + m.ID; dir != want {
		return nil, fmt.Errorf("the directory must be %s", want)
	}
	if !watchapps.OpenLicense(m.License) {
		return nil, fmt.Errorf("license %q: apps must be open source, with a free licence by its SPDX name", m.License)
	}
	events := []nostr.Event{e.app, e.release, e.asset}
	offers := watchapps.Catalog(events, watchapps.Hosted(events))
	if len(offers) != 1 {
		return nil, errors.New("the phone would not show it: it needs a name, a source repository (https), the channel main, an API level the watch has, and no Google address")
	}
	e.offer = offers[0]
	return &e, nil
}

// check decides about the changes between base and head as they would be merged.
func check(r repo, base, head string, now time.Time, public func(string) error) (string, error) {
	out, err := r.git("merge-tree", "--write-tree", "--no-messages", base, head)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", errors.New("it conflicts with the catalogue: bring the branch up to date")
		}
		return "", err
	}
	merged := strings.TrimSpace(string(out))
	out, err = r.git("diff-tree", "-r", "-z", "--no-renames", "--name-status", base, merged)
	if err != nil {
		return "", err
	}
	var dirs []string
	removed := false
	fields := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status, path := fields[i], fields[i+1]
		if !strings.HasPrefix(path, "apps/") {
			return "", person("it changes files outside apps/")
		}
		m := place.FindStringSubmatch(path)
		switch {
		case status == "D":
			removed = true
		case m == nil:
			return "", fmt.Errorf("%q does not belong here: an app is apps/<npub>/<app id>/ with app.wasm, app.json, release.json and asset.json", path)
		case !slices.Contains(dirs, m[1]):
			dirs = append(dirs, m[1])
		}
	}
	switch {
	case removed:
		return "", person("it removes files, and a program cannot tell who is asking")
	case len(dirs) == 0:
		return "", person("it changes nothing")
	case len(dirs) > maxAppsInPR:
		return "", fmt.Errorf("%d apps at once: send at most %d", len(dirs), maxAppsInPR)
	}

	before, err := r.tree(base)
	if err != nil {
		return "", err
	}
	after, err := r.tree(merged)
	if err != nil {
		return "", err
	}
	blocked, err := r.blocked(base)
	if err != nil {
		return "", err
	}
	var told []string
	for _, dir := range dirs {
		e, err := r.load(after, dir)
		if err != nil {
			return "", wrap(dir, err)
		}
		if blocked[e.offer.Author] || blocked[e.offer.Author+"/"+e.offer.ID] {
			return "", person(dir + ": this author or app was taken down")
		}
		if e.app.CreatedAt > nostr.Timestamp(now.Add(time.Hour).Unix()) || e.release.CreatedAt > nostr.Timestamp(now.Add(time.Hour).Unix()) {
			return "", fmt.Errorf("%s: the events are dated in the future", dir)
		}
		if _, ok := before[dir+"/app.json"]; ok {
			// Someone who is not the author can resend old signed events: no way back.
			if old, err := r.load(before, dir); err == nil {
				if err := newer(old, e); err != nil {
					return "", wrap(dir, err)
				}
			}
		}
		if err := public(e.offer.Repository); err != nil {
			return "", fmt.Errorf("%s: the source code must be public, but %s does not open: %w", dir, e.offer.Repository, err)
		}
		told = append(told, e.offer.ID+" "+e.offer.Version)
	}

	total := int64(0)
	for _, f := range after {
		total += f.size
	}
	if total > maxCatalog {
		return "", person("the catalogue is nearly full")
	}
	out, err = r.git("rev-list", "--count", "--since="+now.Add(-24*time.Hour).Format(time.RFC3339), base, "--", "apps/")
	if err != nil {
		return "", err
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(string(out))); n >= maxPerDay {
		return "", person("too many apps arrived today")
	}
	return strings.Join(told, ", "), nil
}

func wrap(dir string, err error) error {
	if errors.As(err, new(broken)) {
		return err
	}
	return fmt.Errorf("%s: %w", dir, err)
}

func newer(old, e *entry) error {
	switch c := watchapps.CompareVersions(e.offer.Version, old.offer.Version); {
	case c > 0:
		return nil
	case c < 0:
		return fmt.Errorf("version %s is older than %s in the catalogue", e.offer.Version, old.offer.Version)
	case !bytes.Equal(e.wasm, old.wasm):
		return fmt.Errorf("the file changed but the version is still %s", old.offer.Version)
	case e.app.CreatedAt < old.app.CreatedAt || e.release.CreatedAt < old.release.CreatedAt:
		return errors.New("the catalogue has newer events of the same version")
	}
	return nil
}

// build writes the catalogue as web files. An app that no longer passes is left
// out and named; it does not stop the others.
func build(r repo, at, dir string, log func(string)) error {
	files, err := r.tree(at)
	if err != nil {
		return err
	}
	blocked, err := r.blocked(at)
	if err != nil {
		return err
	}
	var dirs []string
	for path := range files {
		if m := place.FindStringSubmatch(path); m != nil && !slices.Contains(dirs, m[1]) {
			dirs = append(dirs, m[1])
		}
	}
	slices.Sort(dirs)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(dir, "files"), 0o755); err != nil {
		return err
	}
	list := watchapps.CatalogEvents{Version: 1, Events: []nostr.Event{}}
	for _, app := range dirs {
		e, err := r.load(files, app)
		if err != nil {
			if errors.As(err, new(broken)) {
				return err
			}
			log(fmt.Sprintf("left out %s: %v", app, err))
			continue
		}
		if blocked[e.offer.Author] || blocked[e.offer.Author+"/"+e.offer.ID] {
			log("blocked " + app)
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, watchapps.CatalogFile(e.asset)), e.wasm, 0o644); err != nil {
			return err
		}
		list.Events = append(list.Events, e.app, e.release, e.asset)
	}
	offers := watchapps.Catalog(list.Events, watchapps.Hosted(list.Events))
	for name, what := range map[string]any{watchapps.CatalogIndex: list, "apps.json": offers} {
		raw, err := json.Marshal(what)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			return err
		}
	}
	log(fmt.Sprintf("%d apps", len(offers)))
	return nil
}

// send gives every event of a built catalogue to a relay, file event first, so
// that nobody sees a release without its file. The events are signed by their
// authors: the relay checks them, and decides what it keeps. Events it has
// already are no harm.
func send(ctx context.Context, relay string, events []nostr.Event) (kept int, refused []string, err error) {
	conn, _, err := websocket.Dial(ctx, relay, nil)
	if err != nil {
		return 0, nil, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 10)
	for i := 0; i < len(events); i += 3 {
		for _, ev := range []nostr.Event{events[i+2], events[i+1], events[i]} { // asset, release, app
			raw, err := json.Marshal([]any{"EVENT", ev})
			if err != nil {
				return kept, refused, err
			}
			if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
				return kept, refused, err
			}
			ok, why, err := answer(ctx, conn, ev.ID.Hex())
			if err != nil {
				return kept, refused, err
			}
			if ok {
				kept++
			} else {
				refused = append(refused, fmt.Sprintf("kind %d: %s", ev.Kind, why))
			}
		}
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	return kept, refused, nil
}

// answer waits for the relay's OK about one event; what else it says is not for us.
func answer(ctx context.Context, conn *websocket.Conn, id string) (bool, string, error) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return false, "", err
		}
		var msg []json.RawMessage
		var verb, about, why string
		var ok bool
		if json.Unmarshal(data, &msg) != nil || len(msg) < 3 || json.Unmarshal(msg[0], &verb) != nil || verb != "OK" ||
			json.Unmarshal(msg[1], &about) != nil || about != id || json.Unmarshal(msg[2], &ok) != nil {
			continue
		}
		if len(msg) > 3 {
			_ = json.Unmarshal(msg[3], &why)
		}
		return ok, why, nil
	}
}

func sendAll(web string, relays []string, log func(string)) error {
	raw, err := os.ReadFile(filepath.Join(web, watchapps.CatalogIndex))
	if err != nil {
		return err
	}
	var list watchapps.CatalogEvents
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Events)%3 != 0 {
		return errors.New("not a catalogue built by this program")
	}
	for _, relay := range relays {
		if !strings.HasPrefix(relay, "wss://") {
			return fmt.Errorf("%s is not a wss:// relay", relay)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		kept, refused, err := send(ctx, relay, list.Events)
		cancel()
		msg := fmt.Sprintf("%s: %d of %d events kept", relay, kept, len(list.Events))
		if err != nil {
			msg += ", then: " + err.Error()
		}
		log(msg)
		for _, r := range refused[:min(len(refused), 5)] {
			log("  refused " + r)
		}
	}
	return nil // a relay that says no does not stop the catalogue
}

// line makes a message fit for one line of a comment: it can quote a stranger.
func line(s string) string {
	return watchapps.ShownText(strings.NewReplacer("`", "'", "\r", " ").Replace(s), 600, false)
}

var errPrivateHost = errors.New("not a public host")

// opens tells whether anyone can open a page. The address comes from a stranger:
// only https, and only on public hosts.
func opens(address string) error {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		to, err := netip.ParseAddrPort(address)
		if ip := to.Addr().Unmap(); err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
			return errPrivateHost
		}
		return nil
	}}
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{DialContext: dialer.DialContext},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Scheme != "https" || len(via) > 4 {
				return errors.New("redirect refused")
			}
			return nil
		},
	}
	var last error
	for try := range 3 {
		time.Sleep(time.Duration(try) * 3 * time.Second)
		res, err := client.Get(address)
		if errors.Is(err, errPrivateHost) {
			return errPrivateHost
		}
		if err != nil {
			last = errors.New("no answer")
			continue
		}
		_ = res.Body.Close()
		if res.StatusCode == http.StatusOK {
			return nil
		}
		last = fmt.Errorf("HTTP %d", res.StatusCode)
		if res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests {
			break
		}
	}
	return last
}

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 4 && args[0] == "check":
		told, err := check(repo(args[1]), args[2], args[3], time.Now(), opens)
		if err == nil {
			fmt.Println(line(told))
			return
		}
		fmt.Println(line(err.Error()))
		var p person
		switch {
		case errors.As(err, &p):
			os.Exit(exitPerson)
		case errors.As(err, new(broken)):
			os.Exit(exitFailed)
		}
		os.Exit(exitRefused)
	case len(args) == 4 && args[0] == "build":
		if err := build(repo(args[1]), args[2], args[3], func(s string) { fmt.Println(line(s)) }); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailed)
		}
	case len(args) >= 3 && args[0] == "send":
		if err := sendAll(args[1], args[2:], func(s string) { fmt.Println(line(s)) }); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailed)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: store-catalog check <repository> <base> <head> | build <repository> <commit> <new directory> | send <web directory> <wss://relay>...")
		os.Exit(2)
	}
}
