//go:build linux

package main

import (
	"math"
	"sync"
)

// Native icon set. Each icon is a short list of vector primitives on a 24×24
// grid (stroke 2, round caps, drawn for this project in the spirit of the
// Lucide/Feather line style) rasterised once per pixel size into a coverage
// mask and cached; nothing is parsed or rasterised per frame after the first
// use. Colour, selected (heavier stroke) and disabled (lower opacity) variants
// are applied at draw time, so the same mask serves every theme.

// IconID names an icon.
type IconID uint8

const (
	IconNone IconID = iota
	IconSettings
	IconBluetooth
	IconCompanion
	IconBattery
	IconCharging
	IconBatterySaver
	IconBrightness
	IconAutoBrightness
	IconAlwaysOn
	IconWristRaise
	IconDND
	IconNotifications
	IconVibration
	IconSound
	IconVolume
	IconFlashlight
	IconSleep
	IconTouchLock
	IconHeartRate
	IconSteps
	IconWorkout
	IconGPS
	IconNavigation
	IconMusic
	IconPodcasts
	IconAudiobooks
	IconClock
	IconAlarms
	IconTimer
	IconStopwatch
	IconWatchFaces
	IconAccessibility
	IconStorage
	IconPrivacy
	IconUpdates
	IconDeviceInfo
	IconPower
	IconRestart
	IconCheck
	IconClose
	IconChevronLeft
	IconChevronRight
	IconChevronDown
	IconChevronUp
	IconPlus
	IconMinus
	IconPlay
	IconPause
	IconPrev
	IconNext
	IconSkipBack
	IconSkipFwd
	IconZap
	IconFindPhone
	IconLanguage
	IconTextSize
	IconPalette
	IconMapPin
	IconTrash
	IconWarning
	IconHeart
	IconComment
	IconLock
	IconCall
	IconMic
	IconMicOff
	IconHangUp
	IconApps
	IconReply
	IconMarkRead
	IconArchive
	IconMute
	IconOpen
	IconShare
	IconCopy
	IconThumbUp
	IconNFC
	iconCount
)

type iprim struct {
	kind byte // 'l' line, 'c' ring, 'a' arc, 'd' disc, 'r' round-rect, 'f' filled polygon
	v    [6]float64
	pts  []float64
}

func ln(x0, y0, x1, y1 float64) iprim { return iprim{kind: 'l', v: [6]float64{x0, y0, x1, y1}} }
func ci(cx, cy, r float64) iprim      { return iprim{kind: 'c', v: [6]float64{cx, cy, r}} }
func di(cx, cy, r float64) iprim      { return iprim{kind: 'd', v: [6]float64{cx, cy, r}} }
func rr(x, y, w, h, r float64) iprim  { return iprim{kind: 'r', v: [6]float64{x, y, w, h, r}} }

// ar is an arc of a circle from angle a0 to a1 in degrees, clockwise from 12 o'clock.
func ar(cx, cy, r, a0, a1 float64) iprim { return iprim{kind: 'a', v: [6]float64{cx, cy, r, a0, a1}} }

// path is a polyline through pts (x,y pairs), drawn as connected lines.
func path(pts ...float64) []iprim {
	var out []iprim
	for i := 0; i+3 < len(pts); i += 2 {
		out = append(out, ln(pts[i], pts[i+1], pts[i+2], pts[i+3]))
	}
	return out
}

func fp(pts ...float64) iprim { return iprim{kind: 'f', pts: pts} }

func join(parts ...any) []iprim {
	var out []iprim
	for _, p := range parts {
		switch v := p.(type) {
		case iprim:
			out = append(out, v)
		case []iprim:
			out = append(out, v...)
		}
	}
	return out
}

// rays returns n short radial lines around (cx, cy) between radii r0 and r1.
func rays(cx, cy, r0, r1 float64, n int, off float64) []iprim {
	var out []iprim
	for i := 0; i < n; i++ {
		a := (off + 360*float64(i)/float64(n)) * math.Pi / 180
		s, c := math.Sin(a), -math.Cos(a)
		out = append(out, ln(cx+r0*s, cy+r0*c, cx+r1*s, cy+r1*c))
	}
	return out
}

