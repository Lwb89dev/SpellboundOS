//go:build linux

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dev.spellboundfit/watch/watchapps"
)

// Installed apps on the screen. The sandbox (package watchapps) runs the app on
// its own goroutine and hands over frames as lists of drawing commands; the
// shell paints the last one like any other screen, so the shade, notifications,
// calls and the way back work over an app without its help.

const (
	routeUserApp = routeApps + "x/" // + app id
	routeAppInfo = routeSettings + "/apps/"
	appLitMax    = 30 * time.Minute // after the last touch no app keeps the screen on
)

// userAppRoute is the id of the installed app a route shows, "" for any other screen.
func userAppRoute(route string) string {
	if id, ok := strings.CutPrefix(route, routeUserApp); ok {
		return id
	}
	return ""
}

// watchApps is the registry of the installed apps, read once in the background.
type watchApps struct {
	rt   *osRuntime
	once sync.Once
	mu   sync.Mutex
	reg  *watchapps.Registry
}

// registry opens the registry the first time: every app is verified then, which
// takes a while, so never call it under the UI lock.
func (a *watchApps) registry() (*watchapps.Registry, error) {
	a.once.Do(func() {
		dir, err := a.rt.store.StateDir()
		if err != nil {
			a.rt.logs.Log("warn", "apps", "no storage: %v", err)
			return
		}
		reg, err := watchapps.OpenRegistry(filepath.Join(dir, "apps"), atomicWriteFile)
		if err != nil {
			a.rt.logs.Log("warn", "apps", "skipped: %v", err)
		}
		a.mu.Lock()
		a.reg = reg
		a.mu.Unlock()
	})
	if reg := a.loaded(); reg != nil {
		return reg, nil
	}
	return nil, errors.New("app storage unavailable")
}

// loaded returns the registry if it is open already, nil otherwise.
func (a *watchApps) loaded() *watchapps.Registry {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reg
}

func (c *sceneCtx) installedApps() []watchapps.Installed {
	if c.u.rt == nil {
		return nil
	}
	if reg := c.u.rt.apps.loaded(); reg != nil {
		return reg.List()
	}
	return nil
}

// ---- the running app ----------------------------------------------------------

// runningApp is the app on screen. Its fields belong to the UI lock.
type runningApp struct {
	id      string
	app     *watchapps.App // nil while it loads
	err     error          // why it could not start or stopped
	closing bool
	paused  bool
	ended   bool
	ready   chan struct{} // closed when it has started, or failed to
	gone    chan struct{} // closed when its storage is saved
	touched uiTime
	lit     uiTime // the screen stays on until then
}

// syncAppLocked makes the running app follow the route on top: it starts when
// its screen opens, rests while the screen is dark or something covers it, and
// ends when its screen closes.
func (u *WatchUIShell) syncAppLocked() {
	want := userAppRoute(u.topRouteLocked())
	cur := u.app
	if cur != nil && !cur.closing && cur.id != want {
		cur.closing = true
		go cur.stop()
	}
	if want == "" {
		return
	}
	if cur == nil || cur.closing {
		next := &runningApp{id: want, ready: make(chan struct{}), gone: make(chan struct{}), touched: u.clk()}
		u.app = next
		go u.startApp(next, cur)
		return
	}
	if pause := u.appHiddenLocked(); cur.app != nil && pause != cur.paused {
		kind := int32(watchapps.EvResume)
		if pause {
			kind = watchapps.EvPause
			cur.lit = 0
		}
		if cur.app.Send(watchapps.Event{Kind: kind}) {
			cur.paused = pause
		}
	}
}

func (u *WatchUIShell) appHiddenLocked() bool {
	return u.appDark || u.data.aod || u.navS.sheetOpen || u.overlay.active && u.overlay.kind != "call"
}

// stop waits until the app has saved its storage. Not under the UI lock: the
// app may be asking the shell for something.
func (r *runningApp) stop() {
	<-r.ready
	if r.app != nil {
		r.app.Close()
	}
	close(r.gone)
}

// startApp loads and starts next, after the app before it has let go of its files.
func (u *WatchUIShell) startApp(next, before *runningApp) {
	if before != nil {
		<-before.gone
	}
	var app *watchapps.App
	reg, err := u.rt.apps.registry()
	if err == nil {
		var wasm []byte
		var kv *watchapps.Store
		if wasm, kv, err = reg.Load(next.id); err == nil {
			app, err = watchapps.Start(wasm, &appHost{u: u, run: next}, kv, func() { u.appChanged(next) })
		}
	}
	u.with(func() {
		next.app, next.err = app, err
		u.syncWorkoutLinkLocked()
	})
	close(next.ready)
	if err != nil {
		u.rt.logs.Log("warn", "apps", "%s: %v", next.id, err)
	} else if app.Ended() {
		u.appChanged(next) // it ended before the shell knew it
	}
}

