//go:build linux

package main

import (
	"math"
	"strings"
	"time"
)

// Components. A screen is built as a list of uiItems whose rectangles come from
// the layout pass; the same rectangles are drawn and hit-tested, so a control
// can only be touched where it is visible. Items carry data, not pixels: the
// draw switch below turns them into shapes with the active Theme.

type itemKind uint8

const (
	kText     itemKind = iota // static text, not interactive
	kButton                   // pill button
	kIconBtn                  // round icon button
	kTile                     // quick-settings toggle or action tile
	kRow                      // settings / list row
	kSlider                   // horizontal slider
	kCard                     // notification card
	kSwatch                   // colour swatch
	kChip                     // status chip
	kHeader                   // category header
	kDivider                  // section divider
	kProgress                 // progress bar
	kEmpty                    // empty / loading / error state
	kHandle                   // sheet drag handle
	kPreview                  // live preview block
	kDisplay                  // big centred value with a caption (label over sub)
	kHeart                    // the live heart of a running measurement, value (label) and caption (sub)
	kApp                      // a round shaded icon with its name under it (launcher, settings)
	kTitle                    // a screen title that scrolls with the content
	kNote                     // notification card in the list
	kLine                     // one centred line of text in its own style (ts, col)
	kBadge                    // round badge of the app a notification came from
)

// tileState is the life cycle of a toggle: confirmed on or off, a request in
// flight, hardware that is not there, or a request that failed.
type tileState uint8

const (
	tileOff tileState = iota
	tileOn
	tilePending
	tileUnavailable
	tileError
)

type trailKind uint8

const (
	trNone trailKind = iota
	trChevron
	trSwitch
	trValue
	trCheck
	trRadio
)

type uiItem struct {
	id       string
	kind     itemKind
	r        Rect
	enabled  bool
	label    string
	sub      string
	value    string
	lines    []string
	icon     IconID
	trail    trailKind
	on       bool
	state    tileState
	mix      float64 // 0 = off look, 1 = on look (animated)
	frac     float64 // slider / progress 0..1
	col      RGB
	danger   bool
	primary  bool // accent-filled button
	selected bool
	small    bool
	action   bool // an action tile (not a toggle)
	auto     bool // slider in adaptive mode

	trackL, trackR int // slider track extent

	ts        TextStyle // kLine
	dim       uint8     // how far an item has faded near the edge, 0 = not at all
	trailText string    // kNote: how long ago

	disc discLook // kApp: size and opacity at this scroll position

	fixed bool // does not scroll with the list

	tap     func()
	long    func()
	dismiss func()                         // horizontal swipe-away of a card
	slide   bool                           // the item is a slider: owns horizontal drags
	change  func(frac float64, final bool) // slider value changed by the finger
}

// drawCtx carries what every draw function needs.
type drawCtx struct {
	p       *Painter
	m       Metrics
	th      *Theme
	pressed string // id of the item under the finger
	now     uiTime
	lang    string
}

// ---- list builder ----------------------------------------------------------

// listBuilder lays rows out vertically in content space and places the visible
// ones on screen. Rows near the circle's edge are narrower, so nothing is ever
// clipped by the round bezel. Only rows that intersect the viewport become
// items; the rest just advance the cursor (the list is virtualised).
type listBuilder struct {
	m      Metrics
	th     *Theme
	vp     Rect    // viewport on screen
	off    float64 // scroll offset
	y      float64 // content cursor
	items  []*uiItem
	inset  int // padding kept from the circle edge
	margin int // extra horizontal padding inside the chord
	idSeq  int
}

func newListBuilder(m Metrics, th *Theme, vp Rect, off float64) *listBuilder {
	return &listBuilder{m: m, th: th, vp: vp, off: off, inset: m.dp(10), margin: m.dp(6)}
}

func (b *listBuilder) gap(dp float64) { b.y += float64(b.m.dp(dp)) }

// contentHeight is the total height of what has been added so far.
func (b *listBuilder) contentHeight() int { return int(math.Ceil(b.y)) }

