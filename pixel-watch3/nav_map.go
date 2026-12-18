//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// The small map under the directions. The phone's Roadstr app knows the route
// and the streets around it; SpellboundFit carries them here as lines in whole
// metres (docs/NAV_MAP.md), and only while this screen shows them. The watch
// never learns where on Earth it is: the anchor of a scene stays on the phone.

const (
	// Watch to phone: whether the map is on screen (u8), then the scene the
	// watch holds (u8 1 = it has one, u16 id).
	msgNavMapWant = 0x32
	// Phone to watch: the position in a scene and what is left of the trip.
	msgNavMapPos = 0x33

	chunkKindNavMap = 0x26
	maxNavMapBytes  = 8 * 1024

	navMapAskEvery = 10 * time.Second // the phone stops by itself when the asking stops
	navMapStale    = 20 * time.Second // an older position is not shown as if it were true
	navMapLitFor   = 12 * time.Second // how long a look at the map keeps the screen on
)

// Kinds of line, in the order they matter. They are drawn last to first.
const (
	navLineRoute = iota
	navLineMajor
	navLineStreet
	navLinePath
	navLineKinds
)

type navPoint struct{ x, y int16 } // metres east and north of the scene's centre

// navScene is a decoded map. It never changes once made.
type navScene struct {
	id    uint16
	view  int // metres across the screen
	roads bool
	lines [navLineKinds][][]navPoint
}

type navPosition struct {
	scene     uint16
	at        navPoint
	heading   uint16 // degrees clockwise from north
	leftM     uint32
	leftMin   uint16
	maneuverM uint16
}

// navMapView is what a frame draws.
type navMapView struct {
	scene *navScene
	pos   navPosition
}

func decodeNavScene(raw []byte) (*navScene, error) {
	if len(raw) < 6 || len(raw) > maxNavMapBytes || raw[0] != 1 {
		return nil, errors.New("unknown map scene")
	}
	s := &navScene{id: binary.LittleEndian.Uint16(raw[1:]), view: int(binary.LittleEndian.Uint16(raw[3:])), roads: raw[5]&1 != 0}
	if s.view < 50 || s.view > 4000 {
		return nil, errors.New("map scale out of range")
	}
	for off := 6; off < len(raw); {
		if len(raw)-off < 6 {
			return nil, errors.New("truncated map line")
		}
		kind, n := raw[off], int(raw[off+1])
		if n < 2 || len(raw)-off < 6+2*(n-1) {
			return nil, errors.New("truncated map line")
		}
		x, y := int(int16(binary.LittleEndian.Uint16(raw[off+2:]))), int(int16(binary.LittleEndian.Uint16(raw[off+4:])))
		off += 6
		pts := make([]navPoint, 1, n)
		pts[0] = navPoint{int16(x), int16(y)}
		for ; len(pts) < n; off += 2 {
			x, y = x+int(int8(raw[off])), y+int(int8(raw[off+1]))
			if x != int(int16(x)) || y != int(int16(y)) {
				return nil, errors.New("map line out of range")
			}
			pts = append(pts, navPoint{int16(x), int16(y)})
		}
		if kind < navLineKinds { // a kind from a newer phone is skipped
			s.lines[kind] = append(s.lines[kind], pts)
		}
	}
	return s, nil
}

func decodeNavPosition(p []byte) (navPosition, error) {
	if len(p) != 16 {
		return navPosition{}, errors.New("map position must be 16 bytes")
	}
	le := binary.LittleEndian
	return navPosition{
		scene: le.Uint16(p), at: navPoint{int16(le.Uint16(p[2:])), int16(le.Uint16(p[4:]))},
		heading: le.Uint16(p[6:]) % 360, leftM: le.Uint32(p[8:]), leftMin: le.Uint16(p[12:]), maneuverM: le.Uint16(p[14:]),
	}, nil
}

func encodeNavMapWant(on bool, scene *navScene) []byte {
	out := make([]byte, 4)
	if on {
		out[0] = 1
	}
	if scene != nil {
		out[1] = 1
		binary.LittleEndian.PutUint16(out[2:], scene.id)
	}
	return out
}

// navMapState is the UI's side of the map; its fields belong to the UI lock.
type navMapState struct {
	scene   *navScene
	next    *navScene // arrived, and shown from its first position on
	pos     navPosition
	posAt   uiTime
	havePos bool
	on      bool   // the phone was told that the map is on screen
	since   uiTime // when it came on
	asked   uiTime
}

// navMapLocked is the map to draw now, or nil: no map, or a position too old.
func (u *WatchUIShell) navMapLocked() *navMapView {
	n := &u.navMap
	if n.scene == nil || !n.havePos || n.pos.scene != n.scene.id || u.clk()-n.posAt > navMapStale {
		return nil
	}
	return &navMapView{scene: n.scene, pos: n.pos}
}

