//go:build linux

package main

import (
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"math"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The same bytes are in Roadstr's own test (WatchMapCodecTest.kt).
func TestNavMapPublishedExample(t *testing.T) {
	s, err := decodeNavScene(unhex(t, "0102012c0101"+"00030000ecff00785000"+"0203ceff6400"+"41004100"))
	if err != nil {
		t.Fatal(err)
	}
	if s.id != 0x0102 || s.view != 300 || !s.roads {
		t.Fatalf("header: %+v", s)
	}
	if want := [][]navPoint{{{0, -20}, {0, 100}, {80, 100}}}; !reflect.DeepEqual(s.lines[navLineRoute], want) {
		t.Fatalf("route %v", s.lines[navLineRoute])
	}
	if want := [][]navPoint{{{-50, 100}, {15, 100}, {80, 100}}}; !reflect.DeepEqual(s.lines[navLineStreet], want) {
		t.Fatalf("street %v", s.lines[navLineStreet])
	}
	p, err := decodeNavPosition(unhex(t, "02010300f9ff0e01701101000200"+"6400"))
	if err != nil || p != (navPosition{scene: 0x0102, at: navPoint{3, -7}, heading: 270, leftM: 70000, leftMin: 2, maneuverM: 100}) {
		t.Fatalf("position %+v %v", p, err)
	}
}

func TestNavMapRefusesDamagedScenes(t *testing.T) {
	good := unhex(t, "0102012c0101"+"00030000ecff00785000")
	for n := 1; n < len(good); n++ {
		if n == 6 {
			continue // a scene without lines is empty, not damaged
		}
		if _, err := decodeNavScene(good[:n]); err == nil {
			t.Errorf("accepted the first %d bytes", n)
		}
	}
	for name, raw := range map[string]string{
		"version": "0202012c0101", "scale": "010201000001", "one point": "0102012c0101" + "000100000000",
		"overflow": "0102012c0101" + "0002ff7f0000" + "7f00",
	} {
		if _, err := decodeNavScene(unhex(t, raw)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := decodeNavScene(make([]byte, maxNavMapBytes+1)); err == nil {
		t.Error("oversized scene accepted")
	}
	if s, err := decodeNavScene(unhex(t, "0102012c0101"+"0902000000000101")); err != nil || len(s.lines[navLineRoute]) != 0 {
		t.Errorf("a new kind of line should be skipped: %v", err)
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		raw := make([]byte, rng.Intn(60))
		rng.Read(raw)
		if len(raw) > 4 {
			raw[0], raw[4] = 1, raw[4]%8
		}
		_, _ = decodeNavScene(raw) // must not panic
	}
}

// navLineBytes writes a line as the phone does; steps stay within one byte.
func navLineBytes(kind byte, pts ...navPoint) []byte {
	out := []byte{kind, byte(len(pts))}
	out = binary.LittleEndian.AppendUint16(out, uint16(pts[0].x))
	out = binary.LittleEndian.AppendUint16(out, uint16(pts[0].y))
	for i, p := range pts[1:] {
		out = append(out, byte(p.x-pts[i].x), byte(p.y-pts[i].y))
	}
	return out
}

// navTestScene is a made-up town: a bent grid, an avenue, a park path.
func navTestScene(id uint16, view int) []byte {
	out := []byte{1, byte(id), byte(id >> 8), byte(view), byte(view >> 8), 1}
	k := float64(view) / 320
	at := func(x, y float64) navPoint {
		return navPoint{int16(k * (x + 12*math.Sin(y/70))), int16(k * (y + 9*math.Sin(x/90)))}
	}
	run := func(kind byte, x0, y0, x1, y1 float64) {
		n := 2 + int(math.Hypot(x1-x0, y1-y0)*k/60)
		pts := make([]navPoint, 0, n+1)
		for i := 0; i <= n; i++ {
			f := float64(i) / float64(n)
			pts = append(pts, at(x0+(x1-x0)*f, y0+(y1-y0)*f))
		}
		out = append(out, navLineBytes(kind, pts...)...)
	}
	route := []navPoint{}
	corners := [][2]float64{{0, -60}, {0, 100}, {75, 100}, {75, 240}}
	for i, p := range corners[1:] {
		for f := 0.0; f < 1; f += 0.2 { // a step must stay within 127 m
			route = append(route, at(corners[i][0]+(p[0]-corners[i][0])*f, corners[i][1]+(p[1]-corners[i][1])*f))
		}
	}
	out = append(out, navLineBytes(navLineRoute, route...)...)
	run(navLineMajor, -300, 160, 300, 210)
	run(navLineMajor, -120, -300, -150, 300)
	for x := -300.0; x <= 300; x += 75 {
		run(navLineStreet, x, -300, x, 300)
	}
	for y := -300.0; y <= 300; y += 100 {
		run(navLineStreet, -300, y, 300, y)
	}
	for x := -280.0; x <= 280; x += 70 {
		run(navLinePath, x, -300, x+60, 300)
	}
	return out
}

func navPosBytes(scene uint16, x, y int16, heading uint16, left uint32, minutes, turn uint16) []byte {
	out := binary.LittleEndian.AppendUint16(nil, scene)
	for _, v := range []uint16{uint16(x), uint16(y), heading, uint16(left), uint16(left >> 16), minutes, turn} {
		out = binary.LittleEndian.AppendUint16(out, v)
	}
	return out
}

// navMapSend delivers a scene as the phone does, in chunks.
func navMapSend(t *testing.T, b *osWatchBridge, transfer uint16, raw []byte) {
	t.Helper()
	total := (len(raw) + maxChunkDataLen - 1) / maxChunkDataLen
	for i := 0; i < total; i++ {
		p := binary.LittleEndian.AppendUint16(nil, transfer)
		p = append(p, chunkKindNavMap)
		p = binary.LittleEndian.AppendUint16(p, uint16(i))
		p = binary.LittleEndian.AppendUint16(p, uint16(total))
		p = binary.LittleEndian.AppendUint32(p, crc32.ChecksumIEEE(raw))
		p = append(p, raw[i*maxChunkDataLen:min(len(raw), (i+1)*maxChunkDataLen)]...)
		if r := dispatchControl(b, controlFrame{kind: msgChunk, payload: p}); r.kind != msgChunkAck {
			t.Fatalf("chunk %d of %d refused", i, total)
		}
	}
}

func TestNavMapFromPhoneToScreen(t *testing.T) {
	fx := newUIFixture(t, 456)
	wants := make(chan []byte, 8)
	old := phoneSender
	phoneSender = func(*osRuntime) func(uint8, []byte) error {
		return func(kind uint8, p []byte) error {
			if kind == msgNavMapWant {
				wants <- p
			}
			return nil
		}
	}
	defer func() { phoneSender = old }()
	want := func(on, held byte, id uint16) {
		t.Helper()
		select {
		case p := <-wants:
			if p[0] != on || p[1] != held || binary.LittleEndian.Uint16(p[2:]) != id {
				t.Fatalf("asked % x, want on=%d held=%d id=%d", p, on, held, id)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the phone was not told")
		}
	}
	track := func() {
		fx.ui.mu.Lock()
		fx.ui.trackRouteLocked()
		fx.ui.mu.Unlock()
	}
	shown := func() *navMapView {
		fx.ui.mu.Lock()
		defer fx.ui.mu.Unlock()
		return fx.ui.navMapLocked()
	}
	b := &osWatchBridge{rt: fx.rt}

	fx.open("road")
	track()
	if len(wants) != 0 {
		t.Fatal("asked for a map with no navigation")
	}
	fx.ui.SetNav(NavBanner{Active: true, Maneuver: "right", DistanceM: 150, Street: "Via Roma"})
	track()
	want(1, 0, 0)
	if r := dispatchControl(b, controlFrame{kind: msgNavMapPos, payload: navPosBytes(7, 0, 0, 0, 900, 3, 100)}); r.kind == msgAck {
		t.Fatal("a position in a scene the watch does not have must be refused")
	}
	navMapSend(t, b, 1, navTestScene(7, 320))
	if shown() != nil {
		t.Fatal("a map without a position")
	}
	if r := dispatchControl(b, controlFrame{kind: msgNavMapPos, payload: navPosBytes(7, 3, 4, 10, 900, 3, 100)}); r.kind != msgAck {
		t.Fatal("position refused")
	}
	if v := shown(); v == nil || v.scene.id != 7 || v.pos.at != (navPoint{3, 4}) {
		t.Fatalf("shown %+v", v)
	}

	// The next scene takes over only with its first position: no gap between.
	navMapSend(t, b, 2, navTestScene(8, 320))
	if v := shown(); v == nil || v.scene.id != 7 {
		t.Fatal("the old map should stay until the new one can be drawn")
	}
	dispatchControl(b, controlFrame{kind: msgNavMapPos, payload: navPosBytes(8, 0, 0, 10, 880, 3, 80)})
	if v := shown(); v == nil || v.scene.id != 8 {
		t.Fatal("the new map is not shown")
	}

	fx.button("crown", false) // Home: the phone can rest
	track()
	want(0, 1, 8)
	fx.open("road")
	track()
	want(1, 1, 8)
	fx.ui.mu.Lock()
	fx.ui.screenWentOffLocked()
	fx.ui.mu.Unlock()
	want(0, 1, 8)

	fx.ui.mu.Lock()
	fx.ui.navMap.posAt = fx.ui.clk() - navMapStale - time.Second
	fx.ui.mu.Unlock()
	if shown() != nil {
		t.Fatal("an old position is shown as if it were true")
	}
}

func TestNavDistance(t *testing.T) {
	for m, want := range map[uint32]string{0: "0 m", 47: "47 m", 158: "150 m", 999: "990 m", 1240: "1.2 km", 23600: "24 km"} {
		if got := navDistance(m); got != want {
			t.Errorf("%d: %q, want %q", m, got, want)
		}
	}
}

func BenchmarkNavMap(b *testing.B) {
	scene, err := decodeNavScene(navTestScene(1, 320))
	if err != nil {
		b.Fatal(err)
	}
	m := newMetrics(456, 456, 1)
	th := buildTheme(ThemeConfig{})
	dc := &drawCtx{p: newPainter(newCanvas(456, 456)), m: m, th: th}
	for i := 0; i < b.N; i++ {
		dc.drawNavMap(&navMapView{scene: scene, pos: navPosition{heading: uint16(i % 360)}})
	}
}