// heartPoints samples the classic parametric heart into a polygon.
// heartPoints is the outline of the heart in n points, on the 24-unit icon grid.
func heartPoints(n int) []float64 {
	var pts []float64
	for i := 0; i < n; i++ {
		t := 2 * math.Pi * float64(i) / float64(n)
		x := 16 * math.Pow(math.Sin(t), 3)
		y := 13*math.Cos(t) - 5*math.Cos(2*t) - 2*math.Cos(3*t) - math.Cos(4*t)
		pts = append(pts, 12+x*0.6, 11.2-y*0.6)
	}
	return pts
}

var iconDefs = map[IconID][]iprim{
	IconCall: join(fp(4, 6.5, 6.8, 3.5, 10, 5.2, 9.2, 8.8, 10.4, 11.6, 13.2, 14.8, 16.8, 14.2, 18.8, 17, 16.5, 20.4, 12, 19.5, 7, 15.5, 4, 10.5)),
	// A capsule microphone on its stand.
	IconMic:    join(rr(9, 2.5, 6, 11, 3), ar(12, 10.5, 6, 90, 270), ln(12, 16.5, 12, 21), ln(8.5, 21, 15.5, 21)),
	IconMicOff: join(rr(9, 2.5, 6, 11, 3), ar(12, 10.5, 6, 90, 270), ln(12, 16.5, 12, 21), ln(8.5, 21, 15.5, 21), ln(4, 3, 20, 21)),
	// The handset turned down: hang up.
	IconHangUp:         join(fp(2.5, 13.5, 5, 10, 12, 8.6, 19, 10, 21.5, 13.5, 19.5, 16.2, 16, 14.6, 16, 12.4, 12, 11.9, 8, 12.4, 8, 14.6, 4.5, 16.2)),
	IconApps:           join(rr(4, 4, 6.6, 6.6, 1.8), rr(13.4, 4, 6.6, 6.6, 1.8), rr(4, 13.4, 6.6, 6.6, 1.8), ln(16.7, 13.6, 16.7, 19.8), ln(13.6, 16.7, 19.8, 16.7)),
	IconSettings:       join(ci(12, 12, 3), ci(12, 12, 7.2), rays(12, 12, 8.6, 10.6, 8, 0)),
	IconBluetooth:      join(path(6.5, 7.5, 17.5, 16.5, 12, 21.5, 12, 2.5, 17.5, 7.5, 6.5, 16.5)),
	IconCompanion:      join(rr(7, 2.5, 10, 19, 2.5), ln(10.5, 18, 13.5, 18)),
	IconBattery:        join(rr(2.5, 7, 17, 10, 2.2), ln(21.5, 10.5, 21.5, 13.5), ln(6, 10.5, 6, 13.5), ln(9.5, 10.5, 9.5, 13.5)),
	IconCharging:       join(fp(13.5, 2, 5, 13.2, 11, 13.2, 10, 22, 19, 10.2, 13, 10.2)),
	IconBatterySaver:   join(rr(2.5, 7, 17, 10, 2.2), ln(21.5, 10.5, 21.5, 13.5), ln(8, 12, 14, 12), ln(11, 9, 11, 15)),
	IconBrightness:     join(ci(12, 12, 4.2), rays(12, 12, 7.6, 10.4, 8, 0)),
	IconAutoBrightness: join(ci(10, 10, 3.2), rays(10, 10, 6.2, 8.4, 8, 0), path(14.5, 21.5, 17.7, 13.5, 20.9, 21.5), ln(15.6, 18.8, 19.8, 18.8)),
	IconAlwaysOn:       join(ci(12, 12, 9), di(12, 12, 2.6)),
	IconWristRaise:     join(rr(7, 7, 10, 10, 3), ln(9.5, 7, 10, 3), ln(14.5, 7, 14, 3), ln(9.5, 17, 10, 21), ln(14.5, 17, 14, 21), path(12, 12, 12, 9.5)),
	IconDND:            join(ci(12, 12, 9), ln(7.5, 12, 16.5, 12)),
	IconNotifications:  join(ar(12, 10, 6, -90, 90), ln(6, 10, 6, 15.5), ln(18, 10, 18, 15.5), ln(4, 17, 20, 17), ln(4, 17, 6, 15.5), ln(20, 17, 18, 15.5), ar(12, 19.5, 2, 90, 270)),
	IconVibration:      join(rr(8, 4.5, 8, 15, 2), ln(4.5, 8.5, 4.5, 15.5), ln(19.5, 8.5, 19.5, 15.5), ln(1.8, 10.5, 1.8, 13.5), ln(22.2, 10.5, 22.2, 13.5)),
	IconSound:          join(path(3.5, 9.5, 7.5, 9.5, 12, 5.5, 12, 18.5, 7.5, 14.5, 3.5, 14.5, 3.5, 9.5), ar(12, 12, 5, 55, 125), ar(12, 12, 8.6, 55, 125)),
	IconVolume:         join(path(3.5, 9.5, 7.5, 9.5, 12, 5.5, 12, 18.5, 7.5, 14.5, 3.5, 14.5, 3.5, 9.5), ar(12, 12, 5, 55, 125), ar(12, 12, 8.6, 55, 125)),
	IconFlashlight:     join(path(6.5, 2.5, 17.5, 2.5, 17.5, 6.5, 15.5, 9.5, 15.5, 19.5), path(6.5, 2.5, 6.5, 6.5, 8.5, 9.5, 8.5, 19.5), ln(8.5, 19.5, 15.5, 19.5), ln(6.5, 6.5, 17.5, 6.5), ln(12, 11.5, 12, 14.5)),
	IconSleep:          join(ar(12, 12, 9, 90, 360), ar(16.5, 7.5, 6.364, 135, 315)),
	IconTouchLock:      join(rr(5, 11, 14, 10, 2.4), ar(12, 11, 4.5, -90, 90), ln(7.5, 11, 7.5, 8.5), ln(16.5, 11, 16.5, 8.5), di(12, 16, 1.2)),
	IconHeartRate:      join(fp(heartPoints(48)...)),
	IconHeart:          join(fp(heartPoints(48)...)),
	IconSteps:          join(di(8, 14.5, 3.2), di(8, 8.4, 2.3), di(16, 17.8, 3.2), di(16, 11.6, 2.3)),
	IconWorkout:        join(ln(6.5, 12, 17.5, 12), ln(4.5, 8, 4.5, 16), ln(7.5, 6, 7.5, 18), ln(16.5, 6, 16.5, 18), ln(19.5, 8, 19.5, 16)),
	IconGPS:            join(ci(12, 12, 6.2), di(12, 12, 2.2), ln(12, 2, 12, 5), ln(12, 19, 12, 22), ln(2, 12, 5, 12), ln(19, 12, 22, 12)),
	IconNavigation:     join(fp(12, 2.5, 19.5, 20.5, 12, 16, 4.5, 20.5)),
	IconMusic:          join(di(7.5, 18, 3), di(17.5, 16, 3), ln(10.5, 18, 10.5, 6), ln(20.5, 16, 20.5, 4), ln(10.5, 6, 20.5, 4)),
	IconPodcasts:       join(rr(9, 2.5, 6, 11, 3), ar(12, 11, 6.8, 90, 270), ln(12, 17.8, 12, 21.5), ln(8.5, 21.5, 15.5, 21.5)),
	IconAudiobooks:     join(rr(4, 3, 16, 18, 2.2), ln(8.5, 3, 8.5, 21), ln(12, 8, 16, 8), ln(12, 11.5, 16, 11.5)),
	IconClock:          join(ci(12, 12, 9), path(12, 6.5, 12, 12, 15.5, 14)),
	IconAlarms:         join(ci(12, 13.2, 7.2), path(12, 9, 12, 13.2, 14.6, 14.8), ln(3.8, 7, 7, 3.6), ln(20.2, 7, 17, 3.6)),
	IconTimer:          join(path(6.5, 2.5, 17.5, 2.5), path(6.5, 21.5, 17.5, 21.5), path(7.5, 2.5, 7.5, 6.5, 12, 12, 7.5, 17.5, 7.5, 21.5), path(16.5, 2.5, 16.5, 6.5, 12, 12, 16.5, 17.5, 16.5, 21.5)),
	IconStopwatch:      join(ci(12, 13.5, 7.5), ln(10, 2.5, 14, 2.5), ln(12, 2.5, 12, 6), ln(12, 13.5, 15, 10.5)),
	IconWatchFaces:     join(rr(6.5, 6.5, 11, 11, 3.5), ln(9.5, 6.5, 10, 2.5), ln(14.5, 6.5, 14, 2.5), ln(9.5, 17.5, 10, 21.5), ln(14.5, 17.5, 14, 21.5), path(12, 9.8, 12, 12, 13.8, 13)),
	IconAccessibility:  join(ci(12, 12, 9.4), di(12, 7.6, 1.5), ln(7, 10.4, 17, 10.4), ln(12, 10.4, 12, 14.2), ln(12, 14.2, 9.4, 18.2), ln(12, 14.2, 14.6, 18.2)),
	IconStorage:        join(rr(3, 4.5, 18, 15, 2.5), ln(3, 14, 21, 14), di(17.2, 16.9, 1.1), ln(6.5, 16.9, 10, 16.9)),
	IconPrivacy:        join(path(12, 2.5, 19.5, 5.5, 19.5, 12), ln(19.5, 12, 12, 21.5), ln(12, 21.5, 4.5, 12), path(4.5, 12, 4.5, 5.5, 12, 2.5), path(8.8, 12, 11.2, 14.4, 15.6, 9.6)),
	IconUpdates:        join(ln(12, 3, 12, 15), path(7, 10, 12, 15, 17, 10), ln(4.5, 20, 19.5, 20)),
	IconDeviceInfo:     join(ci(12, 12, 9.4), ln(12, 11, 12, 17), di(12, 7.6, 1.3)),
	IconPower:          join(ar(12, 12.6, 8, 35, 325), ln(12, 3, 12, 11.5)),
	IconRestart:        join(ar(12, 12, 8, 25, 335), path(8.6, 4.8, 4.8, 8.2, 9.6, 9.8)),
	IconCheck:          join(path(4.5, 12.5, 9.8, 17.8, 19.5, 6.8)),
	IconClose:          join(ln(5.5, 5.5, 18.5, 18.5), ln(18.5, 5.5, 5.5, 18.5)),
	IconChevronLeft:    join(path(14.5, 4.5, 7, 12, 14.5, 19.5)),
	IconChevronRight:   join(path(9.5, 4.5, 17, 12, 9.5, 19.5)),
	IconChevronDown:    join(path(4.5, 9, 12, 16.5, 19.5, 9)),
	IconChevronUp:      join(path(4.5, 15, 12, 7.5, 19.5, 15)),
	IconPlus:           join(ln(12, 5, 12, 19), ln(5, 12, 19, 12)),
	IconMinus:          join(ln(5, 12, 19, 12)),
	IconPlay:           join(fp(7, 4, 19.5, 12, 7, 20)),
	IconPause:          join(fp(6.5, 4.5, 10.5, 4.5, 10.5, 19.5, 6.5, 19.5), fp(13.5, 4.5, 17.5, 4.5, 17.5, 19.5, 13.5, 19.5)),
	IconPrev:           join(fp(18.5, 5, 18.5, 19, 7.5, 12), ln(5.2, 5, 5.2, 19)),
	IconNext:           join(fp(5.5, 5, 5.5, 19, 16.5, 12), ln(18.8, 5, 18.8, 19)),
	IconSkipBack:       join(ar(12, 12.5, 8.4, -10, -325), path(7.4, 2.8, 4.8, 5.4, 8.2, 7)),
	IconSkipFwd:        join(ar(12, 12.5, 8.4, 10, 325), path(16.6, 2.8, 19.2, 5.4, 15.8, 7)),
	IconZap:            join(fp(13.5, 2, 5, 13.2, 11, 13.2, 10, 22, 19, 10.2, 13, 10.2)),
	IconFindPhone:      join(rr(6.5, 2.5, 9, 19, 2.2), ar(17, 12, 3, 30, 150), ar(17, 12, 6.4, 30, 150), ln(9.5, 18, 12.5, 18)),
	IconLanguage:       join(ci(12, 12, 9.4), ln(2.6, 12, 21.4, 12), ln(12, 2.6, 12, 21.4), ln(4.6, 7.4, 19.4, 7.4), ln(4.6, 16.6, 19.4, 16.6)),
	IconTextSize:       join(path(3.5, 19, 8.5, 5, 13.5, 19), ln(5.4, 14, 11.6, 14), path(14.8, 19, 18, 11.5, 21, 19), ln(15.9, 16.6, 20, 16.6)),
	IconPalette:        join(ci(12, 12, 9.4), di(8, 10, 1.4), di(12, 7.2, 1.4), di(16.2, 10, 1.4), di(9.2, 15.2, 1.4)),
	IconMapPin:         join(ar(12, 9.3, 6.8, -145, 145), ln(7.4, 14.4, 12, 21.5), ln(16.6, 14.4, 12, 21.5), di(12, 9.3, 2.2)),
	IconTrash:          join(ln(4.5, 6.5, 19.5, 6.5), ln(9.5, 6.5, 9.5, 3.5), ln(14.5, 6.5, 14.5, 3.5), ln(9.5, 3.5, 14.5, 3.5), path(6.5, 6.5, 7.5, 20.5, 16.5, 20.5, 17.5, 6.5), ln(10.2, 10.5, 10.2, 16.5), ln(13.8, 10.5, 13.8, 16.5)),
	IconWarning:        join(path(12, 3.2, 21.4, 19.8, 2.6, 19.8, 12, 3.2), ln(12, 9.5, 12, 14.2), di(12, 17.2, 1.1)),
	IconComment:        join(path(4.5, 5.5, 19.5, 5.5, 19.5, 16.5, 11, 16.5, 6.5, 20.5, 6.5, 16.5, 4.5, 16.5, 4.5, 5.5)),
	IconReply:          join(path(9, 4.5, 3.5, 10, 9, 15.5), ln(3.5, 10, 13, 10), ar(13, 17, 7, 0, 90), ln(20, 17, 20, 19.5)),
	IconMarkRead:       join(path(2, 12.8, 6.4, 17.2, 14.8, 7.4), path(11.4, 16.2, 12.6, 17.2, 21.8, 6.6)),
	IconArchive:        join(rr(3, 4, 18, 5, 1.4), path(5, 9, 5, 20, 19, 20, 19, 9), ln(12, 11.5, 12, 16.5), path(9.4, 14.2, 12, 16.8, 14.6, 14.2)),
	IconMute:           join(ar(12, 10, 6, -90, 90), ln(6, 10, 6, 15.5), ln(18, 10, 18, 15.5), ln(4, 17, 20, 17), ln(4, 17, 6, 15.5), ln(20, 17, 18, 15.5), ar(12, 19.5, 2, 90, 270), ln(3.5, 3, 20.5, 21.5)),
	IconOpen:           join(path(11, 5, 5, 5, 5, 19, 19, 19, 19, 13), ln(11.5, 12.5, 20, 4), path(14.2, 4, 20, 4, 20, 9.8)),
	IconShare:          join(di(6, 12, 2.8), di(17.5, 5.8, 2.8), di(17.5, 18.2, 2.8), ln(6, 12, 17.5, 5.8), ln(6, 12, 17.5, 18.2)),
	IconCopy:           join(rr(8.5, 8.5, 12, 12, 2.2), path(5.5, 15.5, 3.5, 15.5, 3.5, 3.5, 15.5, 3.5, 15.5, 5.5)),
	IconThumbUp:        join(rr(3, 10.5, 4, 9.5, 1), path(7, 11.2, 11.2, 3.4, 13.8, 4.4, 13.4, 9.5, 20.4, 9.5, 18.8, 19.8, 7, 19.8)),
	IconNFC:            join(di(4.5, 12, 1.6), ar(3, 12, 6.5, 48, 132), ar(3, 12, 11.5, 48, 132), ar(3, 12, 16.5, 48, 132)),
	IconLock:           join(rr(5, 11, 14, 10, 2.4), ar(12, 11, 4.5, -90, 90), ln(7.5, 11, 7.5, 8.5), ln(16.5, 11, 16.5, 8.5)),
}