// appChanged runs on the app's goroutine: a new frame is there, or it ended.
func (u *WatchUIShell) appChanged(r *runningApp) {
	u.mu.Lock()
	app := r.app
	u.mu.Unlock()
	if app == nil || !app.Ended() {
		u.requestDirty()
		return
	}
	u.mu.Lock()
	again := r.ended
	r.ended = true
	u.mu.Unlock()
	if again {
		return
	}
	err := app.Err()
	if err != nil {
		u.rt.logs.Log("warn", "apps", "%s stopped: %v", r.id, err)
	}
	u.with(func() {
		r.err = err
		if err == nil && !r.closing && u.topRouteLocked() == routeUserApp+r.id {
			u.popLocked(true) // it left by itself
		}
	})
}

// appLitLocked says whether the app on screen keeps it on.
func (u *WatchUIShell) appLitLocked() bool {
	r, now := u.app, u.clk()
	return r != nil && !r.closing && !r.paused && r.lit > now && now-r.touched < appLitMax
}

// sendAppLocked passes an event to the app on screen.
func (u *WatchUIShell) sendAppLocked(kind int, a, b float64) {
	if r := u.app; r != nil && !r.closing && r.app != nil {
		if r.paused && u.appDark && !u.screenIsOff() {
			// The touch that lit the screen comes before the loop has seen the
			// light: the app must wake first, or what it asks for is ignored.
			u.appDark = false
			u.syncAppLocked()
		}
		if r.paused {
			return
		}
		r.touched = u.clk()
		r.app.Send(watchapps.Event{Kind: int32(kind), A: int32(math.Round(a)), B: int32(math.Round(b))})
	}
}

// appUnits turns panel pixels into the units apps draw in.
func (u *WatchUIShell) appUnits(px float64) float64 {
	w, h := u.displaySizeLocked()
	return px * watchapps.ScreenUnits / float64(min(w, h))
}

// ---- what an app can reach ----------------------------------------------------

type appHost struct {
	u   *WatchUIShell
	run *runningApp
}

func (h *appHost) NowMillis() int64 { return h.u.now().UnixMilli() }

func (h *appHost) UTCOffsetMinutes() int {
	_, sec := h.u.localNow().Zone()
	return sec / 60
}

func (h *appHost) Language() string { return h.u.langSnapshot() }

func (h *appHost) Accent() uint32 {
	h.u.mu.Lock()
	defer h.u.mu.Unlock()
	c := h.u.theme.Accent
	return uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | 0xff
}

func (h *appHost) data() frameData {
	h.u.mu.Lock()
	defer h.u.mu.Unlock()
	return *h.u.data
}

func (h *appHost) Battery() int {
	if d := h.data(); d.power.Battery.Present {
		return d.power.Battery.Capacity
	}
	return -1
}

func (h *appHost) Steps() int {
	if d := h.data(); d.sensors.HasSteps {
		return int(d.sensors.Steps)
	}
	return -1
}

func (h *appHost) HeartRate() int {
	if d := h.data(); d.sensors.HasHeartRate {
		return int(d.sensors.HeartRateBPM)
	}
	return -1
}

func (h *appHost) Vibrate(kind int) {
	pattern, ok := map[int]HapticPattern{0: HapticTick, 1: HapticNavLeft, 2: HapticNavRight, 3: HapticNavArrive}[kind]
	if ok && h.u.rt.haptics != nil {
		go func() { _ = h.u.rt.haptics.Play(pattern, 0) }() // the pulses take longer than a frame
	}
}

func (h *appHost) StayLit(seconds int) {
	h.u.mu.Lock()
	defer h.u.mu.Unlock()
	h.run.lit = h.u.clk() + time.Duration(seconds)*time.Second
}

func (h *appHost) TextWidth(size, style int, text string) float32 {
	h.u.mu.Lock()
	w, ht := h.u.displaySizeLocked()
	h.u.mu.Unlock()
	m := newMetrics(w, ht, 1)
	return float32(m.TextWidth(appTextStyle(size, uint8(style)), text)) * watchapps.ScreenUnits / float32(min(w, ht))
}

