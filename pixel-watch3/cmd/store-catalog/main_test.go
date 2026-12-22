package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
	"github.com/coder/websocket"
)

type store struct {
	t    *testing.T
	dir  string
	src  string // the authors' repository
	code string // what tea.c says in the next release
}

func newStore(t *testing.T) *store {
	s := &store{t: t, dir: t.TempDir(), src: t.TempDir(), code: "honest"}
	s.git("init", "-q", "-b", "main")
	s.write("README.md", []byte("store"), 0o644)
	s.commit()
	gitIn(t, s.src, "init", "-q", "-b", "main")
	return s
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *store) git(args ...string) string {
	s.t.Helper()
	return gitIn(s.t, s.dir, args...)
}

// source commits the app's code to the authors' repository and returns the
// commit and its source.tar.
func (s *store) source(manifest []byte) (string, []byte) {
	s.t.Helper()
	for name, body := range map[string][]byte{"tea/tea.c": []byte(s.code), "tea/manifest.json": manifest, "README.md": []byte("tea")} {
		path := filepath.Join(s.src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			s.t.Fatal(err)
		}
	}
	gitIn(s.t, s.src, "add", "-A")
	gitIn(s.t, s.src, "commit", "-q", "--allow-empty", "-m", "x")
	commit := gitIn(s.t, s.src, "rev-parse", "HEAD")
	tar, err := watchapps.SourceTar(s.src, commit, "tea")
	if err != nil {
		s.t.Fatal(err)
	}
	return commit, tar
}

// fakeBuild stands for the compiler: honest code gives the module of the
// tests, any other code something else.
func fakeBuild(dir string) ([]byte, error) {
	code, err := os.ReadFile(filepath.Join(dir, "tea.c"))
	if err != nil {
		return nil, errors.New("no tea.c")
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	module := "../../watchapps/testdata/tea.wasm"
	if string(code) != "honest" {
		module = "../../watchapps/testdata/probe.wasm"
	}
	raw, err := os.ReadFile(module)
	if err != nil {
		return nil, err
	}
	return watchapps.Pack(raw, manifest)
}

// fakeWorld fetches from the authors' repository on disk.
func (s *store) world() world {
	return world{public: public, build: fakeBuild, fetch: func(address, commit, into string) error {
		if err := os.MkdirAll(into, 0o755); err != nil {
			return err
		}
		cmd := exec.Command("git", "-C", into, "init", "-q", "--bare")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%v %s", err, out)
		}
		cmd = exec.Command("git", "-C", into, "-c", "protocol.version=2", "fetch", "-q", "--no-tags", s.src, "+refs/heads/main:refs/heads/main")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%v %s", err, out)
		}
		return exec.Command("git", "-C", into, "cat-file", "-e", commit+"^{commit}").Run()
	}}
}

func (s *store) write(path string, data []byte, mode os.FileMode) {
	s.t.Helper()
	path = filepath.Join(s.dir, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		s.t.Fatal(err)
	}
}

func (s *store) commit() string {
	s.git("add", "-A")
	s.git("commit", "-q", "--allow-empty", "-m", "x")
	return s.git("rev-parse", "HEAD")
}

