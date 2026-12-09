//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoadstrLiteOfflineAStarRoutingReroutePOIAnd2DMap(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.display = newDisplayManager("/nonexistent/fb0", rt.logs)
	rt.ui = newWatchUIShell(rt)
	rt.nav = newRoadstrLiteEngine(rt, t.TempDir(), 4*1024*1024)
	rt.wireSubsystems()

	// Build a small offline OSM-style city graph (north -> turn right east -> destination + alt detour).
	pkg := OfflineMapPackage{
		SchemaVersion: 1,
		RegionID:      "bologna-center",
		Name:          "Bologna Center",
		Version:       "2026.12",
		License:       "ODbL-1.0",
		Attribution:   "OpenStreetMap contributors",
		BBox:          MapBBox{MinLat: 44.490, MinLon: 11.335, MaxLat: 44.505, MaxLon: 11.355},
		Profiles:      []RoutingProfile{RouteWalking, RouteCycling, RouteHiking},
		Nodes: []MapNode{
			{ID: 1, Lat: 44.4940, Lon: 11.3400}, // Start
			{ID: 2, Lat: 44.4960, Lon: 11.3400}, // North intersection (~222m)
			{ID: 3, Lat: 44.4960, Lon: 11.3435}, // East turn (~278m)
			{ID: 4, Lat: 44.4940, Lon: 11.3435}, // Alternate south node
		},
		Edges: []MapEdge{
			{From: 1, To: 2, Name: "Via Indipendenza", WalkingOK: true, CyclingOK: true, HikingOK: true},
			{From: 2, To: 3, Name: "Via Rizzoli", WalkingOK: true, CyclingOK: true, HikingOK: true},
			{From: 1, To: 4, Name: "Via Farini", WalkingOK: true, CyclingOK: false, HikingOK: true},
			{From: 4, To: 3, Name: "Via Santo Stefano", WalkingOK: true, CyclingOK: true, HikingOK: true},
		},
		POIs: []MapPOI{
			{ID: "poi-1", Name: "Fontana del Nettuno", Category: "water", Lat: 44.4943, Lon: 11.3426},
			{ID: "poi-2", Name: "Bike Repair Piazza", Category: "bike", Lat: 44.4958, Lon: 11.3418},
		},
	}
	raw, _ := json.Marshal(pkg)
	sum := sha256.Sum256(raw)

	// Reject mismatched checksum; accept verified checksum.
	if _, err := rt.nav.InstallMapPackage(raw, "0000"); err == nil {
		t.Fatal("expected SHA-256 mismatch to reject map package")
	}
	if _, err := rt.nav.InstallMapPackage(raw, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("InstallMapPackage failed: %v", err)
	}

	// Offline POI search works with zero network access.
	pois := rt.nav.SearchPOIs("nettuno", "water")
	if len(pois) != 1 || pois[0].Name != "Fontana del Nettuno" {
		t.Fatalf("unexpected offline POI search result: %+v", pois)
	}

	// Compute cycling route 1 -> 3: must pick 1 -> 2 -> 3 with a "right" turn at node 2!
	route, err := rt.nav.ComputeRoute("bologna-center", 1, 3, RouteCycling)
	if err != nil {
		t.Fatalf("ComputeRoute failed: %v", err)
	}
	if len(route.Path) != 3 || route.Path[1].ID != 2 || route.TotalDistanceM < 450 {
		t.Fatalf("unexpected cycling route: %+v", route)
	}
	if route.Steps[1].Maneuver != "right" {
		t.Fatalf("expected right turn maneuver at node 2, got %q", route.Steps[1].Maneuver)
	}
	// Location source must explicitly report "unavailable" until real GNSS fix arrives.
	if st := rt.nav.Status(); st.LocationSource != "unavailable" || st.HasGNSSFix {
		t.Fatalf("expected unavailable location source without GNSS, got %+v", st)
	}

	// Off-route GNSS fix near node 4 (>35m away from 1->2->3) triggers automatic offline reroute!
	rerouted, err := rt.nav.UpdateGNSSFix(44.4940, 11.3435, true)
	if err != nil {
		t.Fatal(err)
	}
	if rt.nav.Status().LocationSource != "gnss" || rerouted.RerouteCount != 1 || rerouted.Path[0].ID != 4 {
		t.Fatalf("expected automatic offline reroute from node 4 via GNSS, got %+v", rerouted)
	}

	// Arrival detection within 20m of destination node 3.
	arrived, err := rt.nav.UpdateGNSSFix(44.4960, 11.3435, true)
	if err != nil || !arrived.Arrived {
		t.Fatalf("expected arrival state at destination, err=%v route=%+v", err, arrived)
	}

	// 2D circular OLED vector map renderer + CLI output.
	ppm := filepath.Join(t.TempDir(), "roadstr.ppm")
	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"nav", "render", ppm}, rt); err != nil {
		t.Fatal(err)
	}
	img, err := os.ReadFile(ppm)
	if err != nil || !bytes.HasPrefix(img, []byte("P6\n408 408\n255\n")) {
		t.Fatalf("invalid 2D map PPM output: err=%v len=%d", err, len(img))
	}

	// Verify nav haptics differentiate left/right/arrive/off-route.
	hm := newHapticsManager("/nonexistent/vib", t.TempDir(), t.TempDir(), true, nil)
	hm.sleep = func(time.Duration) {}
	hm.HandleBusEvent(OSEvent{Topic: "nav", Type: "update", Payload: map[string]any{"maneuver": "arrive"}})
	if hm.Status().LastPattern != HapticNavArrive {
		t.Fatalf("expected HapticNavArrive, got %s", hm.Status().LastPattern)
	}
	hm.HandleBusEvent(OSEvent{Topic: "nav", Type: "update", Payload: map[string]any{"maneuver": "off-route"}})
	if hm.Status().LastPattern != HapticNavOffRoute {
		t.Fatalf("expected HapticNavOffRoute, got %s", hm.Status().LastPattern)
	}
	_ = strings.Contains(out.String(), "Rendered")
}