func (h *appHost) Log(text string) { h.u.rt.logs.Log("info", "app", "%s: %q", h.run.id, text) }

func (h *appHost) Random(b []byte) { _, _ = rand.Read(b) }

func (h *appHost) WorkoutStats() (watchapps.WorkoutSnapshot, int) {
	return h.u.phoneWorkoutSnapshot()
}

func (h *appHost) SendWorkoutCmd(cmd int) bool {
	return h.u.sendPhoneWorkoutCmd(cmd)
}

// ---- screens ------------------------------------------------------------------

func (c *sceneCtx) userAppScene(id string) *uiScene {
	u := c.u
	r := u.app
	if r == nil || r.id != id || r.err != nil || r.app == nil && r.closing {
		name, text := id, "app.x.loading"
		if reg := u.rt.apps.loaded(); reg != nil {
			in, ok := reg.Get(id)
			if ok {
				name = in.Manifest.DisplayName(c.lang)
			} else {
				text = "app.x.missing"
			}
		}
		if r != nil && r.id == id && r.err != nil {
			text = "app.x.stopped"
			if errors.Is(r.err, watchapps.ErrSlow) {
				text = "app.x.slow"
			}
		}
		return c.listScene("app-"+id, name, true, func(b *listBuilder) {
			b.row(c.dp(160), func(r Rect) *uiItem {
				return &uiItem{kind: kEmpty, r: r, icon: IconApps, label: c.t(text)}
			})
		})
	}
	sc := &uiScene{id: "app-" + id, opaque: true, app: true}
	if r.app == nil {
		return sc // loading takes a blink: no flash of text
	}
	ops := r.app.Frame()
	sc.chrome = func(dc *drawCtx, ox, oy int) { drawApp(dc, ops, ox, oy) }
	return sc
}

var appAligns = [4]Align{AlignLeft, AlignCenter, AlignRight, AlignCenter}

func appTextStyle(size int, style uint8) TextStyle {
	weight := [4]FontWeight{WeightRegular, WeightMedium, WeightSemiBold, WeightBold}[style&watchapps.StyleWeight]
	return TextStyle{Weight: weight, Size: float64(size), Tabular: style&watchapps.StyleTabular != 0}
}

// drawApp paints an app's frame. The text-size setting does not apply: the app
// laid its text out for these sizes.
func drawApp(dc *drawCtx, ops []watchapps.Op, ox, oy int) {
	p := dc.p.Clipped(Rect{ox, oy, dc.m.W, dc.m.H})
	m := newMetrics(dc.m.W, dc.m.H, 1)
	s := float64(min(dc.m.W, dc.m.H)) / watchapps.ScreenUnits
	x0, y0 := float64(ox), float64(oy)
	px := func(v float64) int { return int(math.Round(v)) }
	for i := range ops {
		op := &ops[i]
		col, alpha := RGB{uint8(op.Color >> 24), uint8(op.Color >> 16), uint8(op.Color >> 8)}, uint8(op.Color)
		var v [6]float64
		for j := range v {
			v[j] = float64(op.V[j])
		}
		switch op.Kind {
		case watchapps.OpClear:
			p.FillRoundRect(Rect{ox, oy, dc.m.W, dc.m.H}, 0, col, alpha)
		case watchapps.OpRect:
			l, t := px(x0+v[0]*s), px(y0+v[1]*s)
			p.FillRoundRect(Rect{l, t, px(x0+(v[0]+v[2])*s) - l, px(y0+(v[1]+v[3])*s) - t}, px(v[4]*s), col, alpha)
		case watchapps.OpCircle:
			p.FillCircle(x0+v[0]*s, y0+v[1]*s, v[2]*s, col, alpha)
		case watchapps.OpRing:
			from, to := v[4]/360, v[5]/360
			if to-from >= 1 {
				from, to = 0, 1
			} else {
				turn := math.Floor(from) // StrokeRing wants to start in the first turn
				from, to = from-turn, to-turn
			}
			if to > 1 { // across 12 o'clock: two arcs that meet there
				p.StrokeRing(x0+v[0]*s, y0+v[1]*s, v[2]*s, v[3]*s, from, 1, col, alpha, false)
				from, to = 0, to-1
			}
			p.StrokeRing(x0+v[0]*s, y0+v[1]*s, v[2]*s, v[3]*s, from, to, col, alpha, false)
		case watchapps.OpLine:
			p.Line(x0+v[0]*s, y0+v[1]*s, x0+v[2]*s, y0+v[3]*s, v[4]*s, col, alpha)
		case watchapps.OpText:
			ts := appTextStyle(int(op.Size), op.Style)
			x := x0 + v[0]*s
			switch appAligns[op.Style>>2&3] {
			case AlignCenter:
				x -= float64(m.TextWidth(ts, op.Text)) / 2
			case AlignRight:
				x -= float64(m.TextWidth(ts, op.Text))
			}
			p.TextAlpha(m, px(x), px(y0+v[1]*s+float64(m.CapHeight(ts))/2), op.Text, ts, col, alpha)
		case watchapps.OpImage:
			drawAppImage(p, op, x0+v[0]*s, y0+v[1]*s, s)
		}
	}
}

