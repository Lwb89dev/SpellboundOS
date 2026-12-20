//go:build linux

package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// qrImage draws a code with a four-module quiet zone, scale px per module.
func qrImage(q *qrCode, scale int) *image.Gray {
	n := (q.size + 8) * scale
	img := image.NewGray(image.Rect(0, 0, n, n))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if !q.modules[y][x] {
				continue
			}
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetGray((x+4)*scale+dx, (y+4)*scale+dy, color.Gray{})
				}
			}
		}
	}
	return img
}

func TestQRSizesAndLimits(t *testing.T) {
	for _, c := range []struct {
		text string
		size int
	}{
		{"", 21},
		{strings.Repeat("a", 14), 21},  // version 1-M holds 14 bytes
		{strings.Repeat("a", 15), 25},  // version 2
		{strings.Repeat("a", 213), 57}, // version 10-M holds 213 bytes
	} {
		q, err := encodeQR(c.text)
		if err != nil || q.size != c.size {
			t.Fatalf("encodeQR(%d bytes) = size %v, %v; want %d", len(c.text), q, err, c.size)
		}
	}
	if _, err := encodeQR(strings.Repeat("a", 214)); err != errQRTooLong {
		t.Fatalf("214 bytes: err = %v, want errQRTooLong", err)
	}
}

// The codes read back with a real decoder, across versions 1 to 10.
func TestQRReadsBackWithZbar(t *testing.T) {
	zbar, err := exec.LookPath("zbarimg")
	if err != nil {
		t.Skip("zbarimg not installed")
	}
	dir := t.TempDir()
	texts := []string{
		"HELLO",
		"https://zapstore.dev/apps/dev.spellboundfit",
		"https://zapstore.dev/apps/naddr1qvzqqqr7pvpzpexample0123456789abcdefghijklmnop",
		"Città, perché? ✓ " + strings.Repeat("0123456789", 8),
		strings.Repeat("spellbound-", 19),
	}
	for i, text := range texts {
		q, err := encodeQR(text)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "qr.png")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, qrImage(q, 6)); err != nil {
			t.Fatal(err)
		}
		f.Close()
		out, err := exec.Command(zbar, "--raw", "-q", "-Sbinary", path).Output()
		if err != nil {
			t.Fatalf("text %d (version %d): zbarimg found no code: %v", i, (q.size-17)/4, err)
		}
		if got := strings.TrimSuffix(string(out), "\n"); got != text {
			t.Fatalf("text %d (version %d): read %q, want %q", i, (q.size-17)/4, got, text)
		}
	}
}