// release puts a signed app where it belongs and returns its directory.
func (s *store) release(key nostr.SecretKey, version string, at nostr.Timestamp, change func(*watchapps.Listing), manifestChange ...func(string) string) string {
	s.t.Helper()
	raw, err := os.ReadFile("../../watchapps/testdata/tea.wasm")
	if err != nil {
		s.t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../../sdk/examples/tea/manifest.json")
	if err != nil {
		s.t.Fatal(err)
	}
	manifest = []byte(strings.Replace(string(manifest), "1.0.0", version, 1))
	for _, f := range manifestChange {
		manifest = []byte(f(string(manifest)))
	}
	wasm, err := watchapps.Pack(raw, manifest)
	if err != nil {
		s.t.Fatal(err)
	}
	commit, tar := s.source(manifest)
	l := watchapps.Listing{Summary: "Tea", Description: "Timer", Repository: "https://codeberg.org/example/tea", Commit: commit, SourcePath: "tea"}
	if change != nil {
		change(&l)
	}
	app, rel, asset, err := watchapps.Events(wasm, l, key.Public(), at)
	if err != nil {
		s.t.Fatal(err)
	}
	dir := "apps/" + nip19.EncodeNpub(key.Public()) + "/dev.spellbound.tea"
	for name, ev := range map[string]*nostr.Event{"app.json": &app, "release.json": &rel, "asset.json": &asset} {
		if err := ev.Sign(key); err != nil {
			s.t.Fatal(err)
		}
		s.write(dir+"/"+name, []byte(ev.String()), 0o644)
	}
	s.write(dir+"/app.wasm", wasm, 0o644)
	s.write(dir+"/source.tar", tar, 0o644)
	return dir
}

func public(address string) error {
	if strings.Contains(address, "private") {
		return errors.New("HTTP 404")
	}
	return nil
}

func TestOpensOnlyPublicHosts(t *testing.T) {
	for _, address := range []string{"https://127.0.0.1/", "https://[::1]/", "https://10.0.0.1/", "https://169.254.169.254/"} {
		if err := opens(address); err == nil {
			t.Errorf("%s was opened", address)
		}
	}
}

func TestCheck(t *testing.T) {
	key, other := nostr.Generate(), nostr.Generate()
	now := time.Now()
	at := nostr.Timestamp(now.Unix())
	const accept, refuse, human = "accept", "refuse", "person"
	for name, c := range map[string]struct {
		want string
		pr   func(s *store)
	}{
		"new author, same name": {human, func(s *store) { s.release(other, "1.0.0", at, nil) }},
		"lookalike name": {human, func(s *store) {
			s.release(other, "1.0.0", at, nil, func(m string) string { return strings.Replace(m, `"Tea"`, `"\u0422\u0435\u0430"`, 1) })
		}},
		"update":          {accept, func(s *store) { s.release(key, "1.2.0", at, nil) }},
		"new text":        {accept, func(s *store) { s.release(key, "1.1.0", at, func(l *watchapps.Listing) { l.Summary = "Better" }) }},
		"older version":   {refuse, func(s *store) { s.release(key, "1.0.9", at, nil) }},
		"older events":    {refuse, func(s *store) { s.release(key, "1.1.0", at-1000, nil) }},
		"from the future": {refuse, func(s *store) { s.release(key, "1.2.0", at+7200, nil) }},
		"private source": {refuse, func(s *store) {
			s.release(other, "1.0.0", at, func(l *watchapps.Listing) { l.Repository = "https://example.org/private" })
		}},
		"beta": {refuse, func(s *store) { s.release(key, "1.2.0", at, func(l *watchapps.Listing) { l.Channel = "beta" }) }},
		"changed file": {refuse, func(s *store) {
			s.write(s.release(other, "1.0.0", at, nil)+"/app.wasm", []byte("\x00asm\x01\x00\x00\x00"), 0o644)
		}},
		"missing file": {refuse, func(s *store) {
			if err := os.Remove(filepath.Join(s.dir, s.release(other, "1.0.0", at, nil), "asset.json")); err != nil {
				s.t.Fatal(err)
			}
		}},
		"in the place of another": {refuse, func(s *store) {
			from := filepath.Join(s.dir, s.release(other, "2.0.0", at, nil))
			to := filepath.Join(s.dir, "apps/"+nip19.EncodeNpub(key.Public())+"/dev.spellbound.tea")
			for _, n := range append([]string{"app.wasm"}, names...) {
				if err := os.Rename(filepath.Join(from, n), filepath.Join(to, n)); err != nil {
					s.t.Fatal(err)
				}
			}
		}},
		"no source named": {refuse, func(s *store) {
			s.release(other, "1.0.0", at, func(l *watchapps.Listing) { l.Commit, l.SourcePath = "", "" })
		}},
		"commit nobody has": {refuse, func(s *store) {
			s.release(other, "1.0.0", at, func(l *watchapps.Listing) { l.Commit = strings.Repeat("ab", 20) })
		}},
		"no source.tar": {refuse, func(s *store) {
			if err := os.Remove(filepath.Join(s.dir, s.release(other, "1.0.0", at, nil), "source.tar")); err != nil {
				s.t.Fatal(err)
			}
		}},
		"source.tar of other code": {refuse, func(s *store) {
			dir := s.release(other, "1.0.0", at, nil)
			s.code = "changed"
			_, tar := s.source([]byte("{}"))
			s.write(dir+"/source.tar", tar, 0o644)
		}},
		"file not built from its source": {refuse, func(s *store) {
			s.code = "spyware"
			s.release(other, "1.0.0", at, nil)
		}},
		"source in another directory": {refuse, func(s *store) {
			s.release(other, "1.0.0", at, func(l *watchapps.Listing) { l.SourcePath = "" })
		}},
		"extra file": {refuse, func(s *store) { s.write(s.release(other, "1.0.0", at, nil)+"/run.sh", []byte("x"), 0o644) }},
		"huge event": {refuse, func(s *store) { s.write(s.release(other, "1.0.0", at, nil)+"/app.json", make([]byte, 20<<10), 0o644) }},
		"link": {refuse, func(s *store) {
			path := filepath.Join(s.dir, s.release(other, "1.0.0", at, nil), "app.json")
			if err := os.Remove(path); err != nil {
				s.t.Fatal(err)
			}
			if err := os.Symlink("/etc/hostname", path); err != nil {
				s.t.Fatal(err)
			}
		}},
		"workflow": {human, func(s *store) {
			s.release(other, "1.0.0", at, nil)
			s.write(".github/workflows/check.yml", []byte("x"), 0o644)
		}},
		"removal": {human, func(s *store) { s.git("rm", "-rq", "apps") }},
		"blocked": {human, func(s *store) { s.release(nostr.SecretKey{31: 7}, "1.0.0", at, nil) }},
		"nothing": {human, func(s *store) {}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			s.write(blockedFile, []byte("# taken down\n"+nip19.EncodeNpub(nostr.SecretKey{31: 7}.Public())+" # why\n"), 0o644)
			s.release(key, "1.1.0", at-500, nil)
			base := s.commit()
			s.git("checkout", "-q", "-b", "pr")
			c.pr(s)
			told, err := check(repo(s.dir), base, s.commit(), now, s.world())
			got := accept
			var p person
			switch {
			case errors.As(err, new(broken)):
				t.Fatal(err)
			case errors.As(err, &p):
				got = human
			case err != nil:
				got = refuse
			}
			if got != c.want || (err == nil && !strings.HasPrefix(told, "dev.spellbound.tea ")) {
				t.Fatalf("%s instead of %s: %q %v", got, c.want, told, err)
			}
			t.Log(line(told), err)
		})
	}
}