// place reserves a row of height h and returns its screen rectangle clipped to
// the circle, or ok=false when it is outside the viewport.
func (b *listBuilder) place(h int) (Rect, bool) {
	top := float64(b.vp.Y) + b.y - b.off
	b.y += float64(h)
	y0 := int(math.Round(top))
	vis := Rect{0, y0, b.m.W, h}.Intersect(Rect{0, b.vp.Y, b.m.W, b.vp.H})
	if vis.Empty() {
		return Rect{}, false
	}
	fit := b.m.FitRect(vis.Y, vis.H, b.inset)
	if fit.Empty() {
		return Rect{}, false
	}
	fit = fit.Inset(b.margin)
	fit.Y, fit.H = y0, h // keep the full row height; the painter clips to the viewport
	return fit, fit.W > 0
}

func (b *listBuilder) add(it *uiItem) *uiItem {
	b.items = append(b.items, it)
	return it
}

// pair places two equal tiles side by side in one row.
func (b *listBuilder) pair(h int, gapDP float64, left, right func(r Rect) *uiItem) {
	r, ok := b.place(h)
	if !ok {
		return
	}
	gap := b.m.dp(gapDP)
	w := (r.W - gap) / 2
	if left != nil {
		b.add(left(Rect{r.X, r.Y, w, h}))
	}
	if right != nil {
		b.add(right(Rect{r.X + w + gap, r.Y, w, h}))
	}
}

// row places one full-width item.
func (b *listBuilder) row(h int, mk func(r Rect) *uiItem) *uiItem {
	r, ok := b.place(h)
	if !ok {
		return nil
	}
	return b.add(mk(r))
}

// header places a category header.
func (b *listBuilder) header(text string) {
	h := b.m.dp(38)
	b.row(h, func(r Rect) *uiItem { return &uiItem{kind: kHeader, r: r, label: text} })
}

func (b *listBuilder) divider() {
	b.row(b.m.dp(14), func(r Rect) *uiItem { return &uiItem{kind: kDivider, r: r} })
}

// hit returns the topmost enabled interactive item at (x, y).
func hitItem(items []*uiItem, x, y int) *uiItem {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.r.Contains(x, y) && it.interactive() {
			return it
		}
	}
	return nil
}

func (it *uiItem) interactive() bool {
	return it.enabled && (it.tap != nil || it.long != nil || it.slide || it.dismiss != nil)
}

// ---- drawing ---------------------------------------------------------------

func (dc *drawCtx) text(r Rect, s string, ts TextStyle, col RGB, al Align) {
	dc.p.TextAligned(dc.m, r, s, ts, col, al)
}

// pressedFill darkens or lightens a base fill while the finger is down.
func (dc *drawCtx) fill(base, pressed RGB, isPressed bool) RGB {
	if isPressed {
		return pressed
	}
	return base
}