// drawAppImage scales an RGBA image by s, bilinearly on a smaller panel.
func drawAppImage(p *Painter, op *watchapps.Op, left, top, s float64) {
	x0, x1 := p.cols(left, left+float64(op.W)*s-1)
	y0, y1 := p.rows(top, top+float64(op.H)*s-1)
	at := func(x, y int) (r, g, b, a float64) {
		x, y = max(0, min(x, op.W-1)), max(0, min(y, op.H-1))
		q := op.Pix[(y*op.W+x)*4:]
		a = float64(q[3])
		return float64(q[0]) * a, float64(q[1]) * a, float64(q[2]) * a, a
	}
	for y := y0; y <= y1; y++ {
		sy := (float64(y)+0.5-top)/s - 0.5
		iy := math.Floor(sy)
		for x := x0; x <= x1; x++ {
			sx := (float64(x)+0.5-left)/s - 0.5
			ix := math.Floor(sx)
			var r, g, b, a float64
			for k := 0; k < 4; k++ {
				dx, dy := float64(k&1), float64(k>>1)
				w := (1 - math.Abs(sx-ix-dx)) * (1 - math.Abs(sy-iy-dy))
				if w <= 0 {
					continue
				}
				cr, cg, cb, ca := at(int(ix+dx), int(iy+dy))
				r, g, b, a = r+cr*w, g+cg*w, b+cb*w, a+ca*w
			}
			if a >= 0.5 {
				p.blend(x, y, RGB{uint8(r/a + 0.5), uint8(g/a + 0.5), uint8(b/a + 0.5)}, uint8(a+0.5))
			}
		}
	}
}

// ---- Settings -> Apps ---------------------------------------------------------

func (c *sceneCtx) pageApps(b *listBuilder) {
	apps := c.installedApps()
	if len(apps) == 0 {
		b.row(c.dp(160), func(r Rect) *uiItem {
			return &uiItem{kind: kEmpty, r: r, icon: IconApps, label: c.t("set.apps.none")}
		})
		return
	}
	for _, in := range apps {
		b.row(c.dp(72), func(r Rect) *uiItem {
			return c.navItem(routeAppInfo+in.Manifest.ID, IconApps, in.Manifest.DisplayName(c.lang), in.Manifest.Version, r)
		})
		b.gap(8)
	}
}

func (c *sceneCtx) appInfoScene(route string) *uiScene {
	u := c.u
	id := strings.TrimPrefix(route, routeAppInfo)
	var in watchapps.Installed
	ok := false
	if reg := u.rt.apps.loaded(); reg != nil {
		in, ok = reg.Get(id)
	}
	if !ok {
		return c.listScene(route, c.t("app.x.missing"), true, func(*listBuilder) {})
	}
	name := in.Manifest.DisplayName(c.lang)
	return c.listScene(route, name, true, func(b *listBuilder) {
		c.infoRow(b, c.t("set.apps.version"), in.Manifest.Version)
		c.infoRow(b, c.t("set.apps.size"), formatBytes(int64(in.Bytes)))
		var can []string
		for _, p := range in.Manifest.Permissions {
			can = append(can, c.t("perm."+string(p)))
		}
		if len(can) == 0 {
			can = []string{c.t("perm.none")}
		}
		c.note(b, c.t("set.apps.can")+" "+strings.Join(can, ", "))
		author := in.Author.Hex()
		c.note(b, c.t("set.apps.author")+" "+author[:8]+"…"+author[len(author)-8:])
		b.row(c.dp(72), func(r Rect) *uiItem {
			return &uiItem{id: "app-remove", kind: kRow, r: r, enabled: true, icon: IconTrash, label: c.t("set.apps.remove"), danger: true,
				tap: func() {
					u.with(func() {
						u.showModalLocked(&modalSpec{title: c.t("set.apps.remove"), body: fmt.Sprintf(c.t("set.apps.remove.body"), name),
							confirm: c.t("set.apps.remove"), cancel: c.t("common.cancel"), danger: true,
							onConfirm: func() { go u.removeApp(id) }})
					})
				}}
		})
	})
}