// ---- rasterisation -------------------------------------------------------

type iconKey struct {
	id   IconID
	px   int
	bold bool
}

var (
	iconMu    sync.Mutex
	iconCache = map[iconKey][]uint8{}
)

func covClamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func distSeg(px, py, x0, y0, x1, y1 float64) float64 {
	vx, vy := x1-x0, y1-y0
	l2 := vx*vx + vy*vy
	t := 0.0
	if l2 > 0 {
		t = covClamp(((px-x0)*vx + (py-y0)*vy) / l2)
	}
	dx, dy := px-(x0+t*vx), py-(y0+t*vy)
	return math.Sqrt(dx*dx + dy*dy)
}

func angleDeg(dx, dy float64) float64 {
	a := math.Atan2(dx, -dy) * 180 / math.Pi
	if a < 0 {
		a += 360
	}
	return a
}

// inArc reports whether angle a (0..360, clockwise from up) lies on the arc a0→a1.
func inArc(a, a0, a1 float64) bool {
	norm := func(v float64) float64 {
		v = math.Mod(v, 360)
		if v < 0 {
			v += 360
		}
		return v
	}
	if a1 < a0 {
		a0, a1 = a1, a0
	}
	if a1-a0 >= 360 {
		return true
	}
	a, s := norm(a), norm(a0)
	return norm(a-s) <= a1-a0
}

