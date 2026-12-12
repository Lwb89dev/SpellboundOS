//go:build linux

package main

import (
	"bytes"
	"math/rand"
	"testing"
	"unsafe"
)

func len32(b []byte) uintptr { return uintptr(unsafe.Pointer(&b[0])) }

func randomCanvas(w, h int, seed int64, blackShare int) *Canvas {
	rng := rand.New(rand.NewSource(seed))
	c := newCanvas(w, h)
	for i := 0; i+2 < len(c.Pixels); i += 3 {
		if rng.Intn(100) < blackShare {
			c.Pixels[i], c.Pixels[i+1], c.Pixels[i+2] = 0, 0, 0
			continue
		}
		c.Pixels[i], c.Pixels[i+1], c.Pixels[i+2] = byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))
	}
	return c
}

// aligned8 returns a zeroed slice whose first byte is 8-byte aligned.
func aligned8(n int) []byte {
	b := make([]byte, n+8)
	for uintptr(len32(b))%8 != 0 {
		b = b[1:]
	}
	return b[:n]
}

func TestPresentMatchesTheReferenceConversion(t *testing.T) {
	for _, tc := range []struct{ w, h, stride int }{{456, 456, 1920}, {456, 456, 1824}, {408, 408, 1632}, {7, 5, 32}, {8, 3, 32}, {2, 2, 8}} {
		for _, black := range []int{0, 60, 100} {
			c := randomCanvas(tc.w, tc.h, int64(tc.w+black), black)
			want := c.ConvertXRGB8888Into(nil, tc.stride)
			got := aligned8(len(want))
			if rows := c.presentXRGB8888(got, tc.stride, nil); rows != tc.h {
				t.Fatalf("%+v: %d rows written, want %d", tc, rows, tc.h)
			}
			for y := 0; y < tc.h; y++ { // the padding after each row is not ours to compare
				if !bytes.Equal(got[y*tc.stride:y*tc.stride+tc.w*4], want[y*tc.stride:y*tc.stride+tc.w*4]) {
					t.Fatalf("%+v black=%d: row %d differs", tc, black, y)
				}
			}
		}
	}
}

func TestPresentSkipsRowsThatDidNotChange(t *testing.T) {
	c := randomCanvas(456, 456, 3, 30)
	dst := aligned8(1920 * 456)
	prev := make([]byte, len(c.Pixels))
	c.presentXRGB8888(dst, 1920, nil)
	copy(prev, c.Pixels)

	if rows := c.presentXRGB8888(dst, 1920, prev); rows != 0 {
		t.Fatalf("an identical frame wrote %d rows", rows)
	}
	for _, y := range []int{0, 100, 455} { // change three rows
		c.Pixels[(y*456+10)*3] ^= 0xFF
	}
	before := append([]byte(nil), dst...)
	if rows := c.presentXRGB8888(dst, 1920, prev); rows != 3 {
		t.Fatalf("three changed rows wrote %d", rows)
	}
	want := c.ConvertXRGB8888Into(nil, 1920)
	for y := 0; y < 456; y++ {
		if !bytes.Equal(dst[y*1920:y*1920+456*4], want[y*1920:y*1920+456*4]) {
			t.Fatalf("row %d is stale after the update", y)
		}
	}
	untouched := 0
	for y := 0; y < 456; y++ {
		if bytes.Equal(before[y*1920:(y+1)*1920], dst[y*1920:(y+1)*1920]) {
			untouched++
		}
	}
	if untouched != 453 {
		t.Fatalf("%d rows untouched, want 453", untouched)
	}
}

func TestPresentFallsBackWhenTheBufferIsNotAligned(t *testing.T) {
	c := randomCanvas(456, 456, 5, 40)
	want := c.ConvertXRGB8888Into(nil, 1824)
	raw := make([]byte, 1824*456+16)
	dst := raw
	for len32(dst)%8 == 0 { // start on a byte that is not 8-aligned
		dst = dst[1:]
	}
	dst = dst[:1824*456]
	if rows := c.presentXRGB8888(dst, 1824, nil); rows != 456 || !bytes.Equal(dst, want) {
		t.Fatalf("misaligned buffer: rows=%d equal=%v", rows, bytes.Equal(dst, want))
	}
}

func BenchmarkPresent456(b *testing.B) {
	c := randomCanvas(456, 456, 9, 70)
	dst := aligned8(1920 * 456)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		c.presentXRGB8888(dst, 1920, nil)
	}
}
