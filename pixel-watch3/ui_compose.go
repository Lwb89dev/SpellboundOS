//go:build linux

package main

import (
	"fmt"
	"strings"
	"time"
)

// Layout and compositing. One layout pass turns the navigation state into a
// stack of layers (base screen or pager, sheets, modal); the same layers are
// painted and hit-tested, so what is drawn is what can be touched. A layer is
// always painted at (0,0); moving layers (the shade, page swipes, route
// slides) are painted into a scratch canvas and copied with an offset.

type uiLayer struct {
	sc     *uiScene
	ox, oy int
	scrim  uint8 // black alpha laid over everything beneath before this layer
	modal  bool  // swallows every touch that reaches it
	name   string
	// clip shows the layer only inside the circle (clipX, clipY, clipR); used
	// by the intro and the guide's page turns (ui_intro.go). Only for a layer
	// at rest on the origin.
	clip                bool
	clipX, clipY, clipR float64
}

func (l *uiLayer) covers(x, y, w, h int) bool {
	return Rect{l.ox, l.oy, w, h}.Contains(x, y)
}

// newCtxLocked builds the scene context from the current theme and data.
func (u *WatchUIShell) newCtxLocked() *sceneCtx {
	w, h := u.displaySizeLocked()
	return &sceneCtx{
		u: u, m: newMetrics(w, h, u.theme.TextScale), th: &u.theme, d: u.data,
		now: u.clk(), lang: u.data.cfg.Language,
	}
}

// langLocked is the language of the UI; langSnapshot takes the lock itself.
func (u *WatchUIShell) langLocked() string { return u.data.cfg.Language }

func (u *WatchUIShell) langSnapshot() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.langLocked()
}

// pageScene is the Home pager page n: 0 = watch face, others = information tiles.
func (u *WatchUIShell) pageScene(c *sceneCtx, n int) *uiScene {
	if n <= 0 {
		return c.faceScene(c.d.aod && n == 0 && u.navS.page == 0)
	}
	tiles := enabledTiles(c.d.cfg)
	if n-1 >= len(tiles) {
		return c.faceScene(false)
	}
	return c.tileScene(tiles[n-1])
}

// sceneForRoute builds the screen of a route ("" or "home" = the pager).
func (u *WatchUIShell) sceneForRoute(c *sceneCtx, route string) *uiScene {
	switch {
	case route == "" || route == "home":
		return u.pageScene(c, u.navS.page)
	case route == routeLauncher:
		return c.launcherScene()
	case route == routeOnboard:
		return c.onboardScene()
	case route == routeSettings || strings.HasPrefix(route, routeSettings+"/"):
		return c.settingsScene(route)
	case route == routePower:
		return c.powerScene()
	case route == routeApps+"workout":
		return c.workoutScene()
	case route == routeApps+"media":
		return c.mediaScene()
	case route == routeApps+"road":
		return c.roadScene()
	case route == routeApps+"clock":
		return c.clockScene()
	case route == routeApps+"health":
		return c.healthScene()
	case route == routeApps+"faces":
		return c.facesScene()
	case route == routeApps+"pay":
		return c.payScene()
	case route == routeApps+"flashlight":
		return c.flashlightScene()
	case strings.HasPrefix(route, routeUserApp) && u.rt != nil && u.rt.apps != nil:
		return c.userAppScene(strings.TrimPrefix(route, routeUserApp))
	}
	// Unknown route: never strand the user on a blank screen.
	return c.listScene("unknown", c.t("common.unavailable"), true, func(b *listBuilder) {})
}