// A branch made before an update of the same app must not undo it.
func TestCheckLooksAtTheMergedResult(t *testing.T) {
	key := nostr.Generate()
	at := nostr.Now()
	s := newStore(t)
	s.release(key, "1.0.0", at-900, nil)
	start := s.commit()
	s.release(key, "1.2.0", at-100, nil)
	base := s.commit()
	s.git("checkout", "-q", "-b", "late", start)
	s.release(key, "1.1.0", at-500, nil)
	if _, err := check(repo(s.dir), base, s.commit(), time.Now(), s.world()); err == nil || errors.As(err, new(broken)) {
		t.Fatalf("%v", err)
	}
}

func TestFloodWaitsForAPerson(t *testing.T) {
	s := newStore(t)
	for i := range maxPerDay {
		s.write("apps/n", []byte{byte(i)}, 0o644)
		s.commit()
	}
	base := s.git("rev-parse", "HEAD")
	s.release(nostr.Generate(), "1.0.0", nostr.Now(), nil)
	var p person
	if _, err := check(repo(s.dir), base, s.commit(), time.Now(), s.world()); !errors.As(err, &p) {
		t.Fatalf("%v", err)
	}
}

func TestBuild(t *testing.T) {
	s := newStore(t)
	bad, gone := nostr.Generate(), nostr.Generate()
	s.release(nostr.Generate(), "1.0.0", nostr.Now(), nil)
	s.write(s.release(bad, "1.0.0", nostr.Now(), nil)+"/asset.json", []byte("{}"), 0o644)
	s.release(gone, "1.0.0", nostr.Now(), nil)
	s.write(blockedFile, []byte(nip19.EncodeNpub(gone.Public())+"/dev.spellbound.tea\n"), 0o644)
	out := filepath.Join(t.TempDir(), "site")
	if err := build(repo(s.dir), s.commit(), out, func(m string) { t.Log(m) }); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(out, watchapps.CatalogIndex))
	if err != nil {
		t.Fatal(err)
	}
	var list watchapps.CatalogEvents
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Events) != 3 || len(watchapps.Catalog(list.Events, watchapps.Hosted(list.Events))) != 1 {
		t.Fatalf("%v %+v", err, list)
	}
	files, err := os.ReadDir(filepath.Join(out, "files"))
	if err != nil || len(files) != 2 { // the one app left, with its file and its source
		t.Fatalf("%v %v", files, err)
	}
	offers := watchapps.Catalog(list.Events, watchapps.Hosted(list.Events))
	if o := offers[0]; len(o.Commit) != 40 || o.SourcePath != "tea" {
		t.Fatalf("%+v", o)
	}
}