// primDist is the distance from (x, y) to the stroke centre line of p, or for
// filled shapes the signed distance (negative inside).
func primDist(p iprim, x, y float64) float64 {
	switch p.kind {
	case 'l':
		return distSeg(x, y, p.v[0], p.v[1], p.v[2], p.v[3])
	case 'c':
		return math.Abs(math.Hypot(x-p.v[0], y-p.v[1]) - p.v[2])
	case 'd':
		return math.Hypot(x-p.v[0], y-p.v[1]) - p.v[2]
	case 'a':
		cx, cy, r, a0, a1 := p.v[0], p.v[1], p.v[2], p.v[3], p.v[4]
		dx, dy := x-cx, y-cy
		if inArc(angleDeg(dx, dy), a0, a1) {
			return math.Abs(math.Hypot(dx, dy) - r)
		}
		// Outside the sweep: distance to the nearer end point.
		best := math.MaxFloat64
		for _, a := range []float64{a0, a1} {
			rad := a * math.Pi / 180
			ex, ey := cx+r*math.Sin(rad), cy-r*math.Cos(rad)
			best = math.Min(best, math.Hypot(x-ex, y-ey))
		}
		return best
	case 'r':
		rx, ry, w, h, r := p.v[0], p.v[1], p.v[2], p.v[3], p.v[4]
		qx, qy := math.Abs(x-(rx+w/2))-(w/2-r), math.Abs(y-(ry+h/2))-(h/2-r)
		out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
		return math.Abs(out)
	case 'f':
		n := len(p.pts) / 2
		d := math.MaxFloat64
		inside := false
		for i, j := 0, n-1; i < n; j, i = i, i+1 {
			xi, yi, xj, yj := p.pts[2*i], p.pts[2*i+1], p.pts[2*j], p.pts[2*j+1]
			d = math.Min(d, distSeg(x, y, xi, yi, xj, yj))
			if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
				inside = !inside
			}
		}
		if inside {
			return -d
		}
		return d
	}
	return math.MaxFloat64
}

