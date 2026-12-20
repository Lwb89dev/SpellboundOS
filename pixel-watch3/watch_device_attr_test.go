package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadAttributeTrimsAndToleratesMissing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "capacity"), []byte(" 97\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readAttribute(dir, "capacity"); got != "97" {
		t.Fatalf("capacity = %q, want 97", got)
	}
	if got := readAttribute(dir, "missing"); got != "" {
		t.Fatalf("missing = %q, want empty", got)
	}
	long := strings.Repeat("x", 9000)
	if err := os.WriteFile(filepath.Join(dir, "long"), []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readAttribute(dir, "long"); got != long {
		t.Fatalf("long attribute read %d bytes, want %d", len(got), len(long))
	}
}
