//go:build linux

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dev.spellboundfit/watch/updatesig"
)

func TestPowerProfilesAndStorageQuotas(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "75", "Discharging", "0")
	rt := newOSRuntime(t.Context(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)

	for _, name := range []PowerProfileName{
		ProfileUltraLowPower, ProfileNormal, ProfileFitness, ProfileNavigation, ProfileMedia, ProfileDevelopment,
	} {
		spec, err := ApplyPowerProfile(rt, name)
		if err != nil {
			t.Fatalf("ApplyPowerProfile(%s) failed: %v", name, err)
		}
		if !spec.ThermalGuardLocked || !spec.ClockAlarmsActive {
			t.Fatalf("profile %s must preserve thermal guard and clock/alarms", name)
		}
	}
	if _, err := ApplyPowerProfile(rt, "overclock"); err == nil {
		t.Fatal("unknown power profile must fail")
	}

	root := t.TempDir()
	qm := newStorageQuotaManager(root, 4096, 1024) // 3072 B max usable
	qm.quotas["maps"] = 2048
	qm.quotas["logs"] = 1024
	if err := os.MkdirAll(filepath.Join(root, "maps"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "maps", "r.sbmap"), make([]byte, 1500), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := qm.CanAllocate("maps", 600); err == nil {
		t.Fatal("expected category quota enforcement")
	}
	if err := qm.CanAllocate("media", 2000); err == nil {
		t.Fatal("expected reserved free space floor enforcement")
	}
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "logs", "old.log"), make([]byte, 400), 0o600); err != nil {
		t.Fatal(err)
	}
	if freed := qm.CleanupTransient(); freed != 400 {
		t.Fatalf("expected 400 bytes freed, got %d", freed)
	}
}

// Security fuzz targets for all untrusted parsers and wire formats (Section 31/32).

func FuzzDecodeWatchFace(f *testing.F) {
	f.Add([]byte(`{"version":1,"name":"Fuzz","background":0,"accent":16736824,"effect":"halo","layers":[{"kind":"time","x":500,"y":500,"size":500,"angle":0,"color":16777215,"style":"clean"}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte{0xff, 0x00, 0x7b})
	f.Fuzz(func(t *testing.T, raw []byte) {
		face, err := decodeWatchFace(raw)
		if err == nil && face != nil {
			c := newCanvas(64, 64)
			_ = renderWatchFaceSafe(c, face, faceData{now: time.Unix(1796800000, 0).UTC(), battery: 50}, false)
			_ = renderWatchFaceSafe(c, face, faceData{now: time.Unix(1796800000, 0).UTC(), battery: 50}, true)
		}
	})
}

func FuzzParseBolt11AmountMsat(f *testing.F) {
	f.Add("lnbc210u1p0testqqqqqq")
	f.Add("lnbc1m1p0testqqqqqq")
	f.Add("lnbc999999999999999999999999m1p0testqqqqqq")
	f.Add("lntb100p1p0testqqqqqq")
	f.Fuzz(func(t *testing.T, inv string) {
		_, _ = parseBolt11AmountMsat(inv)
	})
}

func FuzzDecodeCompanionFrames(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, payload []byte) {
		_, _ = decodeNotifyPost(payload)
		_, _ = decodeNavUpdate(payload)
		_, _ = decodeCallState(payload)
		_, _ = decodeMediaState(payload)
	})
}

func FuzzVerifyUpdateManifest(f *testing.F) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	f.Add([]byte(`{"schema_version":1,"version":"0.4.0","version_code":40,"board":"sol","image_sha256":"0000","image_size":10,"signature_hex":"aa"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var m updatesig.Manifest
		if json.Unmarshal(raw, &m) == nil {
			_ = updatesig.Verify(m, pub)
		}
	})
}

// Performance benchmarks measuring real rendering & routing cost (Section 27).

func BenchmarkSpellboundFxZap456(b *testing.B) {
	fx := NewFxEffect(FxOptions{
		Kind: FxZap, Client: "Outkast", Author: "satoshi", AmountSats: 21000,
		VerificationStatus: VerifyVerifiedProtocol, Seed: 7, Width: 456, Height: 456,
	})
	c := newCanvas(456, 456)
	surf := newFxSurface(456, 456)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t := 0.45 + float64(i%60)*0.02
		surf = fx.RenderAt(c, surf, t)
	}
}

func BenchmarkWatchFaceAOD456(b *testing.B) {
	face := &WatchFace{
		Version: 1, Name: "Bench", Background: 0x080809, Accent: 0xFF6238, Effect: "halo",
		Layers: []faceLayer{
			{Kind: "time", X: 500, Y: 480, Size: 520, Color: 0xFFFFFF, Style: "clean"},
			{Kind: "battery", X: 500, Y: 700, Size: 160, Color: 0xFF6238, Style: "clean"},
		},
	}
	c := newCanvas(456, 456)
	data := faceData{now: time.Date(2026, 12, 9, 10, 8, 0, 0, time.UTC), battery: 84}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		renderWatchFaceAOD(c, face, data)
	}
}

func BenchmarkRoadstrLiteAStar(b *testing.B) {
	pkg := &OfflineMapPackage{
		SchemaVersion: 1, RegionID: "bench", License: "ODbL-1.0", Attribution: "OSM",
	}
	// 10x10 = 100-node grid graph (~180 edges)
	for r := 0; r < 10; r++ {
		for col := 0; col < 10; col++ {
			id := r*10 + col + 1
			pkg.Nodes = append(pkg.Nodes, MapNode{ID: id, Lat: 44.49 + float64(r)*0.001, Lon: 11.34 + float64(col)*0.001})
			if col < 9 {
				pkg.Edges = append(pkg.Edges, MapEdge{From: id, To: id + 1, WalkingOK: true, CyclingOK: true, HikingOK: true})
			}
			if r < 9 {
				pkg.Edges = append(pkg.Edges, MapEdge{From: id, To: id + 10, WalkingOK: true, CyclingOK: true, HikingOK: true})
			}
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := computeAStar(pkg, 1, 100, RouteCycling); err != nil {
			b.Fatal(err)
		}
	}
}
