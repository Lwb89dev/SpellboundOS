package watchapps

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func gitRepo(t *testing.T, files map[string]string) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(body, "->") {
			if err := os.Symlink(strings.TrimPrefix(body, "->"), path); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-q", "-m", "x")
	return dir, run("rev-parse", "HEAD")
}

func TestSourceTarIsTheSameForEveryone(t *testing.T) {
	files := map[string]string{"app/b.c": "b", "app/a.c": "a", "app/sub/x.h": "x", "other/y.c": "y"}
	one, c1 := gitRepo(t, files)
	time.Sleep(1100 * time.Millisecond) // another time, another commit id, the same files
	two, c2 := gitRepo(t, files)
	a, err := SourceTar(one, c1, "app")
	if err != nil {
		t.Fatal(err)
	}
	b, err := SourceTar(two, c2, "app")
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("differs: %v", err)
	}
	var names []string
	r := tar.NewReader(bytes.NewReader(a))
	for h, err := r.Next(); err == nil; h, err = r.Next() {
		if !h.ModTime.Equal(time.Unix(0, 0)) || h.Uid != 0 || h.Uname != "" {
			t.Fatalf("%+v", h)
		}
		names = append(names, h.Name)
	}
	if !slices.Equal(names, []string{"a.c", "b.c", "sub/x.h"}) {
		t.Fatalf("%q", names)
	}
	out := t.TempDir()
	if err := UnpackSource(a, out); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(out, "sub", "x.h")); err != nil || string(raw) != "x" {
		t.Fatalf("%q %v", raw, err)
	}
	if whole, err := SourceTar(one, c1, ""); err != nil || len(whole) <= len(a) {
		t.Fatalf("whole repository: %v", err)
	}
}

