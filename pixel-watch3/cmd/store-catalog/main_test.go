package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.spellboundfit/watch/watchapps"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

type store struct {
	t   *testing.T
	dir string
}

func newStore(t *testing.T) *store {
	s := &store{t, t.TempDir()}
	s.git("init", "-q", "-b", "main")
	s.write("README.md", []byte("store"), 0o644)
	s.commit()
	return s
}

func (s *store) git(args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", s.dir, "-c", "user.name=test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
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
func (s *store) release(key nostr.SecretKey, version string, at nostr.Timestamp, change func(*watchapps.Listing)) string {
	s.t.Helper()
	raw, err := os.ReadFile("../../watchapps/testdata/tea.wasm")
	if err != nil {
		s.t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../../sdk/examples/tea/manifest.json")
	if err != nil {
		s.t.Fatal(err)
	}
	wasm, err := watchapps.Pack(raw, []byte(strings.Replace(string(manifest), "1.0.0", version, 1)))
	if err != nil {
		s.t.Fatal(err)
	}
	l := watchapps.Listing{Summary: "Tea", Description: "Timer", Repository: "https://codeberg.org/example/tea"}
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
	return dir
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
		"new author, same id": {accept, func(s *store) { s.release(other, "1.0.0", at, nil) }},
		"update":              {accept, func(s *store) { s.release(key, "1.2.0", at, nil) }},
		"new text":            {accept, func(s *store) { s.release(key, "1.1.0", at, func(l *watchapps.Listing) { l.Summary = "Better" }) }},
		"older version":       {refuse, func(s *store) { s.release(key, "1.0.9", at, nil) }},
		"older events":        {refuse, func(s *store) { s.release(key, "1.1.0", at-1000, nil) }},
		"from the future":     {refuse, func(s *store) { s.release(key, "1.2.0", at+7200, nil) }},
		"beta":                {refuse, func(s *store) { s.release(key, "1.2.0", at, func(l *watchapps.Listing) { l.Channel = "beta" }) }},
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
			told, err := check(repo(s.dir), base, s.commit(), now)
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
	if _, err := check(repo(s.dir), base, s.commit(), time.Now()); err == nil || errors.As(err, new(broken)) {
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
	if _, err := check(repo(s.dir), base, s.commit(), time.Now()); !errors.As(err, &p) {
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
	if err != nil || len(files) == 0 {
		t.Fatalf("%v %v", files, err)
	}
}

func TestLineIsSafeInAComment(t *testing.T) {
	if got := line("a`b\n@c‮"); strings.ContainsAny(got, "`\n‮") {
		t.Fatalf("%q", got)
	}
}