// layoutLocked rebuilds the layer stack from the current state.
func (u *WatchUIShell) layoutLocked() {
	c := u.newCtxLocked()
	m := c.m
	u.beginLayoutLocked()
	var layers []uiLayer

	// ---- base ----
	if u.navS.transFrom != "" {
		lowerRoute := u.topRouteLocked()
		upperRoute := u.navS.transFrom
		p := u.navS.transP
		if u.navS.transDir > 0 { // push: the new top comes in from the right
			lowerRoute, upperRoute = u.navS.transFrom, u.topRouteLocked()
			layers = append(layers,
				uiLayer{sc: u.sceneForRoute(c, lowerRoute), ox: -int(0.25 * p * float64(m.W)), name: "base"},
				uiLayer{sc: u.sceneForRoute(c, upperRoute), ox: int((1 - p) * float64(m.W)), scrim: uint8(100 * p), name: "route"})
		} else { // pop: the old top leaves to the right
			layers = append(layers,
				uiLayer{sc: u.sceneForRoute(c, lowerRoute), ox: -int(0.25 * (1 - p) * float64(m.W)), name: "base"},
				uiLayer{sc: u.sceneForRoute(c, upperRoute), ox: int(p * float64(m.W)), scrim: uint8(100 * (1 - p)), name: "route"})
		}
	} else if top := u.topRouteLocked(); top != "" && u.navS.backDrag > 0 {
		p := u.navS.backDrag
		lower := ""
		if n := len(u.navS.stack); n >= 2 {
			lower = u.navS.stack[n-2]
		}
		layers = append(layers,
			uiLayer{sc: u.sceneForRoute(c, lower), ox: -int(0.25 * (1 - p) * float64(m.W)), name: "base"},
			uiLayer{sc: u.sceneForRoute(c, top), ox: int(p * float64(m.W)), scrim: uint8(100 * (1 - p)), name: "route"})
	} else if top == routeOnboard {
		layers = append(layers, u.onboardLayersLocked(c)...)
	} else if top != "" {
		layers = append(layers, uiLayer{sc: u.sceneForRoute(c, top), name: "route"})
	} else {
		layers = append(layers, u.pagerLayersLocked(c)...)
	}

	// ---- sheets ----
	if u.navS.sheet != sheetNone {
		p := clampF(u.navS.sheetP, 0, 1)
		switch u.navS.sheet {
		case sheetQS:
			layers = append(layers, uiLayer{sc: c.quickSettingsScene(), oy: -int((1 - p) * float64(m.H)), scrim: uint8(120 * p), name: "qs"})
		case sheetNotif:
			layers = append(layers, uiLayer{sc: c.notificationScene(), oy: int((1 - p) * float64(m.H)), scrim: uint8(120 * p), name: "notif"})
		}
	}

	// ---- modal ----
	if u.modal != nil {
		layers = append(layers, uiLayer{sc: c.modalScene(u.modal), scrim: 175, modal: true, name: "modal"})
	}

	// ---- touch lock ----
	if u.touchLocked {
		layers = append(layers, uiLayer{sc: c.lockScene(), modal: true, name: "lock"})
	}

	// ---- the start, and the way into the watch: over everything ----
	if u.introBusyLocked() {
		layers = u.introLayersLocked(c, layers)
	}
	for _, l := range layers {
		l.sc.freeze() // painting happens outside the lock: hand it a copy of the scroll state
	}
	u.layers = layers
}

// beginLayoutLocked refreshes the theme, the animator mode and the pending
// brightness-drag value before a layout pass.
func (u *WatchUIShell) beginLayoutLocked() {
	cfg := u.data.cfg
	if u.previewAccent != "" {
		if u.clk() < u.previewUntil {
			cfg.AccentColor = u.previewAccent
		} else {
			u.previewAccent = ""
		}
	}
	u.theme = u.themeFor(cfg)
	u.anim.reduced = u.theme.ReducedMotion
	u.qs.init()
}