func TestSendToARelay(t *testing.T) {
	s := newStore(t)
	s.release(nostr.Generate(), "1.0.0", nostr.Now(), nil)
	web := filepath.Join(t.TempDir(), "site")
	if err := build(repo(s.dir), s.commit(), web, func(string) {}); err != nil {
		t.Fatal(err)
	}
	var got []nostr.Event
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var msg []json.RawMessage
			var ev nostr.Event
			if json.Unmarshal(raw, &msg) != nil || len(msg) != 2 || json.Unmarshal(msg[1], &ev) != nil {
				t.Errorf("not an EVENT: %s", raw)
				return
			}
			got = append(got, ev)
			reply, _ := json.Marshal([]any{"OK", ev.ID.Hex(), ev.Kind != watchapps.KindApp, "blocked: no apps here"})
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(`["NOTICE","hi"]`))
			_ = ws.Write(r.Context(), websocket.MessageText, reply)
		}
	}))
	defer relay.Close()
	var said []string
	if err := sendAll(web, []string{strings.Replace(relay.URL, "http:", "wss:", 1)}, func(m string) { said = append(said, m) }); err != nil {
		t.Fatal(err)
	}
	// wss:// to a plain server fails: the relay only counts when the line says so.
	if len(said) != 1 || !strings.Contains(said[0], "0 of 3") {
		t.Fatalf("%q", said)
	}
	events, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, _ := os.ReadFile(filepath.Join(web, watchapps.CatalogIndex))
	var list watchapps.CatalogEvents
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	kept, refused, err := send(events, strings.Replace(relay.URL, "http:", "ws:", 1), list.Events)
	if err != nil || kept != 2 || len(refused) != 1 || !strings.Contains(refused[0], "no apps here") {
		t.Fatalf("%d %q %v", kept, refused, err)
	}
	if len(got) != 3 || got[0].Kind != watchapps.KindAsset || got[2].Kind != watchapps.KindApp {
		t.Fatalf("order %v", got)
	}
}

func TestLineIsSafeInAComment(t *testing.T) {
	if got := line("a`b\n@c‮"); strings.ContainsAny(got, "`\n‮") {
		t.Fatalf("%q", got)
	}
}

// Fetches from GitHub: only with STORE_NETWORK_TEST=1.
func TestFetchFromARealHost(t *testing.T) {
	if os.Getenv("STORE_NETWORK_TEST") == "" {
		t.Skip("set STORE_NETWORK_TEST=1")
	}
	const commit = "ebbf7bc8305ca4eff407de03557616e49b3b8d9e" // SpellboundOS main, 2026-12-21
	into := filepath.Join(t.TempDir(), "git")
	start := time.Now()
	if err := fetch("https://github.com/Lwb89dev/SpellboundOS", commit, into); err != nil {
		t.Fatal(err)
	}
	tar, err := watchapps.SourceTar(into, commit, "sdk/examples/tea")
	if err != nil || len(tar) == 0 {
		t.Fatal(err)
	}
	t.Logf("%d bytes of source in %v", len(tar), time.Since(start))
	if err := fetch("https://github.com/Lwb89dev/SpellboundOS", strings.Repeat("ab", 20), filepath.Join(t.TempDir(), "git")); err == nil {
		t.Fatal("a commit nobody has was fetched")
	}
}

// A module that reads many locals after many loops: nothing for the
// interpreter, a quarter of a gigabyte for the watch's compiler.
func TestPreparesRefusesWhatTheWatchCannotCompile(t *testing.T) {
	tea, err := os.ReadFile("../../watchapps/testdata/tea.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if err := prepares(tea); err != nil {
		t.Fatalf("a real app: %v", err)
	}
	const locals, loops = 1000, 1000
	body := binary.AppendUvarint([]byte{1}, locals)
	body = append(body, 0x7f)
	for range loops {
		body = append(body, 0x03, 0x40, 0x41, 0, 0x0d, 0, 0x0b)
	}
	for i := range locals {
		body = append(append(body, 0x20), binary.AppendUvarint(nil, uint64(i))...)
		body = append(body, 0x1a)
	}
	body = append(body, 0x0b)
	code := append(binary.AppendUvarint([]byte{1}, uint64(len(body))), body...)
	m := binary.AppendUvarint([]byte{0, 0x61, 0x73, 0x6d, 1, 0, 0, 0, 1, 4, 1, 0x60, 0, 0, 3, 2, 1, 0, 10}, uint64(len(code)))
	if err := prepares(append(m, code...)); !errors.Is(err, errTooCostly) {
		t.Fatalf("the costly module: %v", err)
	}
}
