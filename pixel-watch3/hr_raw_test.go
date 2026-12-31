//go:build linux

package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// The kept windows come back intact through the console encoding, newest first.
func TestHRRawKeepsTheLastWindows(t *testing.T) {
	hrRaw.Lock()
	hrRaw.windows = nil
	hrRaw.Unlock()
	t.Cleanup(func() { hrRaw.Lock(); hrRaw.windows = nil; hrRaw.Unlock() })
	at := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	for k := 0; k < hrRawKeep+1; k++ {
		keepHRRaw(at.Add(time.Duration(k)*time.Minute), "w"+string(rune('a'+k)),
			[]float64{0, 0.04, 0.08}, [][]float64{{1, 2, 3}, {float64(k), 5, 6}})
	}
	var list bytes.Buffer
	if err := writeHRRaw(&list, -1); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(list.String()), "\n"); len(lines) != hrRawKeep || !strings.HasSuffix(lines[0], "| w"+string(rune('a'+hrRawKeep))) {
		t.Fatalf("list:\n%s", list.String())
	}
	var out bytes.Buffer
	if err := writeHRRaw(&out, 0); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if lines[len(lines)-1] != "hr-raw end" {
		t.Fatalf("no end marker:\n%s", out.String())
	}
	blob, err := base64.StdEncoding.DecodeString(strings.Join(lines[1:len(lines)-1], ""))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		t.Fatal(err)
	}
	var head [2]uint32
	var rows [3][3]float32
	if binary.Read(zr, binary.LittleEndian, &head) != nil || binary.Read(zr, binary.LittleEndian, &rows) != nil {
		t.Fatal("short blob")
	}
	if head != [2]uint32{3, 2} || rows[1] != [3]float32{1, 2, 3} || rows[2][0] != hrRawKeep {
		t.Fatalf("decoded %v %v", head, rows)
	}
	if err := writeHRRaw(&out, hrRawKeep); err == nil {
		t.Fatal("a window past the kept ones was served")
	}
}
