package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, text string) {
		if err := os.WriteFile(p(name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("key.pub", "# no key yet\n")
	write("boot.img", "ANDROID!....Linux version 6.6 (spellbound@spellboundos)....")
	write("other.img", "ANDROID!....Linux version 6.6 (spellbound@spellboundos).,..")
	write("stock.img", "ANDROID!....Linux version 6.6 (build@somewhere)....")
	if err := run([]string{"keygen", p("key"), p("key.pub")}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p("key")); st.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode %v", st.Mode())
	}
	if run([]string{"keygen", p("key2"), p("key.pub")}) == nil {
		t.Fatal("a second key replaced the first")
	}
	if err := run([]string{"sign", p("key"), "v90", p("boot.img"), p("update.json")}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", p("key.pub"), p("boot.img"), p("update.json")}); err != nil {
		t.Fatal(err)
	}
	if run([]string{"verify", p("key.pub"), p("other.img"), p("update.json")}) == nil {
		t.Fatal("another image passed")
	}
	for _, bad := range [][]string{{"v0", "boot.img"}, {"90", "boot.img"}, {"v90", "stock.img"}, {"v90", "key.pub"}} {
		if run([]string{"sign", p("key"), bad[0], p(bad[1]), p("x.json")}) == nil {
			t.Fatalf("signed %v", bad)
		}
	}
	if err := os.Mkdir(p(".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if run([]string{"keygen", p("key3"), p("new.pub")}) == nil {
		t.Fatal("a private key was written inside a repository")
	}
}