func drawItem(dc *drawCtx, it *uiItem) {
	if it.kind < paintItemKinds {
		defer since(phItem0+paintPhase(it.kind), time.Now())
	}
	pressed := dc.pressed != "" && dc.pressed == it.id
	switch it.kind {
	case kText:
		if len(it.lines) > 0 {
			ts := tsBody
			if it.small {
				ts = tsCaption
			}
			lh := dc.m.LineHeight(ts)
			for i, ln := range it.lines {
				dc.text(Rect{it.r.X, it.r.Y + i*lh, it.r.W, lh}, ln, ts, dc.th.TextSecondary, AlignCenter)
			}
			break
		}
		ink := dc.th.TextSecondary
		if it.primary { // the text itself, not a note about it
			ink = dc.th.TextPrimary
		}
		dc.text(it.r, it.label, tsBody, ink, AlignCenter)
	case kHeader:
		dc.text(it.r.Inset(dc.m.dp(8)), it.label, tsCaption, dc.th.TextSecondary, AlignLeft)
	case kDivider:
		y := it.r.CY()
		dc.p.FillRect(Rect{it.r.X + dc.m.dp(12), y, it.r.W - dc.m.dp(24), max(1, dc.m.dp(1))}, dc.th.Border)
	case kButton:
		drawButton(dc, it, pressed)
	case kIconBtn:
		drawIconButton(dc, it, pressed)
	case kTile:
		drawTile(dc, it, pressed)
	case kRow:
		drawRow(dc, it, pressed)
	case kSlider:
		drawSlider(dc, it, pressed)
	case kCard:
		drawCard(dc, it, pressed)
	case kSwatch:
		drawSwatch(dc, it, pressed)
	case kChip:
		drawChip(dc, it)
	case kProgress:
		drawProgressBar(dc, it)
	case kEmpty:
		drawEmptyState(dc, it)
	case kHandle:
		w, h := dc.m.dp(56), max(4, dc.m.dp(6))
		dc.p.FillRoundRect(Rect{it.r.CX() - w/2, it.r.CY() - h/2, w, h}, h/2, dc.th.TextDisabled, 255)
	case kPreview:
		drawPreview(dc, it)
	case kDisplay:
		top := Rect{it.r.X, it.r.Y, it.r.W, it.r.H * 2 / 3}
		dc.text(top, it.label, tsDisplay, dc.th.TextPrimary, AlignCenter)
		dc.text(Rect{it.r.X, top.Bottom(), it.r.W, it.r.H - top.H}, it.sub, tsBody, dc.th.TextSecondary, AlignCenter)
	case kApp:
		drawGridApp(dc, it)
	case kNote:
		drawNote(dc, it, pressed)
	case kLine:
		drawLine(dc, it)
	case kBadge:
		drawBadge(dc, it)
	case kTitle:
		dc.text(it.r, dc.m.Ellipsize(tsLabel, it.label, it.r.W), tsLabel, dc.th.TextPrimary, AlignCenter)
	case kHeart:
		now := heartNow()
		look := liveHeartLook(dc.th, now)
		if look.live {
			markHeartBeating(now)
		}
		lh := dc.m.LineHeight(tsBody)
		size := min(it.r.W, (it.r.H-lh)*5/6) // room for the beat
		drawBigHeart(dc, it.r.CX(), it.r.Y+(it.r.H-lh)/2, size, look)
		dc.text(Rect{it.r.X, it.r.Bottom() - lh, it.r.W, lh}, it.sub, tsBody, dc.th.TextSecondary, AlignCenter)
	}
}

func disabledAlpha(it *uiItem) uint8 {
	if it.enabled {
		return 255
	}
	return 130
}

func drawButton(dc *drawCtx, it *uiItem, pressed bool) {
	th := dc.th
	fill, ink := th.SurfaceElev, th.TextPrimary
	pfill := th.SurfacePressed
	switch {
	case it.danger:
		fill, ink, pfill = th.Danger, RGB{0, 0, 0}, mixRGB(th.Danger, RGB{0, 0, 0}, 0.25)
	case it.primary:
		fill, ink, pfill = th.Accent, th.OnAccent, th.AccentPressed
	}
	if !it.enabled {
		fill, ink = th.Surface, th.TextDisabled
	}
	dc.p.FillRoundRect(it.r, it.r.H/2, dc.fill(fill, pfill, pressed && it.enabled), 255)
	if it.icon != IconNone && it.label == "" {
		sz := it.r.H * 5 / 9
		dc.p.Icon(it.icon, Rect{it.r.CX() - sz/2, it.r.CY() - sz/2, sz, sz}, ink, 255, false)
		return
	}
	ts := tsLabel
	if it.small {
		ts = tsBody
	}
	label := dc.m.Ellipsize(ts, it.label, it.r.W-dc.m.dp(28))
	if it.icon != IconNone {
		sz := dc.m.dp(28)
		w := dc.m.TextWidth(ts, label) + sz + dc.m.dp(8)
		x := it.r.CX() - w/2
		dc.p.Icon(it.icon, Rect{x, it.r.CY() - sz/2, sz, sz}, ink, 255, false)
		dc.p.TextAligned(dc.m, Rect{x + sz + dc.m.dp(8), it.r.Y, w, it.r.H}, label, ts, ink, AlignLeft)
		return
	}
	dc.text(it.r, label, ts, ink, AlignCenter)
}

func drawIconButton(dc *drawCtx, it *uiItem, pressed bool) {
	th := dc.th
	fill, ink, pfill := th.SurfaceElev, th.TextPrimary, th.SurfacePressed
	if it.primary {
		fill, ink, pfill = th.Accent, th.OnAccent, th.AccentPressed
	}
	if !it.enabled {
		fill, ink = th.Surface, th.TextDisabled
	}
	d := min(it.r.W, it.r.H)
	r := Rect{it.r.CX() - d/2, it.r.CY() - d/2, d, d}
	dc.p.FillRoundRect(r, d/2, dc.fill(fill, pfill, pressed && it.enabled), 255)
	if it.icon == IconNone && it.value != "" { // no picture for it: its first letter
		dc.text(r, it.value, tsLabel, ink, AlignCenter)
		return
	}
	sz := d * 11 / 20
	dc.p.Icon(it.icon, Rect{r.CX() - sz/2, r.CY() - sz/2, sz, sz}, ink, 255, it.selected)
}