// pagerLayersLocked places the current Home page and the neighbour that peeks
// in while the finger drags.
func (u *WatchUIShell) pagerLayersLocked(c *sceneCtx) []uiLayer {
	n := u.pageCountLocked()
	page := clampInt(u.navS.page, 0, n-1)
	u.navS.page = page
	off := int(u.navS.pageOff)
	layers := []uiLayer{{sc: u.pageScene(c, page), ox: off, name: "page"}}
	if n > 1 { // the pages form a ring: the neighbour of the last page is the first
		switch {
		case off > 0:
			layers = append(layers, uiLayer{sc: u.pageScene(c, ringPage(page, -1, n)), ox: off - c.m.W, name: "page-prev"})
		case off < 0:
			layers = append(layers, uiLayer{sc: u.pageScene(c, ringPage(page, 1, n)), ox: off + c.m.W, name: "page-next"})
		}
	}
	return layers
}

// ---- modal and lock scenes -------------------------------------------------

func (c *sceneCtx) modalScene(spec *modalSpec) *uiScene {
	u, m, th := c.u, c.m, c.th
	sc := &uiScene{id: "modal"}
	w := m.FitRect(c.dp(70), c.dp(300), c.dp(14)).W
	bh := c.dp(60)
	titleLines := m.Wrap(tsLabel, spec.title, w-c.dp(40), 2)
	bodyLines := m.Wrap(tsBody, spec.body, w-c.dp(44), 4)
	content := c.dp(26) + len(titleLines)*m.LineHeight(tsLabel) + c.dp(6) + len(bodyLines)*m.LineHeight(tsBody) + c.dp(22)
	ph := content + 2*bh + c.dp(12) + c.dp(20)
	panel := Rect{m.W/2 - w/2, m.H/2 - ph/2, w, ph}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		dc.p.FillRoundRect(panel, c.dp(32), th.SurfaceElev, 255)
		y := panel.Y + c.dp(26)
		titleCol := th.TextPrimary
		if spec.danger {
			titleCol = th.Danger
		}
		for _, ln := range titleLines {
			dc.p.TextAligned(m, Rect{panel.X, y, panel.W, m.LineHeight(tsLabel)}, ln, tsLabel, titleCol, AlignCenter)
			y += m.LineHeight(tsLabel)
		}
		y += c.dp(6)
		for _, ln := range bodyLines {
			dc.p.TextAligned(m, Rect{panel.X, y, panel.W, m.LineHeight(tsBody)}, ln, tsBody, th.TextSecondary, AlignCenter)
			y += m.LineHeight(tsBody)
		}
	}
	bw := panel.W - c.dp(40)
	cancel := &uiItem{id: "modal-cancel", kind: kButton, enabled: true, label: spec.cancel, r: Rect{panel.CX() - bw/2, panel.Bottom() - c.dp(20) - bh, bw, bh},
		tap: func() { u.with(func() { u.cancelModalLocked() }) }}
	confirm := &uiItem{id: "modal-confirm", kind: kButton, enabled: true, primary: !spec.danger, danger: spec.danger, label: spec.confirm,
		r: Rect{panel.CX() - bw/2, cancel.r.Y - c.dp(12) - bh, bw, bh},
		tap: func() {
			fn := spec.onConfirm
			u.with(func() { u.modal = nil })
			if fn != nil {
				fn()
			}
		}}
	sc.items = append(sc.items, confirm, cancel)
	return sc
}

// lockScene is the touch-lock cover: it eats every touch, dims the screen and
// says how to unlock.
func (c *sceneCtx) lockScene() *uiScene {
	sc := &uiScene{id: "lock"}
	sc.chrome = func(dc *drawCtx, ox, oy int) {
		m, th := c.m, dc.th
		dimCanvas(dc.p, m, 228)
		sz := c.dp(56)
		dc.p.Icon(IconTouchLock, Rect{m.W/2 - sz/2, m.H/2 - c.dp(60), sz, sz}, th.TextPrimary, 255, false)
		for i, ln := range m.Wrap(tsBody, c.t("touchlock.how"), m.FitRect(m.H/2+c.dp(10), c.dp(70), c.dp(20)).W, 3) {
			dc.p.TextAligned(m, Rect{0, m.H/2 + c.dp(14) + i*m.LineHeight(tsBody), m.W, m.LineHeight(tsBody)}, ln, tsBody, th.TextSecondary, AlignCenter)
		}
	}
	return sc
}

