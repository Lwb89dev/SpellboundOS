//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchFaceCompanionInstallValidateAndReset(t *testing.T) {
	store := newStateStore(t.TempDir(), "", nil)
	rt := &osRuntime{store: store, display: newDisplayManager("/nonexistent/fb", nil)}
	rt.ui = newWatchUIShell(rt)
	bridge := newOSWatchBridge(rt, false)
	if bridge.status().supported&featureFace == 0 {
		t.Fatal("face receiver did not advertise support")
	}
	face := WatchFace{Version: 1, Name: "Offline", Background: 0x050505, Accent: 0xFF6238, Effect: "halo"}
	face.Layers = []faceLayer{
		{Kind: "diamond", X: 500, Y: 500, Size: 400, Angle: 25, Color: 0xFF6238, Style: "glow"},
		{Kind: "time", X: 500, Y: 250, Size: 550, Color: 0xFFFFFF, Style: "clean"},
		{Kind: "battery", X: 500, Y: 750, Size: 250, Color: 0xEEEEEE, Style: "shadow"},
	}
	image, err := json.Marshal(face)
	if err != nil {
		t.Fatal(err)
	}
	send := func(id uint16, image []byte, final byte) {
		t.Helper()
		total := (len(image) + maxChunkDataLen - 1) / maxChunkDataLen
		for i := range total {
			payload := binary.LittleEndian.AppendUint16(nil, id)
			payload = append(payload, chunkKindFace)
			payload = binary.LittleEndian.AppendUint16(payload, uint16(i))
			payload = binary.LittleEndian.AppendUint16(payload, uint16(total))
			payload = binary.LittleEndian.AppendUint32(payload, crc32.ChecksumIEEE(image))
			payload = append(payload, image[i*maxChunkDataLen:min(len(image), (i+1)*maxChunkDataLen)]...)
			r := dispatchControl(bridge, controlFrame{kind: msgChunk, seq: uint16(i), payload: payload})
			want := byte(msgChunkAck)
			if i+1 == total {
				want = final
			}
			if r.kind != want {
				t.Fatalf("chunk %d got 0x%x, want 0x%x", i, r.kind, want)
			}
			if want == msgChunkAck && !bytes.Equal(r.payload, encodeChunkAck(id, uint16(i+1), i+1 == total)) {
				t.Fatalf("wrong acknowledgement %x", r.payload)
			}
		}
	}
	send(11, image, msgChunkAck)
	if loaded := newWatchUIShell(rt).face; loaded == nil || loaded.Name != face.Name {
		t.Fatal("new UI did not load the saved face")
	}
	bad := bytes.Replace(image, []byte(`"angle":25`), []byte(`"angle":2147483648`), 1)
	send(12, bad, msgNack)
	if rt.ui.face == nil || rt.ui.face.Layers[0].Angle != 25 {
		t.Fatal("invalid transfer altered active face")
	}
	for _, size := range []int{408, 456} {
		c := newCanvas(size, size)
		renderWatchFace(c, rt.ui.face, faceData{now: time.Date(2026, 12, 8, 10, 8, 0, 0, time.UTC), battery: 84})
		if c.PixelAt(size/2, size/2) != faceRGB(0xFF6238) || c.PixelAt(0, 0) != colorBlack {
			t.Fatalf("face failed center/circular clip at %d", size)
		}
	}
	if err := rt.ui.resetWatchFace(); err != nil {
		t.Fatal(err)
	}
	if newWatchUIShell(rt).face != nil {
		t.Fatal("reset did not return to built-in face")
	}
	dir, _ := store.StateDir()
	if err := os.WriteFile(filepath.Join(dir, watchFaceFile), bytes.Repeat([]byte("["), maxFaceBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if newWatchUIShell(rt).face != nil {
		t.Fatal("oversized file did not fall back")
	}
}

func TestWatchFaceAODLowOPRBurnInShiftAndRollback(t *testing.T) {
	store := newStateStore(t.TempDir(), "", nil)
	rt := &osRuntime{store: store, display: newDisplayManager("/nonexistent/fb", nil)}
	rt.ui = newWatchUIShell(rt)

	face1 := WatchFace{
		Version: 1, Name: "First", Background: 0x101820, Accent: 0xFF6238, Effect: "halo",
		Layers: []faceLayer{
			{Kind: "circle", X: 500, Y: 500, Size: 800, Color: 0x444444, Style: "glow"},
			{Kind: "time", X: 500, Y: 480, Size: 520, Color: 0xFFFFFF, Style: "glow"},
			{Kind: "battery", X: 500, Y: 700, Size: 180, Color: 0xFF6238, Style: "shadow"},
		},
	}
	face2 := face1
	face2.Name = "Second"

	raw1, _ := json.Marshal(face1)
	raw2, _ := json.Marshal(face2)
	if err := rt.ui.installWatchFace(raw1); err != nil {
		t.Fatal(err)
	}
	if err := rt.ui.installWatchFace(raw2); err != nil {
		t.Fatal(err)
	}
	if rt.ui.face == nil || rt.ui.face.Name != "Second" {
		t.Fatalf("expected Second face active, got %+v", rt.ui.face)
	}

	// Compare Active vs AOD lit-pixel count (OPR): AOD must omit background/halo/circle and stay < 15% OPR.
	t0 := time.Date(2026, 12, 9, 10, 8, 0, 0, time.UTC)
	cActive := newCanvas(456, 456)
	cAOD0 := newCanvas(456, 456)
	cAOD1 := newCanvas(456, 456)
	renderWatchFace(cActive, rt.ui.face, faceData{now: t0, battery: 82})
	renderWatchFaceAOD(cAOD0, rt.ui.face, faceData{now: t0, battery: 82})
	renderWatchFaceAOD(cAOD1, rt.ui.face, faceData{now: t0.Add(time.Minute), battery: 82})

	activeLit, _ := countLitPixels(cActive, 0, 0, 456, 456)
	aodLit, _ := countLitPixels(cAOD0, 0, 0, 456, 456)
	totalPixels := 456 * 456
	if aodLit == 0 || aodLit*100/totalPixels >= 15 {
		t.Fatalf("expected low-OPR AOD (<15%% lit), got aodLit=%d (%.1f%%)", aodLit, float64(aodLit)*100/float64(totalPixels))
	}
	if aodLit >= activeLit/2 {
		t.Fatalf("expected AOD lit area (%d) significantly smaller than active face (%d)", aodLit, activeLit)
	}
	// Minute-by-minute burn-in shift must move the rendered pixels.
	if bytes.Equal(cAOD0.Pixels, cAOD1.Pixels) {
		t.Fatal("expected AOD burn-in pixel shift across consecutive minutes")
	}

	// Rollback restores "First" cleanly.
	if err := rt.ui.rollbackWatchFace(); err != nil {
		t.Fatal(err)
	}
	if rt.ui.face == nil || rt.ui.face.Name != "First" {
		t.Fatalf("expected rollback to restore First face, got %+v", rt.ui.face)
	}

	// Built-in AOD home screen also shifts cleanly with low OPR.
	cHomeAOD := newCanvas(456, 456)
	renderHomeScreenAOD(cHomeAOD, 228, 228, t0, PowerSnapshot{State: PowerDim, Battery: BatteryInfo{Present: true, Capacity: 85}})
	homeAODLit, _ := countLitPixels(cHomeAOD, 0, 0, 456, 456)
	if homeAODLit == 0 || homeAODLit*100/totalPixels >= 15 {
		t.Fatalf("expected low-OPR built-in AOD, got %d lit pixels", homeAODLit)
	}
}
