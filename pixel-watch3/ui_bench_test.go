//go:build linux

package main

import (
	"context"
	"fmt"
	"testing"
)

func benchRuntime(b *testing.B, size int) *osRuntime {
	b.Helper()
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(b.TempDir(), "", rt.logs)
	rt.display = &DisplayManager{backend: newMemoryDisplayBackend(size, size, 32), canvas: newCanvas(size, size), logs: rt.logs}
	rt.ui = newWatchUIShell(rt)
	return rt
}

func BenchmarkCanvasClear456(b *testing.B) {
	c := newCanvas(456, 456)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		c.Clear(colorBlack)
	}
}

func BenchmarkConvertXRGB8888_456(b *testing.B) {
	c := newCanvas(456, 456)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = c.ConvertXRGB8888(456 * 4)
	}
}

func BenchmarkConvertRGB565_456(b *testing.B) {
	c := newCanvas(456, 456)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = c.ConvertRGB565(456 * 2)
	}
}

func BenchmarkRenderHome456(b *testing.B) {
	rt := benchRuntime(b, 456)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rt.ui.Render()
	}
}

func BenchmarkRenderSettings456(b *testing.B) {
	rt := benchRuntime(b, 456)
	_ = rt.ui.SetNavigation("settings")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rt.ui.Render()
	}
}

func BenchmarkRenderQuickSettings456(b *testing.B) {
	rt := benchRuntime(b, 456)
	_ = rt.ui.SetNavigation("quick")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rt.ui.Render()
	}
}

func BenchmarkRenderNotifications456(b *testing.B) {
	rt := benchRuntime(b, 456)
	for i := 0; i < 8; i++ {
		_ = rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000, Source: "nostr", Summary: "Perché è così? Un messaggio un po' più lungo"})
	}
	_ = rt.ui.SetNavigation("alerts")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rt.ui.Render()
	}
}

func benchAlerts(b *testing.B, rt *osRuntime, n int) {
	b.Helper()
	for i := 0; i < n; i++ {
		_ = rt.store.AppendAlert(CachedAlert{Category: "zap", Author: "Outkast", Sats: 21000 + uint64(i), Source: "nostr",
			Summary: fmt.Sprintf("Perché è così? Un messaggio un po' più lungo del solito numero %d, con parole lunghe e qualche emoji", i)})
	}
}

// A frame in the middle of a notification scroll: the layout and the paint
// cost of what a finger drag asks for 60 times a second.
func BenchmarkScrollNotifications456(b *testing.B) {
	rt := benchRuntime(b, 456)
	benchAlerts(b, rt, 30)
	_ = rt.ui.SetNavigation("alerts")
	rt.ui.manual = true // the frame loop does not settle movement between frames
	_ = rt.ui.Render()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ui.mu.Lock()
		rt.ui.navS.scroller("notif").off = float64(i % 900)
		rt.ui.dirty = true
		rt.ui.mu.Unlock()
		_ = rt.ui.Render()
	}
}

// A frame while a finger drags Home sideways: two pages are laid out and one
// is painted into the scratch canvas.
func BenchmarkPageSwipe456(b *testing.B) {
	rt := benchRuntime(b, 456)
	rt.ui.manual = true
	_ = rt.ui.Render()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ui.mu.Lock()
		rt.ui.navS.pageOff = float64(-40 - i%360)
		rt.ui.dirty = true
		rt.ui.mu.Unlock()
		_ = rt.ui.Render()
	}
}