// drawTile draws a Quick Settings tile. ON is accent-filled with a dark or
// light foreground chosen for contrast; OFF is a charcoal surface. State is
// never colour alone: the second line reads On/Off, a check marks ON, a
// spinner marks PENDING, and unavailable tiles are dimmed and say why.
func drawTile(dc *drawCtx, it *uiItem, pressed bool) {
	th, m := dc.th, dc.m
	off, on := th.SurfaceElev, th.Accent
	if pressed && it.enabled {
		off, on = th.SurfacePressed, th.AccentPressed
	}
	fill := lerpRGB(off, on, it.mix)
	ink := lerpRGB(th.TextPrimary, th.OnAccent, it.mix)
	sub := lerpRGB(th.TextSecondary, th.OnAccent, it.mix)
	switch it.state {
	case tileUnavailable:
		fill, ink, sub = th.Surface, th.TextDisabled, th.TextDisabled
	case tilePending:
		sub = th.TextSecondary
	}
	rad := min(it.r.H/2, m.dp(30))
	dc.p.FillRoundRect(it.r, rad, fill, 255)
	if it.state == tileError {
		// A short red edge: the request failed and the old state was restored.
		dc.p.FillRoundRect(Rect{it.r.X + rad, it.r.Bottom() - m.dp(5), it.r.W - 2*rad, m.dp(3)}, m.dp(1), th.Danger, 255)
	}
	pad := m.dp(14)
	isz := m.dp(30)
	ix, iy := it.r.X+pad, it.r.Y+m.dp(11)
	if it.state == tilePending {
		a := float64(dc.now.Milliseconds()%900) / 900
		dc.p.StrokeRing(float64(ix)+float64(isz)/2, float64(iy)+float64(isz)/2, float64(isz)/2, math.Max(2, float64(m.dp(3))), a, a+0.28, ink, 255, true)
	} else {
		dc.p.Icon(it.icon, Rect{ix, iy, isz, isz}, ink, 255, it.state == tileOn && !it.action)
	}
	if !it.action {
		state := tr(dc.lang, "state.off")
		if it.on {
			state = tr(dc.lang, "state.on")
		}
		if it.value != "" {
			state = it.value
		}
		if it.state == tileUnavailable {
			state = tr(dc.lang, "state.na")
		}
		sw := it.r.Right() - pad - (ix + isz + m.dp(6))
		dc.p.TextAligned(m, Rect{ix + isz + m.dp(6), iy, sw, isz}, m.Ellipsize(tsSmall, state, sw), tsSmall, sub, AlignRight)
	}
	lw := it.r.W - 2*pad
	label := m.Ellipsize(tsCaption, it.label, lw)
	dc.p.TextAligned(m, Rect{it.r.X + pad, it.r.Bottom() - m.dp(11) - m.dp(26), lw, m.dp(26)}, label, tsCaption, ink, AlignLeft)
}

func drawSwitch(dc *drawCtx, r Rect, mix float64, enabled bool) {
	th, m := dc.th, dc.m
	w, h := m.dp(58), m.dp(32)
	box := Rect{r.Right() - w, r.CY() - h/2, w, h}
	track := lerpRGB(th.SurfacePressed, th.Accent, mix)
	if !enabled {
		track = th.Surface
	}
	dc.p.FillRoundRect(box, h/2, track, 255)
	kr := float64(h)/2 - float64(m.dp(4))
	kx := float64(box.X) + float64(h)/2 + mix*float64(w-h)
	knob := lerpRGB(th.TextPrimary, th.OnAccent, 0)
	if !enabled {
		knob = th.TextDisabled
	}
	dc.p.FillCircle(kx, float64(box.CY()), kr, knob, 255)
	if mix > 0.5 { // a check in the knob: the state is not only a colour
		sz := int(kr * 1.3)
		dc.p.Icon(IconCheck, Rect{int(kx) - sz/2, box.CY() - sz/2, sz, sz}, th.Accent, uint8(255*(mix-0.5)*2), true)
	}
}

