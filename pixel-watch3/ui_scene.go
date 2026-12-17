//go:build linux

package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// frameData is everything a screen reads, collected once per frame outside the
// UI lock so layout and hit-testing never touch hardware or the filesystem.
type frameData struct {
	now      time.Time // local wall time for display
	cfg      OSConfig
	power    PowerSnapshot
	sensors  SensorSnapshot
	alerts   []CachedAlert // oldest first, as stored
	media    MediaStatus
	workout  *WorkoutSession
	queued   int
	linked   bool
	hapticOn bool
	hasFace  bool
	aod      bool // the display is in its dimmed always-on state
	nav      NavBanner
	navMap   *navMapView
	roads    []RoadSummary
	storage  *StorageReport
}

// uiScene is the laid-out content of one route or sheet. Items hold the exact
// rectangles that are drawn and hit-tested.
type uiScene struct {
	id        string
	items     []*uiItem
	vp        Rect      // scroll viewport (empty = not scrollable)
	sc        *scroller // scroll state, nil when not scrollable
	contentH  int
	title     string
	chrome    func(dc *drawCtx, ox, oy int) // background content drawn first
	opaque    bool                          // fill the circle with the background colour first
	indicator bool
	noFades   bool // the items fade by themselves near the ends
	keepGoing bool // something on this scene animates every frame (spinner, seconds)
	// swipeAway, when set, makes a horizontal swipe anywhere on the scene
	// throw the whole scene away (a notification shown in full).
	swipeAway func()
	app       bool // an installed app draws this scene and gets its touches

	// Scroll position as of the layout pass. Painting runs outside the UI lock,
	// so it reads this copy and never the live scroller.
	scOff, scMax, scFrac float64
}

// freeze copies the live scroll position into the scene. Call under the UI lock.
func (sc *uiScene) freeze() {
	if sc.sc == nil {
		return
	}
	sc.scOff, sc.scMax, sc.scFrac = sc.sc.off, sc.sc.max, sc.sc.frac()
}

// sceneCtx bundles what scene builders need.
type sceneCtx struct {
	u    *WatchUIShell
	m    Metrics
	th   *Theme
	d    *frameData
	now  uiTime
	lang string
}

func (c *sceneCtx) dp(v float64) int    { return c.m.dp(v) }
func (c *sceneCtx) t(key string) string { return tr(c.lang, key) }

// viewport is the scrolling band between the title and the back pill.
func (c *sceneCtx) viewport() Rect {
	top, bottom := c.dp(88), c.dp(84)
	return Rect{0, top, c.m.W, c.m.H - top - bottom}
}

// backPill is the always-visible way back on a pushed screen.
func (c *sceneCtx) backPill(act func()) *uiItem {
	w, h := c.dp(104), c.dp(52)
	return &uiItem{
		id: "back", kind: kButton, enabled: true, fixed: true, icon: IconChevronLeft,
		r: Rect{c.m.W/2 - w/2, c.m.H - c.dp(80), w, h}, tap: act,
	}
}

// listScene builds a scrollable screen: a title, a virtualised list inside the
// viewport, edge fades, and optionally the back pill.
func (c *sceneCtx) listScene(id, title string, back bool, build func(b *listBuilder)) *uiScene {
	return c.listSceneIn(id, title, back, c.viewport(), build)
}

// listSceneIn is listScene with its own viewport.
func (c *sceneCtx) listSceneIn(id, title string, back bool, vp Rect, build func(b *listBuilder)) *uiScene {
	sc := &uiScene{id: id, title: title, opaque: true, indicator: true}
	sc.vp = vp
	sc.sc = c.u.navS.scroller(id)
	var b *listBuilder
	for pass := 0; pass < 2; pass++ {
		b = newListBuilder(c.m, c.th, sc.vp, sc.sc.off)
		build(b)
		before := sc.sc.off
		sc.contentH = b.contentHeight() + c.dp(8)
		sc.sc.setMax(float64(sc.contentH - sc.vp.H))
		if sc.sc.off == before {
			break
		}
	}
	for _, it := range b.items {
		sc.items = append(sc.items, it)
	}
	if back {
		sc.items = append(sc.items, c.backPill(func() { c.u.backAction() }))
	}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		if sc.title != "" {
			r := dc.m.FitRect(c.dp(34), c.dp(40), c.dp(8))
			dc.p.TextAligned(dc.m, r, dc.m.Ellipsize(tsLabel, sc.title, r.W), tsLabel, dc.th.TextPrimary, AlignCenter)
		}
	}
	return sc
}

// shift moves the whole scene (used while a sheet slides).
func (sc *uiScene) shift(dx, dy int) {
	for _, it := range sc.items {
		it.r = it.r.Offset(dx, dy)
	}
	sc.vp = sc.vp.Offset(dx, dy)
}

