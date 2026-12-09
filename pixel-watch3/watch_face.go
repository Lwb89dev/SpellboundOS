//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	watchFaceFile = "active.spellface"
	maxFaceBytes  = 8192
	chunkKindFace = 0x20
	featureFace   = 0x10 // capability only, not a feature toggle
)

type faceLayer struct {
	Kind  string `json:"kind"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	Size  int    `json:"size"`
	Angle int    `json:"angle"`
	Color uint32 `json:"color"`
	Style string `json:"style"`
	Text  string `json:"text,omitempty"`
}

type WatchFace struct {
	Version    int         `json:"version"`
	Name       string      `json:"name"`
	Background uint32      `json:"background"`
	Accent     uint32      `json:"accent"`
	Effect     string      `json:"effect"`
	Layers     []faceLayer `json:"layers"`
}

func printableFaceText(text string) bool {
	for _, r := range text {
		if r < 32 || r > 126 {
			return false
		}
	}
	return true
}

func decodeWatchFace(raw []byte) (*WatchFace, error) {
	if len(raw) == 0 || len(raw) > maxFaceBytes {
		return nil, errors.New("invalid face package size")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var face WatchFace
	if err := decoder.Decode(&face); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("trailing face data")
	}
	if face.Version != 1 || len(face.Name) > 40 || strings.TrimSpace(face.Name) == "" ||
		!printableFaceText(face.Name) || face.Background > 0xffffff || face.Accent > 0xffffff ||
		len(face.Layers) < 1 || len(face.Layers) > 24 {
		return nil, errors.New("invalid face manifest")
	}
	switch face.Effect {
	case "solid", "halo", "grid", "orbit":
	default:
		return nil, errors.New("unknown background effect")
	}
	for i, l := range face.Layers {
		switch l.Kind {
		case "time", "date", "battery", "steps", "heart", "alerts", "label",
			"analog", "circle", "ring", "diamond", "line", "pill":
		default:
			return nil, fmt.Errorf("unknown face layer %d", i)
		}
		switch l.Style {
		case "clean", "glow", "shadow":
		default:
			return nil, fmt.Errorf("unknown layer style %d", i)
		}
		if l.X < 0 || l.X > 1000 || l.Y < 0 || l.Y > 1000 || l.Size < 25 || l.Size > 900 ||
			l.Angle < -180 || l.Angle > 180 || l.Color > 0xffffff || len(l.Text) > 24 ||
			!printableFaceText(l.Text) {
			return nil, fmt.Errorf("face layer %d out of bounds", i)
		}
	}
	return &face, nil
}

func loadWatchFace(store *StateStore) *WatchFace {
	if store == nil {
		return nil
	}
	for _, dir := range store.SearchDirs() {
		file, err := os.Open(filepath.Join(dir, watchFaceFile))
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(file, maxFaceBytes+1))
		_ = file.Close()
		if err == nil {
			if face, err := decodeWatchFace(raw); err == nil {
				return face
			}
		}
	}
	return nil
}

func (u *WatchUIShell) installWatchFace(raw []byte) error {
	face, err := decodeWatchFace(raw)
	if err != nil {
		return err
	}
	u.mu.Lock()
	dir, err := u.rt.store.StateDir()
	if err != nil {
		u.mu.Unlock()
		return err
	}
	if err := atomicWriteFile(filepath.Join(dir, watchFaceFile), raw, 0o600); err != nil {
		u.mu.Unlock()
		return err
	}
	u.face = face
	u.dirty = true
	u.mu.Unlock()
	_ = u.Render()
	return nil
}

func (u *WatchUIShell) resetWatchFace() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, dir := range u.rt.store.SearchDirs() {
		if err := os.Remove(filepath.Join(dir, watchFaceFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	u.face = nil
	u.dirty = true
	return nil
}

func faceRGB(color uint32) RGB {
	return RGB{byte(color >> 16), byte(color >> 8), byte(color)}
}

func blendFaceColor(base, accent RGB, amount float64) RGB {
	mix := func(a, b byte) byte { return byte(float64(a) + float64(int(b)-int(a))*amount) }
	return RGB{mix(base.R, accent.R), mix(base.G, accent.G), mix(base.B, accent.B)}
}

type faceData struct {
	now                           time.Time
	battery, steps, heart, alerts int
}

func (d faceData) text(l faceLayer) string {
	switch l.Kind {
	case "time":
		return d.now.Format("15:04")
	case "date":
		return strings.ToUpper(d.now.Format("MON 02 JAN"))
	case "battery":
		if d.battery >= 0 {
			return fmt.Sprintf("%d%%", d.battery)
		}
	case "steps":
		if d.steps >= 0 {
			return fmt.Sprintf("%d STEPS", d.steps)
		}
	case "heart":
		if d.heart > 0 {
			return fmt.Sprintf("%d BPM", d.heart)
		}
	case "alerts":
		return fmt.Sprintf("%d ALERTS", d.alerts)
	case "label":
		return strings.ToUpper(l.Text)
	}
	return "--"
}

func renderWatchFace(c *Canvas, face *WatchFace, data faceData) {
	side := float64(min(c.Width, c.Height))
	cx, cy, radius := float64(c.Width)/2, float64(c.Height)/2, side/2
	base, accent := faceRGB(face.Background), faceRGB(face.Accent)
	for y := max(0, int(cy-radius)); y < min(c.Height, int(cy+radius+1)); y++ {
		for x := max(0, int(cx-radius)); x < min(c.Width, int(cx+radius+1)); x++ {
			px, py := (float64(x)+0.5-cx)/radius, (float64(y)+0.5-cy)/radius
			r2 := px*px + py*py
			if r2 > 1 {
				continue
			}
			amount := 0.0
			switch face.Effect {
			case "halo":
				amount = (1 - r2) * 0.20
			case "grid":
				if int((px+1)*500)%100 < 4 || int((py+1)*500)%100 < 4 {
					amount = 0.20
				}
			case "orbit":
				if math.Abs(r2-0.61) < 0.009 || math.Abs(r2-0.83) < 0.009 {
					amount = 0.35
				}
			}
			c.SetPixel(x, y, blendFaceColor(base, accent, amount))
		}
	}
	for _, layer := range face.Layers {
		drawFaceLayer(c, layer, side, cx-radius, cy-radius, data, base)
	}
}

func drawFaceLayer(c *Canvas, l faceLayer, side, left, top float64, data faceData, base RGB) {
	x := left + float64(l.X)*side/1000
	y := top + float64(l.Y)*side/1000
	size := float64(l.Size) * side / 1000
	sin, cos := math.Sincos(float64(l.Angle) * math.Pi / 180)
	ink := faceRGB(l.Color)
	// Inverse rotation on each screen pixel prevents holes in rotated output.
	extent := int(size*0.75) + 6
	text := data.text(l)
	at := faceLayerMask(l.Kind, text, size, data.now)
	for py := max(0, int(y)-extent); py <= min(c.Height-1, int(y)+extent); py++ {
		for px := max(0, int(x)-extent); px <= min(c.Width-1, int(x)+extent); px++ {
			if !c.InCircle(px, py) {
				continue
			}
			dx, dy := float64(px)-x, float64(py)-y
			u, v := dx*cos+dy*sin, -dx*sin+dy*cos
			switch {
			case at(u, v):
				c.SetPixel(px, py, ink)
			case l.Style == "shadow" && at(u-3, v-4):
				c.SetPixel(px, py, blendFaceColor(base, ink, 0.28))
			case l.Style == "glow" && (at(u-2, v) || at(u+2, v) || at(u, v-2) || at(u, v+2)):
				c.SetPixel(px, py, blendFaceColor(base, ink, 0.44))
			}
		}
	}
}

func faceLayerMask(kind, text string, size float64, now time.Time) func(float64, float64) bool {
	r := size / 2
	stroke := max(1.0, size*0.045)
	switch kind {
	case "circle":
		return func(x, y float64) bool { return x*x+y*y <= r*r }
	case "ring":
		return func(x, y float64) bool { d := x*x + y*y; return d <= r*r && d >= (r-stroke)*(r-stroke) }
	case "line":
		return func(x, y float64) bool { return math.Abs(x) <= r && math.Abs(y) <= stroke/2 }
	case "diamond":
		return func(x, y float64) bool { return math.Abs(x)+math.Abs(y) <= r }
	case "pill":
		h := r * 0.32
		return func(x, y float64) bool { a := max(0, math.Abs(x)-(r-h)); return a*a+y*y <= h*h }
	case "analog":
		h, m := now.Hour()%12, now.Minute()
		hs, hc := math.Sincos((float64(h) + float64(m)/60) * math.Pi / 6)
		ms, mc := math.Sincos(float64(m) * math.Pi / 30)
		return func(x, y float64) bool {
			hour := x*hs - y*hc
			minute := x*ms - y*mc
			d := x*x + y*y
			return (d <= r*r && d >= (r-stroke/2)*(r-stroke/2)) ||
				d <= stroke*stroke ||
				(hour >= 0 && hour <= r*0.56 && math.Abs(x*hc+y*hs) <= stroke*0.75) ||
				(minute >= 0 && minute <= r*0.80 && math.Abs(x*mc+y*ms) <= stroke*0.45)
		}
	default:
		if len(text) == 0 {
			return func(float64, float64) bool { return false }
		}
		scale := size / float64(len(text)*6-1)
		w, h := size/2, scale*3.5
		return func(x, y float64) bool {
			if x < -w || x >= w || y < -h || y >= h {
				return false
			}
			col, row := int((x+w)/scale), int((y+h)/scale)
			i, bit := col/6, col%6
			if i >= len(text) || bit >= 5 || row >= 7 {
				return false
			}
			return font5x7[rune(text[i])][row]&(1<<(4-bit)) != 0
		}
	}
}