func drawRow(dc *drawCtx, it *uiItem, pressed bool) {
	th, m := dc.th, dc.m
	fill := th.Surface
	if it.selected {
		fill = th.AccentMuted
	}
	if pressed && it.enabled {
		fill = th.SurfacePressed
	}
	rad := min(it.r.H/2, m.dp(30))
	dc.p.FillRoundRect(it.r, rad, fill, 255)
	ink, sub := th.TextPrimary, th.TextSecondary
	if !it.enabled {
		ink, sub = th.TextDisabled, th.TextDisabled
	}
	if it.danger && it.enabled {
		ink = th.Danger
	}
	pad := m.dp(18)
	x := it.r.X + pad
	if it.icon != IconNone {
		d := m.dp(40)
		dc.p.FillRoundRect(Rect{x, it.r.CY() - d/2, d, d}, d/2, th.SurfaceElev, 255)
		isz := d * 11 / 20
		col := th.TextPrimary
		if it.danger {
			col = th.Danger
		}
		if !it.enabled {
			col = th.TextDisabled
		}
		dc.p.Icon(it.icon, Rect{x + (d-isz)/2, it.r.CY() - isz/2, isz, isz}, col, 255, false)
		x += d + m.dp(12)
	}
	right := it.r.Right() - pad
	switch it.trail {
	case trChevron:
		sz := m.dp(22)
		dc.p.Icon(IconChevronRight, Rect{right - sz, it.r.CY() - sz/2, sz, sz}, th.TextDisabled, 255, false)
		right -= sz + m.dp(6)
	case trSwitch:
		drawSwitch(dc, Rect{it.r.X, it.r.Y, it.r.W - pad, it.r.H}, it.mix, it.enabled)
		right -= m.dp(58) + m.dp(10)
	case trCheck:
		if it.selected {
			sz := m.dp(26)
			dc.p.Icon(IconCheck, Rect{right - sz, it.r.CY() - sz/2, sz, sz}, th.Accent, 255, true)
			right -= sz + m.dp(8)
		}
	case trRadio:
		d := m.dp(26)
		cx, cy := float64(right-d/2), float64(it.r.CY())
		dc.p.StrokeRing(cx, cy, float64(d)/2, float64(m.dp(3)), 0, 1, lerpColor(th.TextDisabled, th.Accent, it.selected), 255, false)
		if it.selected {
			dc.p.FillCircle(cx, cy, float64(d)/4, th.Accent, 255)
		}
		right -= d + m.dp(8)
	}
	if it.trail == trValue || it.value != "" {
		vw := min(m.TextWidth(tsBody, it.value), (it.r.W-pad*2)/2)
		if vw > 0 {
			dc.p.TextAligned(m, Rect{right - vw, it.r.Y, vw, it.r.H}, m.Ellipsize(tsBody, it.value, vw), tsBody, sub, AlignRight)
			right -= vw + m.dp(10)
		}
	}
	tw := right - x
	if tw <= 0 {
		return
	}
	if it.sub == "" {
		dc.p.TextAligned(m, Rect{x, it.r.Y, tw, it.r.H}, m.Ellipsize(tsLabel, it.label, tw), tsLabel, ink, AlignLeft)
		return
	}
	half := it.r.H / 2
	dc.p.TextAligned(m, Rect{x, it.r.Y + m.dp(6), tw, half - m.dp(2)}, m.Ellipsize(tsLabel, it.label, tw), tsLabel, ink, AlignLeft)
	dc.p.TextAligned(m, Rect{x, it.r.Y + half - m.dp(4), tw, half - m.dp(4)}, m.Ellipsize(tsCaption, it.sub, tw), tsCaption, sub, AlignLeft)
}

func lerpColor(a, b RGB, on bool) RGB {
	if on {
		return b
	}
	return a
}

// sliderGeometry is shared by layout (hit-testing) and drawing.
func sliderGeometry(m Metrics, r Rect, hasIcon bool, valueW int) (trackL, trackR int) {
	pad := m.dp(18)
	trackL = r.X + pad
	if hasIcon {
		trackL += m.dp(34) + m.dp(10)
	}
	trackR = r.Right() - pad
	if valueW > 0 {
		trackR -= valueW + m.dp(10)
	}
	return
}

