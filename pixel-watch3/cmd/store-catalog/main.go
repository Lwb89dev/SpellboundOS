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
//	apps/<npub>/<app id>/{app.wasm,app.json,release.json,asset.json,source.tar}
//
// What a pull request brings is only ever read as data, out of git's object
// store: it is not checked out and nothing in it is run.
//
// The release names the commit and the directory of its source. The check
// fetches that commit from the app's repository, requires source.tar to be
// exactly that directory, and builds the app again from it with the pinned
// compiler (watchapps.Build: a fixed recipe, no script of the author): the
// result must be the signed file, byte for byte. source.tar stays in the
// catalogue, so the source outlives the author's repository.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"runtime"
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
	wasm, source        []byte // source is nil for the apps from before source.tar
	offer               watchapps.Offer
}

var (
	place = regexp.MustCompile(`^(apps/(npub1[0-9a-z]{58})/([a-z0-9_.-]{1,128}))/(app\.wasm|app\.json|release\.json|asset\.json|source\.tar)$`)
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
	if _, ok := files[dir+"/source.tar"]; ok {
		if e.source, err = r.read(files, dir+"/source.tar", watchapps.MaxSourceBytes+2<<20); err != nil {
			return nil, err
		}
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

// world is what the check needs from outside the catalogue; the tests replace it.
type world struct {
	public func(address string) error               // the page opens for anyone
	fetch  func(address, commit, into string) error // the commit, into a new git directory
	build  func(dir string) ([]byte, error)         // the app, from its source
}

// check decides about the changes between base and head as they would be merged.
func check(r repo, base, head string, now time.Time, w world) (string, error) {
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
			return "", fmt.Errorf("%q does not belong here: an app is apps/<npub>/<app id>/ with app.wasm, app.json, release.json, asset.json and source.tar", path)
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
	taken := r.names(before)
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
		if err := w.public(e.offer.Repository); err != nil {
			return "", fmt.Errorf("%s: the source code must be public, but %s does not open: %w", dir, e.offer.Repository, err)
		}
		if err := prepares(e.wasm); err != nil {
			return "", fmt.Errorf("%s: %w", dir, err)
		}
		if err := reproduce(e, w); err != nil {
			return "", wrap(dir, err)
		}
		// Last, so that a person sees only what breaks no rule.
		if other := lookalike(e, taken); other != "" {
			return "", person(dir + ": its name looks like the name of " + other + ", by another author")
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

// names reads the names of the apps in a tree: skeleton -> "npub/id" of each.
func (r repo) names(files map[string]file) map[string][]string {
	out := map[string][]string{}
	for path := range files {
		m := place.FindStringSubmatch(path)
		if m == nil || m[4] != "app.json" {
			continue
		}
		raw, err := r.read(files, path, maxEventFile)
		var ev nostr.Event
		if err != nil || json.Unmarshal(raw, &ev) != nil {
			continue
		}
		for _, tag := range ev.Tags {
			if len(tag) >= 2 && tag[0] == "name" {
				if k := watchapps.Skeleton(tag[1]); k != "" {
					out[k] = append(out[k], m[2]+"/"+m[3])
				}
			}
		}
	}
	return out
}

// lookalike names an app of another author whose name looks like one of this
// app's names, in any language, or "".
func lookalike(e *entry, taken map[string][]string) string {
	m, err := watchapps.ManifestOf(e.wasm)
	if err != nil {
		return ""
	}
	own := nip19.EncodeNpub(e.app.PubKey) + "/"
	names := []string{m.Name}
	for _, n := range m.Names {
		names = append(names, n)
	}
	for _, n := range names {
		k := watchapps.Skeleton(n)
		if k == "" {
			continue // no letter or digit: nothing to compare
		}
		for _, other := range taken[k] {
			if !strings.HasPrefix(other, own) {
				return other
			}
		}
	}
	return ""
}

// Limits of prepares: a computer is many times faster than the watch, which
// gives an app 5 s of processor and 192 MiB to compile (app_trial.go).
const (
	prepareTime   = 2 * time.Second
	prepareMemory = 128 << 20
)

// prepares compiles the app with the compiler the watch uses: some modules the
// interpreter of Check reads in a blink take that compiler minutes and
// gigabytes. The watch refuses them anyway; refused here, the author learns it.
func prepares(wasm []byte) error {
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- watchapps.CompileForTrial(wasm) }()
	select {
	case err := <-done:
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		switch {
		case err != nil:
			return fmt.Errorf("the watch cannot compile it: %w", err)
		case time.Since(start) > prepareTime || after.TotalAlloc-before.TotalAlloc > prepareMemory:
			return errTooCostly
		}
		return nil
	case <-time.After(5 * prepareTime): // the compiler goes on; the command ends soon
		return errTooCostly
	}
}

var errTooCostly = errors.New("compiling it takes the watch too much memory or time: split large functions, use fewer locals")

// reproduce checks that the app is built from the source it names: that commit
// of its repository, that directory, and nothing else.
func reproduce(e *entry, w world) error {
	commit, dir, err := watchapps.SourceOf(e.asset)
	if err != nil {
		return fmt.Errorf("%w (make the release with: spellbound apps release)", err)
	}
	if e.source == nil {
		return errors.New("source.tar is missing: the catalogue keeps the source of every app")
	}
	work, err := os.MkdirTemp("", "store-source-")
	if err != nil {
		return broken{err}
	}
	defer os.RemoveAll(work)
	fetched := filepath.Join(work, "git")
	if err := w.fetch(e.offer.Repository, commit, fetched); err != nil {
		return fmt.Errorf("commit %s of %s cannot be fetched (push it, and give the address git clones): %w", commit, e.offer.Repository, err)
	}
	want, err := watchapps.SourceTar(fetched, commit, dir)
	if err != nil {
		return fmt.Errorf("source %q at %s: %w", dirName(dir), commit, err)
	}
	if !bytes.Equal(want, e.source) {
		return fmt.Errorf("source.tar is not the directory %q at commit %s: make it with spellbound apps release", dirName(dir), commit)
	}
	src := filepath.Join(work, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		return broken{err}
	}
	if err := watchapps.UnpackSource(e.source, src); err != nil {
		return err
	}
	if err := watchapps.CheckSource(src); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	built, err := w.build(src)
	if err != nil {
		return fmt.Errorf("the app does not build from its source with %s: %w", watchapps.BuildToolchain, err)
	}
	if !bytes.Equal(built, e.wasm) {
		sum := sha256.Sum256(built)
		return fmt.Errorf("built again from its source with %s, the app comes out different (sha256 %s): the signed file was not made from that commit, or not with spellbound apps release and %s",
			watchapps.BuildToolchain, hex.EncodeToString(sum[:8]), watchapps.BuildToolchain)
	}
	return nil
}

func dirName(dir string) string {
	if dir == "" {
		return "."
	}
	return dir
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
		if e.source != nil { // next to the file it was built into
			if err := os.WriteFile(filepath.Join(dir, watchapps.SourceFile(e.asset)), e.source, 0o644); err != nil {
				return err
			}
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

// fetch gets one commit of a stranger's repository into a new bare git
// directory: over https only, without prompts or credentials, objects checked.
func fetch(address, commit, into string) error {
	if err := opens(address); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	git := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", into,
			"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "credential.helper=",
			"-c", "transfer.fsckObjects=true", "-c", "core.askPass=true"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
			return fmt.Errorf("git %s: %s", args[0], msg)
		}
		return nil
	}
	if err := os.MkdirAll(into, 0o755); err != nil {
		return broken{err}
	}
	if err := git("init", "-q", "--bare"); err != nil {
		return broken{err}
	}
	if git("fetch", "-q", "--no-tags", "--depth=1", address, commit) == nil {
		return nil
	}
	// Some servers give only branches and tags: the commit must be in one.
	if err := git("fetch", "-q", "--no-tags", address, "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*"); err != nil {
		return err
	}
	if git("cat-file", "-e", commit+"^{commit}") != nil {
		return errors.New("no branch or tag holds it")
	}
	return nil
}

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
		tools := watchapps.DefaultToolchain()
		if err := tools.Pinned(context.Background()); err != nil {
			fmt.Println(line(err.Error()))
			os.Exit(exitFailed)
		}
		w := world{public: opens, fetch: fetch, build: func(dir string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			return watchapps.Build(ctx, dir, tools)
		}}
		told, err := check(repo(args[1]), args[2], args[3], time.Now(), w)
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