// iconMask returns the px×px coverage mask of an icon.
func iconMask(id IconID, px int, bold bool) []uint8 {
	k := iconKey{id, px, bold}
	iconMu.Lock()
	defer iconMu.Unlock()
	if m, ok := iconCache[k]; ok {
		return m
	}
	prims := iconDefs[id]
	m := make([]uint8, px*px)
	if len(prims) > 0 {
		scale := float64(px) / 24
		stroke := 2.0
		if bold {
			stroke = 2.7
		}
		half := stroke / 2 * scale // half stroke width in pixels
		for j := 0; j < px; j++ {
			for i := 0; i < px; i++ {
				gx, gy := (float64(i)+0.5)/scale, (float64(j)+0.5)/scale
				best := 0.0
				for _, p := range prims {
					d := primDist(p, gx, gy) * scale
					var cov float64
					switch p.kind {
					case 'd', 'f':
						cov = covClamp(0.5 - d) // solid shapes
					default:
						cov = covClamp(half - d + 0.5)
					}
					if cov > best {
						best = cov
					}
				}
				m[j*px+i] = uint8(best*255 + 0.5)
			}
		}
	}
	iconCache[k] = m
	return m
}

// Icon draws id centred in box, sized to the box's shorter side.
func (p *Painter) Icon(id IconID, box Rect, col RGB, alpha uint8, bold bool) {
	px := min(box.W, box.H)
	if px < 8 || id == IconNone || id >= iconCount {
		return
	}
	p.BlendMask(box.X+(box.W-px)/2, box.Y+(box.H-px)/2, px, px, iconMask(id, px, bold), col, alpha)
}

// warmIcons rasterises the whole set at the sizes the UI uses, so the first
// time a screen shows them there is no stall.
func warmIcons(sizes ...int) {
	for id := IconID(1); id < iconCount; id++ {
		for _, px := range sizes {
			iconMask(id, px, false)
		}
	}
}