// syncNavMapLocked tells the phone when the map comes on screen and when it
// leaves, and repeats the first while it stays.
func (u *WatchUIShell) syncNavMapLocked() {
	n, now := &u.navMap, u.clk()
	want := !u.appDark && u.nav.Active && u.topRouteLocked() == routeApps+"road" && u.navS.sheet == sheetNone
	if want && !n.on {
		n.since = now
	} else if want == n.on && (!want || now-n.asked < navMapAskEvery) {
		return
	}
	n.on, n.asked = want, now
	held := n.scene
	if n.next != nil {
		held = n.next
	}
	send, payload := phoneSender(u.rt), encodeNavMapWant(want, held)
	if send != nil {
		go func() { _ = send(msgNavMapWant, payload) }() // without a phone there is no map, and nothing to say
	}
}

// navMapLitLocked keeps the screen on for one look at the map.
func (u *WatchUIShell) navMapLitLocked() bool {
	n := &u.navMap
	return n.on && u.clk()-n.since < navMapLitFor && u.navMapLocked() != nil
}

// watchNavMapSink is a device that draws the phone's map.
type watchNavMapSink interface {
	navMapPosition(pos navPosition) error
}

func (b *osWatchBridge) navMapPosition(pos navPosition) error {
	if b.rt == nil || b.rt.ui == nil {
		return errors.New("map screen unavailable")
	}
	b.rt.touchLink()
	u := b.rt.ui
	u.mu.Lock()
	n := &u.navMap
	if n.next != nil && n.next.id == pos.scene {
		n.scene, n.next = n.next, nil
	}
	known := n.scene != nil && n.scene.id == pos.scene
	if known {
		changed := !n.havePos || n.pos != pos
		n.pos, n.posAt, n.havePos = pos, u.clk(), true
		if changed && n.on {
			u.dirty = true
		}
	}
	redraw := u.dirty && n.on
	u.mu.Unlock()
	if !known {
		return errors.New("position in an unknown scene") // the phone sends the scene again
	}
	if redraw {
		_ = u.Render()
	}
	return nil
}

func (u *WatchUIShell) setNavScene(raw []byte) error {
	s, err := decodeNavScene(raw)
	if err != nil {
		return err
	}
	u.mu.Lock()
	u.navMap.next = s // until its position comes the old map stays
	u.mu.Unlock()
	return nil
}

// ---- drawing ------------------------------------------------------------------

// navDistance is a distance as a traveller reads it.
func navDistance(m uint32) string {
	switch {
	case m >= 10_000:
		return fmt.Sprintf("%d km", (m+500)/1000)
	case m >= 1000:
		return fmt.Sprintf("%.1f km", float64(m)/1000)
	case m >= 100:
		return fmt.Sprintf("%d m", m/10*10)
	}
	return fmt.Sprintf("%d m", m)
}

// drawNavMap draws the map turned so that the way ahead is up, with the wearer
// below the centre: what is ahead matters more than what is behind.
func (dc *drawCtx) drawNavMap(v *navMapView) {
	m, th := dc.m, dc.th
	cx, cy := float64(m.W)/2, float64(m.H)*0.62
	scale := float64(m.W) / float64(v.scene.view)
	sin, cos := math.Sincos(float64(v.pos.heading) * math.Pi / 180)
	project := func(p navPoint) (float64, float64) {
		e, n := float64(p.x)-float64(v.pos.at.x), float64(p.y)-float64(v.pos.at.y)
		return cx + (e*cos-n*sin)*scale, cy - (e*sin+n*cos)*scale
	}
	contrast := 0.0
	if th.HighContrast {
		contrast = 0.2
	}
	grey := func(t float64) RGB { return mixRGB(th.Background, th.TextPrimary, t+contrast) }
	styles := [navLineKinds]struct {
		width float64
		col   RGB
	}{{9, th.Accent}, {6, grey(0.42)}, {3.5, grey(0.27)}, {1.8, grey(0.2)}}
	thin := math.Max(0.6, math.Min(1.1, 500/float64(v.scene.view)))
	for kind := navLineKinds - 1; kind >= 0; kind-- {
		w := styles[kind].width * m.S
		if kind != navLineRoute {
			w = math.Max(1.2, w*thin)
		}
		for _, line := range v.scene.lines[kind] {
			x0, y0 := project(line[0])
			for _, p := range line[1:] {
				x1, y1 := project(p)
				dc.navSegment(x0, y0, x1, y1, w, styles[kind].col)
				x0, y0 = x1, y1
			}
		}
	}
	dc.p.FillCircle(cx, cy, 19*m.S, th.Background, 255)
	dc.p.FillCircle(cx, cy, 16*m.S, th.TextPrimary, 255)
	s := m.dp(24)
	dc.p.Icon(IconNavigation, Rect{int(cx) - s/2, int(cy) - s/2 - m.dp(1), s, s}, th.Background, 255, true)
}

// navSegment draws a segment in short pieces: Line visits every pixel of the
// box around it, which for one long diagonal is the whole screen.
func (dc *drawCtx) navSegment(x0, y0, x1, y1, w float64, col RGB) {
	if math.Max(x0, x1) < -w || math.Max(y0, y1) < -w || math.Min(x0, x1) > float64(dc.m.W)+w || math.Min(y0, y1) > float64(dc.m.H)+w {
		return
	}
	n := math.Ceil(math.Min(math.Abs(x1-x0), math.Abs(y1-y0)) / 24)
	if n < 1 {
		n = 1
	}
	for i := 0.0; i < n; i++ {
		a, b := i/n, (i+1)/n
		dc.p.Line(x0+(x1-x0)*a, y0+(y1-y0)*a, x0+(x1-x0)*b, y0+(y1-y0)*b, w, col, 255)
	}
}

