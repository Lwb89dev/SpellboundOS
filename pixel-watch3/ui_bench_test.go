//go:build linux

package main

import (
	"context"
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