func TestSourceTarRefuses(t *testing.T) {
	dir, commit := gitRepo(t, map[string]string{"app/a.c": "a", "app/link.h": "->/etc/hostname"})
	if _, err := SourceTar(dir, commit, "app"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("link: %v", err)
	}
	for _, p := range []string{"../app", "/app", "app/../app", "app/", "a\\b"} {
		if _, err := SourceTar(dir, commit, p); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if _, err := SourceTar(dir, commit, "nothing"); err == nil {
		t.Error("empty directory accepted")
	}
}

func TestUnpackSourceTakesOnlyPlainLocalFiles(t *testing.T) {
	for name, h := range map[string]tar.Header{
		"up":       {Typeflag: tar.TypeReg, Name: "../x"},
		"absolute": {Typeflag: tar.TypeReg, Name: "/tmp/x"},
		"link":     {Typeflag: tar.TypeSymlink, Name: "x", Linkname: "/etc/passwd"},
		"device":   {Typeflag: tar.TypeChar, Name: "x"},
		"unclean":  {Typeflag: tar.TypeReg, Name: "a//b"},
	} {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		if err := UnpackSource(buf.Bytes(), t.TempDir()); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSourceOf(t *testing.T) {
	good := strings.Repeat("0a", 20)
	for _, c := range []struct {
		tags nostr.Tags
		ok   bool
	}{
		{nostr.Tags{{"commit", good}, {"source_path", "sdk/examples/tea"}}, true},
		{nostr.Tags{{"commit", good}}, true},
		{nostr.Tags{{"commit", strings.Repeat("0a", 32)}}, true},
		{nostr.Tags{}, false},
		{nostr.Tags{{"commit", "main"}}, false},
		{nostr.Tags{{"commit", strings.ToUpper(good)}}, false},
		{nostr.Tags{{"commit", good}, {"commit", good}}, false},
		{nostr.Tags{{"commit", good}, {"source_path", "../x"}}, false},
		{nostr.Tags{{"commit", good}, {"source_path", "-x"}}, false},
	} {
		if _, _, err := SourceOf(nostr.Event{Tags: c.tags}); (err == nil) != c.ok {
			t.Errorf("%v: %v", c.tags, err)
		}
	}
	l := Listing{Summary: "s", Description: "d", Repository: "https://example.org/r", SourcePath: "app"}
	if l.Validate() == nil {
		t.Error("source_path without commit accepted")
	}
}

func TestMakeDeps(t *testing.T) {
	got := makeDeps("app.o: app.c ./spellbound.h \\\n  /usr/lib/clang/23/include/stdint.h my\\ file.h a$$b.h\n")
	want := []string{"app.c", "./spellbound.h", "/usr/lib/clang/23/include/stdint.h", "my file.h", "a$b.h"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

// An app that can send data away must say which source it was built from.
func TestOutboundPermissionNeedsItsSource(t *testing.T) {
	outbound[PermVibrate] = true
	defer delete(outbound, PermVibrate)
	key := nostr.Generate()
	wasm := probe(t, "1.0.0")
	l := Listing{Summary: "s", Description: "d", Repository: "https://example.org/r"}
	for _, commit := range []string{"", strings.Repeat("0a", 20)} {
		l.Commit = commit
		_, _, asset, err := Events(wasm, l, key.Public(), nostr.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := asset.Sign(key); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyAsset(asset, wasm); (err == nil) != (commit != "") {
			t.Fatalf("commit %q: %v", commit, err)
		}
	}
}

// The watch checks only the author's signature. Before an app may send data
// off the watch, the watch must also check that the catalogue built it again
// from its source: that check does not exist yet, so neither may such a
// permission. Write the check first, then change this test.
func TestNoOutboundPermissionYet(t *testing.T) {
	for _, p := range Permissions {
		if outbound[p] {
			t.Fatalf("%q lets data leave the watch: first make the watch check the catalogue's rebuild (docs/WATCH_APPS.md)", p)
		}
	}
}

// The examples are built from their own directory, like any other app.
func TestExamplesCarryTheirHeader(t *testing.T) {
	want, err := os.ReadFile("../../sdk/spellbound.h")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"examples/breathe", "examples/tea", "template"} {
		got, err := os.ReadFile(filepath.Join("../../sdk", dir, "spellbound.h"))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("sdk/%s/spellbound.h is not a copy of sdk/spellbound.h: %v", dir, err)
		}
	}
}

// needs CLANG and WASM_LD (or clang and wasm-ld) able to build for wasm32.
func toolchain(t *testing.T) Toolchain {
	tc := DefaultToolchain()
	if _, _, err := tc.Version(context.Background()); err != nil {
		t.Skipf("no toolchain: %v", err)
	}
	return tc
}

func TestBuildIsReproducible(t *testing.T) {
	tc := toolchain(t)
	src := t.TempDir()
	for _, f := range []string{"../../sdk/examples/tea/tea.c", "../../sdk/examples/tea/manifest.json", "../../sdk/spellbound.h"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, filepath.Base(f)), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	a, err := Build(ctx, src, tc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(a); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(src, moved); err != nil {
		t.Fatal(err)
	}
	b, err := Build(ctx, moved, tc)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("another directory, other bytes: %v", err)
	}
	t.Logf("%d bytes; pinned: %v", len(a), tc.Pinned(ctx))
}

func TestBuildReadsNothingOutsideItsDirectory(t *testing.T) {
	tc := toolchain(t)
	outside := filepath.Join(t.TempDir(), "secret.h")
	if err := os.WriteFile(outside, []byte("int secret = 42;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, include := range map[string]string{"absolute": outside, "up": "../secret.h", "embed": "x.h\"\nconst char e[] = {\n#embed \"" + outside} {
		src := filepath.Join(filepath.Dir(outside), "app-"+name)
		if err := os.Mkdir(src, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest, _ := os.ReadFile("../../sdk/examples/tea/manifest.json")
		_ = os.WriteFile(filepath.Join(src, "manifest.json"), manifest, 0o644)
		_ = os.WriteFile(filepath.Join(src, "app.c"), []byte("#include \""+include+"\"\nint sb_frame(void){return secret;}\n"), 0o644)
		_, err := Build(context.Background(), src, tc)
		if err == nil || !(strings.Contains(err.Error(), "outside its directory") || strings.Contains(err.Error(), "#embed")) || strings.Contains(err.Error(), "42") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