func drawSlider(dc *drawCtx, it *uiItem, pressed bool) {
	th, m := dc.th, dc.m
	dc.p.FillRoundRect(it.r, min(it.r.H/2, m.dp(30)), th.Surface, 255)
	pad := m.dp(18)
	if it.icon != IconNone {
		sz := m.dp(34)
		dc.p.Icon(it.icon, Rect{it.r.X + pad, it.r.CY() - sz/2, sz, sz}, th.TextPrimary, 255, false)
	}
	if it.value != "" {
		vw := m.TextWidth(tsLabelNum, it.value)
		dc.p.TextAligned(m, Rect{it.r.Right() - pad - vw, it.r.Y, vw, it.r.H}, it.value, tsLabelNum, th.TextPrimary, AlignRight)
	}
	th2 := m.dp(14)
	track := Rect{it.trackL, it.r.CY() - th2/2, it.trackR - it.trackL, th2}
	dc.p.FillRoundRect(track, th2/2, th.SurfacePressed, 255)
	fillCol := th.Accent
	if it.auto {
		fillCol = mixRGB(th.Accent, th.SurfacePressed, 0.45) // adaptive: not a manual value
	}
	if !it.enabled {
		fillCol = th.TextDisabled
	}
	fx := track.X + int(math.Round(it.frac*float64(track.W)))
	if fw := fx - track.X; fw > 0 {
		dc.p.FillRoundRect(Rect{track.X, track.Y, max(fw, th2), th2}, th2/2, fillCol, 255)
	}
	tr := float64(m.dp(15))
	if pressed {
		tr += float64(m.dp(2))
	}
	thumbX := float64(min(max(fx, track.X+int(tr)-m.dp(2)), track.Right()-int(tr)+m.dp(2)))
	dc.p.FillCircle(thumbX, float64(track.CY()), tr, th.TextPrimary, 255)
	if it.auto {
		sz := int(tr * 1.2)
		dc.p.Icon(IconAutoBrightness, Rect{int(thumbX) - sz/2, track.CY() - sz/2, sz, sz}, th.Background, 255, false)
	}
}

func drawCard(dc *drawCtx, it *uiItem, pressed bool) {
	th, m := dc.th, dc.m
	fill := th.Surface
	if pressed {
		fill = th.SurfacePressed
	}
	dc.p.FillRoundRect(it.r, m.dp(26), fill, 255)
	pad := m.dp(16)
	x := it.r.X + pad
	d := m.dp(34)
	badge := th.SurfaceElev
	ink := th.TextPrimary
	if it.col != (RGB{}) {
		badge, ink = it.col, onAccentFor(it.col)
	}
	dc.p.FillRoundRect(Rect{x, it.r.Y + pad, d, d}, d/2, badge, 255)
	sz := d * 11 / 20
	dc.p.Icon(it.icon, Rect{x + (d-sz)/2, it.r.Y + pad + (d-sz)/2, sz, sz}, ink, 255, false)
	tx := x + d + m.dp(10)
	tw := it.r.Right() - pad - tx
	if it.value != "" { // time stamp, right aligned in the header line
		vw := m.TextWidth(tsSmall, it.value)
		dc.p.TextAligned(m, Rect{it.r.Right() - pad - vw, it.r.Y + pad, vw, d}, it.value, tsSmall, th.TextSecondary, AlignRight)
		tw -= vw + m.dp(8)
	}
	dc.p.TextAligned(m, Rect{tx, it.r.Y + pad, tw, d}, m.Ellipsize(tsCaption, it.sub, tw), tsCaption, th.TextSecondary, AlignLeft)
	if it.selected { // unread
		dc.p.FillCircle(float64(it.r.X+m.dp(8)), float64(it.r.Y+pad+d/2), float64(m.dp(4)), th.Accent, 255)
	}
	ly := it.r.Y + pad + d + m.dp(6)
	lh := m.LineHeight(tsBody)
	for i, ln := range it.lines {
		style, col := tsBody, th.TextPrimary
		if i == 0 && it.label != "" {
			style = tsLabel
		}
		dc.p.TextAligned(m, Rect{x, ly, it.r.W - 2*pad, lh}, ln, style, col, AlignLeft)
		ly += lh
	}
}