// ---- painting --------------------------------------------------------------

type renderState struct {
	layers    []uiLayer
	th        *Theme
	m         Metrics
	lang      string
	pressed   string
	now       uiTime
	indicator uint8
	pages     int
	page      int
	showPages bool
	toast     string
	toastDang bool
	toastA    uint8
}

func paintLayers(c *Canvas, scratch **Canvas, rs *renderState) {
	p := newPainter(c)
	dc := &drawCtx{p: p, m: rs.m, th: rs.th, pressed: rs.pressed, now: rs.now, lang: rs.lang}
	first := 0
	if cullHiddenLayers {
		first = firstVisibleLayer(rs.layers)
	}
	for i := first; i < len(rs.layers); i++ {
		l := &rs.layers[i]
		if l.scrim > 0 && i != first {
			t := time.Now()
			dimCanvas(p, rs.m, l.scrim)
			since(phScrim, t)
		}
		if l.clip && l.clipR <= 0 {
			continue
		}
		if l.ox == 0 && l.oy == 0 && !l.clip {
			drawScene(dc, l.sc, 0, 0, rs.indicator)
			continue
		}
		if *scratch == nil || (*scratch).Width != c.Width || (*scratch).Height != c.Height {
			*scratch = newCanvas(c.Width, c.Height)
		}
		s := *scratch
		t := time.Now()
		s.Clear(rs.th.Background)
		since(phScratch, t)
		sdc := *dc
		sdc.p = newPainter(s)
		drawScene(&sdc, l.sc, 0, 0, rs.indicator)
		t = time.Now()
		if l.clip {
			// Through the scratch canvas, so even a watch face that paints the
			// whole canvas itself stays inside the circle. The layers above it
			// in the same circle are drawn there too, then copied once: a
			// transparent one must not bring the scratch's background along.
			for i+1 < len(rs.layers) {
				n := &rs.layers[i+1]
				if !n.clip || n.clipX != l.clipX || n.clipY != l.clipY || n.clipR != l.clipR {
					break
				}
				drawScene(&sdc, n.sc, 0, 0, rs.indicator)
				i++
			}
			blitCircle(c, s, l.clipX, l.clipY, l.clipR)
		} else {
			blit(c, s, l.ox, l.oy)
		}
		since(phScratch, t)
	}
	if rs.showPages {
		drawPagination(dc, rs.m.W/2, rs.m.H-rs.m.dp(26), rs.page, rs.pages)
	}
	if rs.toast != "" {
		drawToast(dc, rs.toast, rs.toastDang, rs.toastA)
	}
}

// cullHiddenLayers is switched off by tests that compare against painting
// everything.
var cullHiddenLayers = true

// firstVisibleLayer is the lowest layer that has to be painted: a layer that
// sits at rest on the origin and fills its rectangle with the background hides
// everything beneath it, scrim included, so nothing under it is drawn. This
// is what keeps a sheet at rest from repainting the watch face below it.
func firstVisibleLayer(layers []uiLayer) int {
	for i := len(layers) - 1; i > 0; i-- {
		if l := &layers[i]; l.ox == 0 && l.oy == 0 && !l.clip && l.sc != nil && l.sc.opaque {
			return i
		}
	}
	return 0
}

// dimCanvas darkens the whole disc.
func dimCanvas(p *Painter, m Metrics, alpha uint8) {
	for y := 0; y < m.H; y++ {
		p.hspan(y, 0, m.W, RGB{0, 0, 0}, alpha)
	}
}

// blit copies src onto dst shifted by (ox, oy); pixels moved off the canvas are dropped.
func blit(dst, src *Canvas, ox, oy int) {
	x0, x1 := max(0, ox), min(dst.Width, ox+src.Width)
	if x1 <= x0 {
		return
	}
	for y := 0; y < src.Height; y++ {
		dy := y + oy
		if dy < 0 || dy >= dst.Height {
			continue
		}
		copy(dst.Pixels[(dy*dst.Width+x0)*3:(dy*dst.Width+x1)*3], src.Pixels[(y*src.Width+x0-ox)*3:(y*src.Width+x1-ox)*3])
	}
}