// drawScene paints a scene: background, chrome, then scrolling items clipped to
// the viewport, fixed items, edge fades and the scroll indicator.
func drawScene(dc *drawCtx, sc *uiScene, ox, oy int, showIndicator uint8) {
	t := time.Now()
	if sc.opaque {
		dc.p.Clipped(Rect{ox, oy, dc.m.W, dc.m.H}).FillRect(Rect{ox, oy, dc.m.W, dc.m.H}, dc.th.Background)
	}
	t = since(phBackground, t)
	if sc.chrome != nil {
		sc.chrome(dc, ox, oy)
	}
	t = since(phChrome, t)
	scrolling, fixed := make([]*uiItem, 0, len(sc.items)), make([]*uiItem, 0, 4)
	for _, it := range sc.items {
		if it.fixed {
			fixed = append(fixed, it)
		} else {
			scrolling = append(scrolling, it)
		}
	}
	if len(scrolling) > 0 {
		inner := *dc
		if !sc.vp.Empty() {
			inner.p = dc.p.Clipped(sc.vp)
		}
		for _, it := range scrolling {
			drawItem(&inner, it)
		}
		t = time.Now()
		if !sc.vp.Empty() && sc.sc != nil && sc.scMax > 0 && !sc.noFades {
			drawEdgeFades(dc, sc)
		}
		t = since(phFades, t)
	}
	for _, it := range fixed {
		drawItem(dc, it)
	}
	t = since(phFixed, t)
	if sc.indicator && sc.sc != nil && sc.scMax > 0 && showIndicator > 0 {
		view := float64(sc.vp.H) / float64(max(sc.contentH, 1))
		drawScrollIndicator(dc, sc.scFrac, view, showIndicator)
	}
	since(phIndicator, t)
}

// drawEdgeFades softens rows leaving the viewport: a short black ramp over the
// top and bottom edges, only where more content lies beyond.
func drawEdgeFades(dc *drawCtx, sc *uiScene) {
	h := dc.m.dp(26)
	bg := dc.th.Background
	p := dc.p.Clipped(sc.vp)
	if sc.scOff > 1 {
		for i := 0; i < h; i++ {
			a := uint8(255 * (h - i) / h * 3 / 4)
			p.hspan(sc.vp.Y+i, 0, dc.m.W, bg, a)
		}
	}
	if sc.scOff < sc.scMax-1 {
		for i := 0; i < h; i++ {
			a := uint8(255 * (h - i) / h * 3 / 4)
			p.hspan(sc.vp.Bottom()-1-i, 0, dc.m.W, bg, a)
		}
	}
}

// ---- text helpers ----------------------------------------------------------

var (
	weekdaysEN = [...]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	monthsEN   = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	weekdaysIT = [...]string{"dom", "lun", "mar", "mer", "gio", "ven", "sab"}
	monthsIT   = [...]string{"gen", "feb", "mar", "apr", "mag", "giu", "lug", "ago", "set", "ott", "nov", "dic"}
)

// formatDate is "Fri 11 Dec" / "ven 11 dic".
func formatDate(lang string, t time.Time) string {
	if lang == "it" {
		return fmt.Sprintf("%s %d %s", weekdaysIT[t.Weekday()], t.Day(), monthsIT[t.Month()-1])
	}
	return fmt.Sprintf("%s %d %s", weekdaysEN[t.Weekday()], t.Day(), monthsEN[t.Month()-1])
}

// formatClock honours the 12/24-hour setting; digits stay tabular in the font.
func formatClock(t time.Time, twelve bool) string {
	if !twelve {
		return t.Format("15:04")
	}
	h := t.Hour() % 12
	if h == 0 {
		h = 12
	}
	return fmt.Sprintf("%d:%02d", h, t.Minute())
}

func ampm(t time.Time) string {
	if t.Hour() < 12 {
		return "AM"
	}
	return "PM"
}

func batteryText(p PowerSnapshot) string {
	if !p.Battery.Present || p.Battery.Capacity < 0 {
		return "--"
	}
	return fmt.Sprintf("%d%%", p.Battery.Capacity)
}

func batteryIcon(p PowerSnapshot) IconID {
	if p.Battery.Present && p.Battery.Charging {
		return IconCharging
	}
	return IconBattery
}

// ago renders "now", "5 min", "2 h", "3 d" relative to now.
func ago(lang string, ts, now time.Time) string {
	d := now.Sub(ts)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return tr(lang, "time.now")
	case d < time.Hour:
		return fmt.Sprintf("%d %s", int(d.Minutes()), tr(lang, "time.min"))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d %s", int(d.Hours()), tr(lang, "time.h"))
	}
	return fmt.Sprintf("%d %s", int(d.Hours()/24), tr(lang, "time.d"))
}

func thousands(n uint64) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	return strings.Join(append([]string{s}, out...), " ")
}

func fracOf(v, lo, hi int) float64 {
	if hi <= lo {
		return 0
	}
	return math.Max(0, math.Min(1, float64(v-lo)/float64(hi-lo)))
}