func drawSwatch(dc *drawCtx, it *uiItem, pressed bool) {
	d := min(it.r.W, it.r.H)
	cx, cy := float64(it.r.CX()), float64(it.r.CY())
	r := float64(d) / 2
	if pressed {
		r -= float64(dc.m.dp(2))
	}
	if it.selected {
		dc.p.StrokeRing(cx, cy, float64(d)/2, float64(dc.m.dp(4)), 0, 1, dc.th.TextPrimary, 255, false)
		r -= float64(dc.m.dp(7))
	}
	dc.p.FillCircle(cx, cy, r, it.col, 255)
	if it.selected {
		sz := int(r * 1.1)
		dc.p.Icon(IconCheck, Rect{int(cx) - sz/2, int(cy) - sz/2, sz, sz}, onAccentFor(it.col), 255, true)
	}
}

func drawChip(dc *drawCtx, it *uiItem) {
	th, m := dc.th, dc.m
	fill, ink := th.SurfaceElev, th.TextPrimary
	if it.danger {
		fill, ink = mixRGB(th.Surface, th.Danger, 0.3), th.Danger
	} else if it.on {
		fill, ink = th.AccentMuted, th.TextPrimary
	}
	dc.p.FillRoundRect(it.r, it.r.H/2, fill, 255)
	x := it.r.X + m.dp(12)
	if it.icon != IconNone {
		sz := it.r.H * 11 / 20
		col := ink
		if it.on {
			col = th.Accent
		}
		dc.p.Icon(it.icon, Rect{x, it.r.CY() - sz/2, sz, sz}, col, 255, false)
		x += sz + m.dp(6)
	}
	dc.p.TextAligned(m, Rect{x, it.r.Y, it.r.Right() - x - m.dp(10), it.r.H}, it.label, tsSmall, ink, AlignLeft)
}

func drawProgressBar(dc *drawCtx, it *uiItem) {
	h := max(6, dc.m.dp(10))
	r := Rect{it.r.X, it.r.CY() - h/2, it.r.W, h}
	dc.p.FillRoundRect(r, h/2, dc.th.SurfacePressed, 255)
	if w := int(math.Round(it.frac * float64(r.W))); w > 0 {
		dc.p.FillRoundRect(Rect{r.X, r.Y, max(w, h), h}, h/2, dc.th.Accent, 255)
	}
}

// drawEmptyState is the shared empty / loading / error block: an icon over one
// or two lines of text.
func drawEmptyState(dc *drawCtx, it *uiItem) {
	th, m := dc.th, dc.m
	col := th.TextDisabled
	if it.danger {
		col = th.Danger
	}
	sz := m.dp(54)
	dc.p.Icon(it.icon, Rect{it.r.CX() - sz/2, it.r.Y, sz, sz}, col, 255, false)
	y := it.r.Y + sz + m.dp(12)
	for _, ln := range m.Wrap(tsLabel, it.label, it.r.W, 2) {
		dc.p.TextAligned(m, Rect{it.r.X, y, it.r.W, m.LineHeight(tsLabel)}, ln, tsLabel, th.TextPrimary, AlignCenter)
		y += m.LineHeight(tsLabel)
	}
	for _, ln := range m.Wrap(tsCaption, it.sub, it.r.W, 3) {
		dc.p.TextAligned(m, Rect{it.r.X, y, it.r.W, m.LineHeight(tsCaption)}, ln, tsCaption, th.TextSecondary, AlignCenter)
		y += m.LineHeight(tsCaption)
	}
}

// drawPreview is the live sample on the accent page: an ON and an OFF switch,
// a button, a slider and a progress bar in the candidate theme.
func drawPreview(dc *drawCtx, it *uiItem) {
	th, m := dc.th, dc.m
	rowH := it.r.H / 3
	top := Rect{it.r.X, it.r.Y, it.r.W, rowH}
	// Row 1: ON switch, OFF switch.
	half := top.W / 2
	drawSwitch(dc, Rect{top.X, top.Y, half - m.dp(8), top.H}, 1, true)
	drawSwitch(dc, Rect{top.X + half, top.Y, half, top.H}, 0, true)
	// Row 2: accent button.
	mid := Rect{it.r.X, it.r.Y + rowH, it.r.W, rowH}
	btn := &uiItem{kind: kButton, r: mid.Inset(m.dp(3)), label: it.label, primary: true, enabled: true}
	drawButton(dc, btn, false)
	// Row 3: slider and progress.
	bot := Rect{it.r.X, it.r.Y + 2*rowH, it.r.W, rowH}
	pb := Rect{bot.X, bot.Y + bot.H/2 - m.dp(12), bot.W, m.dp(24)}
	dc.p.FillRoundRect(Rect{pb.X, pb.CY() - m.dp(5), pb.W, m.dp(10)}, m.dp(5), th.SurfacePressed, 255)
	dc.p.FillRoundRect(Rect{pb.X, pb.CY() - m.dp(5), pb.W * 62 / 100, m.dp(10)}, m.dp(5), th.Accent, 255)
	dc.p.FillCircle(float64(pb.X+pb.W*62/100), float64(pb.CY()), float64(m.dp(11)), th.TextPrimary, 255)
}