// ---- install and remove ---------------------------------------------------------

// closeApp ends app id if it is running and waits until its files are free.
func (u *WatchUIShell) closeApp(id string) {
	var r *runningApp
	u.with(func() {
		if u.app == nil || u.app.id != id {
			return
		}
		r = u.app
		if u.topRouteLocked() == routeUserApp+id {
			u.popLocked(false)
		}
	})
	if r != nil {
		<-r.gone
	}
}

func (u *WatchUIShell) removeApp(id string) {
	u.closeApp(id)
	reg, err := u.rt.apps.registry()
	if err == nil {
		err = reg.Remove(id)
	}
	u.with(func() {
		if err != nil {
			u.toastLocked(err.Error(), true)
			return
		}
		// Its launcher entry, its page in Settings and its screens go with it.
		keep := u.navS.stack[:0]
		for _, route := range u.navS.stack {
			if route != routeAppInfo+id && route != routeUserApp+id {
				keep = append(keep, route)
			}
		}
		u.navS.stack = keep
		u.toastLocked(tr(u.langLocked(), "set.apps.removed"), false)
	})
}

// installApp verifies a bundle, whoever brought it, and installs it.
func (u *WatchUIShell) installApp(bundle []byte) (watchapps.Installed, error) {
	ev, _, err := watchapps.DecodeBundle(bundle)
	if err != nil {
		return watchapps.Installed{}, err
	}
	if i := ev.Tags.Find("i"); len(i) > 1 {
		u.closeApp(i[1])
	}
	reg, err := u.rt.apps.registry()
	if err != nil {
		return watchapps.Installed{}, err
	}
	in, err := reg.Install(bundle)
	if err != nil {
		u.rt.logs.Log("warn", "apps", "not installed: %v", err)
		return in, err
	}
	u.rt.logs.Log("info", "apps", "installed %s %s", in.Manifest.ID, in.Manifest.Version)
	u.with(func() {
		u.toastLocked(fmt.Sprintf(tr(u.langLocked(), "app.x.installed"), in.Manifest.DisplayName(u.langLocked())), false)
	})
	return in, nil
}

// ---- the phone's store --------------------------------------------------------

const (
	// msgAppsQuery (phone to watch): u8 index of an installed app, by name.
	// msgAppsEntry answers it: u8 how many there are, u8 the index, and if there
	// is such an app its author's key (32 bytes), id, version and name, each text
	// with its length in front (u8). A name that does not fit is left empty.
	msgAppsQuery = 0x56
	msgAppsEntry = 0x57
	// msgAppRemove (phone to watch): the id of the app to remove, with its data.
	msgAppRemove = 0x58
)

// watchAppsSink is a device with installable apps.
type watchAppsSink interface {
	installedApp(index int) ([]byte, error)
	removeApp(id string) error
}

func (b *osWatchBridge) appRegistry() (*watchapps.Registry, error) {
	if b.rt == nil || b.rt.ui == nil || b.rt.apps == nil {
		return nil, errors.New("apps unavailable")
	}
	return b.rt.apps.registry()
}

func (b *osWatchBridge) installedApp(index int) ([]byte, error) {
	reg, err := b.appRegistry()
	if err != nil {
		return nil, err
	}
	list := reg.List()
	out := []byte{byte(len(list)), byte(index)}
	if index >= len(list) {
		return out, nil
	}
	in := list[index]
	out = append(out, in.Author[:]...)
	name := in.Manifest.DisplayName(b.rt.ui.langSnapshot())
	for _, s := range []string{in.Manifest.ID, in.Manifest.Version, name} {
		if len(out)+1+len(s) > maxPayload {
			s = ""
		}
		out = append(append(out, byte(len(s))), s...)
	}
	return out, nil
}

func (b *osWatchBridge) removeApp(id string) error {
	reg, err := b.appRegistry()
	if err != nil {
		return err
	}
	if _, ok := reg.Get(id); !ok {
		return fmt.Errorf("app %q is not installed", id)
	}
	b.rt.ui.closeApp(id)
	if err := reg.Remove(id); err != nil {
		return err
	}
	b.rt.logs.Log("info", "apps", "removed %s from the phone", id)
	b.rt.ui.requestDirty()
	return nil
}