// ---- hit testing -----------------------------------------------------------

// hitScene returns the topmost interactive item of a scene at layer-local
// coordinates; scrolling items are only live inside the viewport.
func hitScene(sc *uiScene, x, y int) *uiItem {
	for i := len(sc.items) - 1; i >= 0; i-- {
		it := sc.items[i]
		if !it.interactive() || !it.r.Contains(x, y) {
			continue
		}
		if !it.fixed && !sc.vp.Empty() && !sc.vp.Contains(x, y) {
			continue
		}
		return it
	}
	return nil
}

// hitLayers finds what a touch at (x, y) lands on: the item, the layer it is
// in, and whether the touch was swallowed by a modal layer without an item.
func (u *WatchUIShell) hitLayers(x, y int) (it *uiItem, l *uiLayer) {
	w, h := u.displaySizeLocked()
	for i := len(u.layers) - 1; i >= 0; i-- {
		ly := &u.layers[i]
		if !ly.covers(x, y, w, h) {
			continue
		}
		if hit := hitScene(ly.sc, x-ly.ox, y-ly.oy); hit != nil {
			return hit, ly
		}
		if ly.modal || ly.sc.opaque {
			return nil, ly
		}
	}
	return nil, nil
}

// ---- mixes: animated toggle state -----------------------------------------

type mixState struct{ cur, target float64 }

// mixFor returns the displayed mix (0..1) of a two-state control, animating
// towards target when it changes.
func (u *WatchUIShell) mixFor(id string, target float64) float64 {
	if u.mixes == nil {
		u.mixes = map[string]*mixState{}
	}
	m := u.mixes[id]
	if m == nil {
		m = &mixState{cur: target, target: target}
		u.mixes[id] = m
		return target
	}
	if m.target != target {
		m.target = target
		u.anim.start("mix:"+id, u.clk(), m.cur, target, durToggle, easeOutCubic, func(v float64) { m.cur = v }, nil)
	}
	return m.cur
}

// ---- theme cache -----------------------------------------------------------

type themeSig struct {
	accent string
	scale  float64
	hc, rm bool
	ver    int
}

func (u *WatchUIShell) themeFor(cfg OSConfig) Theme {
	sig := themeSig{cfg.AccentColor, cfg.TextScale, cfg.HighContrast, cfg.UIReducedMotion, cfg.ThemeVersion}
	if u.themeOK && sig == u.themeSig {
		return u.theme
	}
	u.themeSig, u.themeOK = sig, true
	th := *themeFromConfig(cfg)
	if u.async.Load() {
		u.warmGridLocked(th)
	}
	return th
}

// warmGridLocked prepares the shaded icons of a theme in the background; a
// newer theme makes the one under way stop.
func (u *WatchUIShell) warmGridLocked(th Theme) {
	w, h := u.displaySizeLocked()
	gen := u.gridWarm.Add(1)
	go warmGrid(newMetrics(w, h, th.TextScale), th, func() bool { return u.gridWarm.Load() != gen })
}

// ---- toast -----------------------------------------------------------------

// toastLocked shows a transient message. Messages are plain text of the UI
// language; danger paints it as an error.
func (u *WatchUIShell) toastLocked(text string, danger bool) {
	u.toastText, u.toastDanger = text, danger
	u.toastUntil = u.now().Add(3 * time.Second)
	u.dirty = true
}

// ---- small helpers ---------------------------------------------------------

func (u *WatchUIShell) describeLayers() string {
	var parts []string
	for _, l := range u.layers {
		parts = append(parts, fmt.Sprintf("%s@%d,%d", l.name, l.ox, l.oy))
	}
	return strings.Join(parts, " ")
}