// drawManeuver draws the turn itself: the way in from below and the way out.
func (dc *drawCtx) drawManeuver(maneuver string, exit uint8, box Rect, col RGB) {
	p, size := dc.p, float64(box.W)
	at := func(x, y float64) (float64, float64) { return float64(box.X) + x*size, float64(box.Y) + y*size }
	w := size * 0.12
	line := func(ax, ay, bx, by float64) {
		x0, y0 := at(ax, ay)
		x1, y1 := at(bx, by)
		p.Line(x0, y0, x1, y1, w, col, 255)
	}
	arrow := func(x, y, degrees, length float64) {
		dx, dy := math.Sincos(degrees * math.Pi / 180)
		ex, ey := x+dx*length, y-dy*length
		line(x, y, ex, ey)
		for _, side := range []float64{-140, 140} {
			hx, hy := math.Sincos((degrees + side) * math.Pi / 180)
			line(ex, ey, ex+hx*0.24, ey-hy*0.24)
		}
	}
	switch strings.ToLower(maneuver) {
	case "arrive":
		p.Icon(IconMapPin, box, col, 255, true)
	case "roundabout":
		x, y := at(0.5, 0.4)
		if exit > 0 && exit < 10 { // the exit's number says more than an arrow
			p.StrokeRing(x, y, size*0.4, size*0.09, 0, 1, col, 255, false)
			line(0.5, 0.84, 0.5, 0.98)
			ts := tsSmall
			r := Rect{box.X, int(y) - dc.m.LineHeight(ts)/2, box.W, dc.m.LineHeight(ts)}
			p.TextAligned(dc.m, r, fmt.Sprint(exit), ts, dc.th.TextPrimary, AlignCenter)
		} else {
			p.StrokeRing(x, y, size*0.26, w, 0, 1, col, 255, false)
			line(0.5, 0.66, 0.5, 0.94)
			arrow(0.7, 0.24, 45, 0.2)
		}
	case "uturn":
		line(0.7, 0.92, 0.7, 0.4)
		x, y := at(0.5, 0.4)
		p.StrokeRing(x, y, size*0.2+w/2, w, 0, 0.25, col, 255, false)
		p.StrokeRing(x, y, size*0.2+w/2, w, 0.75, 1, col, 255, false)
		arrow(0.3, 0.4, 180, 0.34)
	default:
		turn := map[string]float64{"slight-left": -45, "left": -90, "sharp-left": -135, "slight-right": 45, "right": 90, "sharp-right": 135}[strings.ToLower(maneuver)]
		x := 0.5 - turn/90*0.12 // room for the way out
		x = math.Max(0.36, math.Min(0.64, x))
		line(x, 0.92, x, 0.5)
		arrow(x, 0.5, turn, 0.42)
	}
}

// navMapScene is the map with the directions over it.
func (c *sceneCtx) navMapScene(v *navMapView) *uiScene {
	m, th, nav := c.m, c.th, c.d.nav
	sc := &uiScene{id: "app/road", opaque: true}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.drawNavMap(v)
		dc.p.FillRoundRect(Rect{0, 0, m.W, c.dp(126)}, 0, th.Background, 225)
		dist := navDistance(uint32(v.pos.maneuverM))
		icon, gap := c.dp(54), c.dp(12)
		x := (m.W - icon - gap - dc.m.TextWidth(tsTitle, dist)) / 2
		dc.drawManeuver(nav.Maneuver, nav.RoundaboutExit, Rect{x, c.dp(26), icon, icon}, th.Accent)
		dc.p.TextAligned(dc.m, Rect{x + icon + gap, c.dp(30), m.W, c.dp(48)}, dist, tsTitle, th.TextPrimary, AlignLeft)
		r := m.FitRect(c.dp(84), c.dp(32), c.dp(22))
		dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsBody, nonEmpty(nav.Street, maneuverText(dc.lang, nav.Maneuver)), r.W), tsBody, th.TextPrimary, AlignCenter)

		left := navDistance(v.pos.leftM)
		if v.pos.leftMin > 0 {
			left += fmt.Sprintf(" · %d min", v.pos.leftMin)
		}
		if v.scene.roads {
			left += " · © OSM"
		}
		w := dc.m.TextWidth(tsSmall, left) + c.dp(24)
		r = Rect{(m.W - w) / 2, m.H - c.dp(112), w, c.dp(28)}
		dc.p.FillRoundRect(r, r.H/2, th.Background, 225)
		dc.p.TextAligned(dc.m, r, left, tsSmall, th.TextSecondary, AlignCenter)
	}
	sc.items = append(sc.items, c.backPill(func() { c.u.backAction() }))
	return sc
}
