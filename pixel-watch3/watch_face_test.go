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