// ---- stand-alone chrome ----------------------------------------------------

// drawPagination draws the pagination indicator: small dots, the active one in
// the accent colour and slightly larger.
func drawPagination(dc *drawCtx, cx, y, active, total int) {
	if total <= 1 {
		return
	}
	sp := dc.m.dp(16)
	x0 := cx - (total-1)*sp/2
	for i := 0; i < total; i++ {
		r, col := float64(dc.m.dp(3)), dc.th.SurfacePressed
		if i == active {
			r, col = float64(dc.m.dp(4)), dc.th.Accent
		}
		dc.p.FillCircle(float64(x0+i*sp), float64(y), r, col, 255)
	}
}

// drawScrollIndicator draws a thin arc along the right edge of the circle.
func drawScrollIndicator(dc *drawCtx, frac, viewFrac float64, alpha uint8) {
	if alpha == 0 {
		return
	}
	m := dc.m
	span := 0.16                                         // total turn the track covers
	start := 0.25 - span/2                               // centred on 3 o'clock
	thumb := math.Max(0.025, span*math.Min(1, viewFrac)) // thumb length in turns
	pos := start + (span-thumb)*frac
	dc.p.StrokeRing(m.CX, m.CY, m.R+float64(m.dp(4)), float64(max(3, m.dp(4))), pos, pos+thumb, dc.th.TextSecondary, alpha, true)
}

// drawToast draws the transient message pill near the bottom.
// toastLines lays a message out: one line, or two when it is longer. The
// second line is above the first, where the round screen is wider.
func toastLines(m Metrics, text string) (lines []string, r Rect) {
	lineH, pad := m.LineHeight(tsCaption), m.dp(18)
	bottom := m.H - m.dp(58)
	h := m.dp(46)
	w := m.FitRect(m.H-m.dp(100), m.dp(48), m.dp(8)).W - 2*pad
	lines = []string{text}
	if m.TextWidth(tsCaption, text) > w {
		h += lineH
		w = m.FitRect(bottom-h+m.dp(8), h-m.dp(16), m.dp(8)).W - 2*pad
		lines = m.Wrap(tsCaption, text, w, 2)
	}
	widest := 0
	for _, ln := range lines {
		widest = max(widest, m.TextWidth(tsCaption, ln))
	}
	widest += 2 * pad
	return lines, Rect{m.W/2 - widest/2, bottom - h, widest, h}
}

func drawToast(dc *drawCtx, text string, danger bool, alpha uint8) {
	m, th := dc.m, dc.th
	lines, r := toastLines(m, text)
	fill := th.SurfaceElev
	ink := th.TextPrimary
	if danger {
		fill, ink = th.Danger, RGB{0, 0, 0}
	}
	radius := m.dp(23)
	dc.p.FillRoundRect(r.Inset(-m.dp(1)), radius+m.dp(1), th.Border, alpha/2)
	dc.p.FillRoundRect(r, radius, fill, alpha)
	lineH := m.LineHeight(tsCaption)
	y := r.CY() - lineH*(len(lines)-1)/2 + m.CapHeight(tsCaption)/2
	for _, ln := range lines {
		dc.p.TextAlpha(m, m.W/2-m.TextWidth(tsCaption, ln)/2, y, ln, tsCaption, ink, alpha)
		y += lineH
	}
}

func padLines(lines []string, n int) []string {
	for len(lines) < n {
		lines = append(lines, "")
	}
	return lines
}

// joinNonEmpty joins the non-empty parts with sep.
func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}
