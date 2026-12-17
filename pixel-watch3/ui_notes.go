//go:build linux

package main

import (
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"unicode/utf8"
)

// How notifications look. One that arrives and one that is opened are the same
// block: the app's round badge, where it comes from, who writes, the text. The
// block sits in the middle of the screen; a text too long for the screen starts
// near the top and scrolls. The list has the same badges on cards tinted with
// the colour of the app, the newest in the middle of the screen.

// appColours are the colours people know the common apps by; any other app
// gets one of the accents, always the same.
var appColours = []struct {
	name string
	col  RGB
}{
	{"whatsapp", RGB{0x25, 0xD3, 0x66}}, {"telegram", RGB{0x2A, 0xAB, 0xEE}}, {"signal", RGB{0x3A, 0x76, 0xF0}},
	{"gmail", RGB{0xEA, 0x43, 0x35}}, {"instagram", RGB{0xE1, 0x30, 0x6C}}, {"messenger", RGB{0x00, 0x84, 0xFF}},
	{"discord", RGB{0x58, 0x65, 0xF2}}, {"youtube", RGB{0xFF, 0x33, 0x33}}, {"spotify", RGB{0x1D, 0xB9, 0x54}},
	{"outkast", RGB{0xFF, 0x7A, 0x18}}, {"mialuna", RGB{0xF4, 0x72, 0xB6}}, {"roadstr", RGB{0x8B, 0x5C, 0xF6}},
	{"simplex", RGB{0x38, 0xBD, 0xF8}}, {"element", RGB{0x0D, 0xBD, 0x8B}}, {"calend", RGB{0x42, 0x85, 0xF4}},
}

func appColour(name string) RGB {
	low := strings.ToLower(name)
	for _, a := range appColours {
		if strings.Contains(low, a.name) {
			return a.col
		}
	}
	h := fnv.New32a()
	h.Write([]byte(low))
	return accentPresets[int(h.Sum32()%uint32(len(accentPresets)-1))].RGB() // the last one is grey
}

// alertBadge is the badge of an alert: the picture of its kind, or the initial
// of the app that sent it, and the colour that goes with it.
func alertBadge(th *Theme, lang string, a CachedAlert) (icon IconID, letter string, col RGB) {
	switch a.Category {
	case "zap":
		return IconZap, "", th.Accent
	case "like":
		return IconHeart, "", colorRose
	case "comment", "mention":
		return IconComment, "", appColour(overlayAppName(lang, a))
	case "health":
		return IconHeartRate, "", th.Danger
	}
	app := overlayAppName(lang, a)
	if r, _ := utf8.DecodeRuneInString(app); r != utf8.RuneError && r > ' ' {
		return IconNone, firstLetter(app), appColour(app)
	}
	return IconNotifications, "", th.Accent
}

// readable lightens a colour until small text in it can be read on black.
func readable(col RGB) RGB {
	for t := 0.0; t <= 1; t += 0.05 {
		if c := mixRGB(col, RGB{255, 255, 255}, t); contrastRatio(c, RGB{}) >= 7 {
			return c
		}
	}
	return RGB{255, 255, 255}
}

// noteText is what a notification block says.
type noteText struct {
	icon   IconID
	letter string
	col    RGB
	meta   string // the app, and how long ago
	head   string
	body   string
}

// noteBlock lays a notification out as items between top and bottom, centred.
// fits is false when the text does not go in whole: then it was cut with an
// ellipsis, for a screen that cannot scroll.
func noteBlock(m Metrics, n noteText, top, bottom int) (items []*uiItem, fits bool) {
	// A short text can be larger.
	for _, ts := range []TextStyle{tsLabel, tsBody} {
		if items, fits = noteBlockIn(m, n, ts, top, bottom); fits {
			return items, true
		}
	}
	return items, false
}

func noteBlockIn(m Metrics, n noteText, body TextStyle, top, bottom int) (items []*uiItem, fits bool) {
	y0 := top
	// Where a line sits decides how wide it is on a round screen, and with it
	// how many lines there are: a few rounds settle both.
	for round := 0; round < 6; round++ {
		var end int
		items, end, fits = noteLines(m, n, body, y0, bottom)
		want := top + max(0, bottom-top-(end-y0))/2
		if want == y0 || !fits {
			break
		}
		y0 = want
	}
	return items, fits
}

func noteLines(m Metrics, n noteText, body TextStyle, y, bottom int) (items []*uiItem, end int, fits bool) {
	d := m.dp(noteBadge)
	items = append(items, &uiItem{kind: kBadge, r: Rect{m.W/2 - d/2, y, d, d}, icon: n.icon, value: n.letter, col: n.col})
	y += d + m.dp(5)
	fits = true
	line := func(ts TextStyle, col RGB, text string, maxLines int) {
		if text == "" {
			return
		}
		limit := bottom
		if maxLines > 0 {
			limit = min(limit, y+maxLines*m.LineHeight(ts))
		}
		got := 0
		for _, ln := range wrapInCircle(m, ts, text, y, limit, m.dp(20)) {
			items = append(items, &uiItem{kind: kLine, r: ln.r, label: ln.text, ts: ts, col: col})
			y = ln.r.Bottom()
			got += len(strings.Join(strings.Fields(ln.text), ""))
		}
		if got < len(strings.Join(strings.Fields(text), "")) {
			fits = false
		}
	}
	line(tsCaption, readable(n.col), n.meta, 1)
	line(tsTitle, RGB{}, n.head, 2)
	y += m.dp(4)
	line(body, RGB{}, n.body, 0)
	return items, y, fits
}

const noteBadge = 58 // dp, badge of a notification block

func drawBadge(dc *drawCtx, it *uiItem) {
	th := *dc.th
	th.Accent = it.col
	size := min(it.r.W, it.r.H) &^ 1
	drawDisc(dc, &th, it.r.CX(), it.r.CY(), size, it.icon, it.value, it.shade())
}

// shade is the opacity of an item that fades near the edge of the screen.
func (it *uiItem) shade() uint8 { return 255 - it.dim }

func drawLine(dc *drawCtx, it *uiItem) {
	col := it.col
	if col == (RGB{}) {
		col = dc.th.TextPrimary
	}
	dc.text(it.r, it.label, it.ts, mixRGB(dc.th.Background, col, float64(it.shade())/255), AlignCenter)
}

// ---- the list --------------------------------------------------------------

const (
	noteCardW = 376 // dp
	noteDot   = 48  // badge on a card
	notePad   = 18
)

// noteCard is a notification in the list.
func drawNote(dc *drawCtx, it *uiItem, pressed bool) {
	th, m, p := dc.th, dc.m, dc.p
	strong := 0.34
	if pressed {
		strong = 0.5
	}
	dim := func(c RGB) RGB { return mixRGB(th.Background, c, float64(it.shade())/255) }
	top, low := th.SurfaceElev, mixRGB(th.Surface, it.col, strong)
	if th.HighContrast {
		top, low = th.Surface, th.Surface
	}
	for contrastRatio(th.TextPrimary, low) < 7 && strong > 0.05 {
		strong -= 0.03
		low = mixRGB(th.Surface, it.col, strong)
	}
	p.FillRoundRectV(it.r, m.dp(34), dim(top), dim(low))
	pad, d := m.dp(notePad), m.dp(noteDot)
	x := it.r.X + pad
	badge := *it
	badge.r = Rect{x, it.r.Y + m.dp(14), d, d}
	drawBadge(dc, &badge)
	tx := x + d + m.dp(12)
	right := it.r.Right() - pad
	head := Rect{tx, it.r.Y + m.dp(12), right - tx, m.LineHeight(tsCaption)}
	if it.trailText != "" {
		w := m.TextWidth(tsCaption, it.trailText)
		p.TextAligned(m, Rect{right - w, head.Y, w, head.H}, it.trailText, tsCaption, dim(th.TextSecondary), AlignRight)
		head.W -= w + m.dp(8)
	}
	fit := func(r Rect, s string, ts TextStyle, col RGB) {
		if r.W < m.dp(30) {
			return
		}
		if m.TextWidth(ts, s) > r.W {
			s = m.Ellipsize(ts, s, r.W)
		}
		p.TextAligned(m, r, s, ts, dim(col), AlignLeft)
	}
	fit(head, it.sub, tsCaption, readable(it.col))
	fit(Rect{tx, head.Bottom(), right - tx, m.LineHeight(tsLabel)}, it.label, tsLabel, th.TextPrimary)
	y := noteBodyTop(m) + it.r.Y
	for _, ln := range it.lines {
		fit(Rect{x, y, right - x, m.LineHeight(tsBody)}, ln, tsBody, th.TextPrimary)
		y += m.LineHeight(tsBody)
	}
}

// noteBodyTop is where the text starts on a card, below the badge and the names.
func noteBodyTop(m Metrics) int {
	return max(m.dp(14+noteDot), m.dp(12)+m.LineHeight(tsCaption)+m.LineHeight(tsLabel)) + m.dp(6)
}

// notificationListScene is the notification centre: the newest in the middle of
// the screen, the others below it.
func (c *sceneCtx) notificationListScene() *uiScene {
	u, m := c.u, c.m
	alerts := c.d.alerts
	width := c.dp(noteCardW)
	sc := c.listSceneIn("notif", c.t("notif.title"), false, m.Screen(), func(b *listBuilder) {
		at := func(y float64) int { return int(math.Round(y - b.off)) }
		if len(alerts) == 0 {
			h := c.dp(200)
			r := m.FitRect((m.H-h)/2, h, c.dp(16))
			b.add(&uiItem{kind: kEmpty, r: r, icon: IconNotifications, label: c.t("notif.empty"), sub: c.t("notif.empty.hint")})
			return
		}
		for i := len(alerts) - 1; i >= 0; i-- { // newest first
			a := alerts[i]
			head := c.alertTitle(a)
			if a.Author != "" && a.Category != "" && !strings.Contains(head, a.Author) && a.PhoneID == 0 {
				head = joinNonEmpty(" · ", head, a.Author)
			}
			var lines []string
			if body := strings.TrimSpace(nonEmpty(a.Summary, a.Author)); body != head {
				lines = m.Wrap(tsBody, body, width-2*c.dp(notePad), 2)
			}
			h := noteBodyTop(m) + len(lines)*m.LineHeight(tsBody) + c.dp(16)
			if i == len(alerts)-1 {
				b.y = math.Max(float64(c.dp(98)), float64(m.H-h)/2)
				lh := m.LineHeight(tsLabel)
				title := m.FitRect(c.dp(40), lh, c.dp(8))
				title.Y = at(b.y) - lh - c.dp(8)
				b.add(&uiItem{kind: kTitle, r: title, label: c.t("notif.title")})
			}
			top := at(b.y)
			b.y += float64(h + c.dp(10))
			if top >= m.H || top+h <= 0 {
				continue
			}
			r, dim := noteSeat(m, top, h, width)
			icon, letter, col := alertBadge(c.th, c.lang, a)
			ts := a.Timestamp
			it := &uiItem{id: fmt.Sprintf("notif-%d", ts.UnixNano()), kind: kNote, enabled: true, r: r, dim: dim,
				icon: icon, value: letter, col: col, label: head, sub: nonEmpty(overlayAppName(c.lang, a), "Nostr"),
				trailText: ago(c.lang, ts, c.d.now), lines: lines}
			if it.id == u.navS.dismissID {
				it.r = it.r.Offset(int(u.navS.dismissDX), 0)
			}
			it.tap = func() { u.with(func() { u.navS.sheetRoute = fmt.Sprintf(routeNotifFmt, ts.UnixNano()) }) }
			it.dismiss = func() { u.dismissAlert(ts) }
			b.add(it)
		}
		// The end of the list: throw everything away, or close.
		b.gap(8)
		d := c.dp(68)
		y := at(b.y)
		b.y += float64(d + c.dp(110))
		b.add(&uiItem{id: "notif-clear", kind: kIconBtn, enabled: true, icon: IconTrash, label: c.t("notif.clear"),
			r: Rect{m.W/2 - d - c.dp(10), y, d, d}, tap: c.askClearAlerts})
		b.add(&uiItem{id: "notif-close", kind: kIconBtn, enabled: true, icon: IconChevronDown,
			r: Rect{m.W/2 + c.dp(10), y, d, d}, tap: func() { u.with(func() { u.closeSheetLocked(true) }) }})
	})
	sc.chrome, sc.noFades = nil, true // the title scrolls, the cards fade by themselves
	return sc
}

// noteSeat places a card of height h whose top is at y: narrower and fainter
// the closer it is to the round edge.
func noteSeat(m Metrics, y, h, width int) (Rect, uint8) {
	mid := float64(y) + float64(h)/2 - m.CY
	// Its middle has room, and near the edge a little more than that.
	near := math.Max(0, math.Abs(mid)+math.Min(float64(h)*0.2, (math.Abs(mid)-float64(m.dp(60)))*0.3))
	w := min(width, int(2*m.halfChord(near))-m.dp(12))
	w = max(w, m.dp(120))
	away := clampF((math.Abs(mid)-float64(m.dp(95)))/float64(m.dp(170)), 0, 1)
	return Rect{(m.W - w) / 2, y, w, h}, uint8(205 * away)
}

func (c *sceneCtx) askClearAlerts() {
	u := c.u
	u.with(func() {
		u.showModalLocked(&modalSpec{title: c.t("notif.clear.title"), body: c.t("notif.clear.body"), confirm: c.t("notif.clear"), cancel: c.t("common.cancel"), danger: true,
			onConfirm: func() {
				if u.rt != nil && u.rt.store != nil {
					_ = u.rt.store.ClearAlerts()
				}
				u.with(func() { u.dirty = true })
			}})
	})
}

// noteDetail is the opened notification: the block in the middle, or a list
// that scrolls when the text is longer than the screen. bottom is where the
// action buttons begin.
func (c *sceneCtx) noteDetail(a CachedAlert, bottom int) *uiScene {
	m := c.m
	app := overlayAppName(c.lang, a)
	n := noteText{meta: joinNonEmpty(" · ", app, ago(c.lang, a.Timestamp, c.d.now)), head: c.alertTitle(a), body: strings.TrimSpace(a.Summary)}
	n.icon, n.letter, n.col = alertBadge(c.th, c.lang, a)
	if a.Author != "" && a.Author != app && a.Author != n.head {
		n.head = joinNonEmpty(" · ", n.head, a.Author)
	}
	if n.body == n.head {
		n.body = ""
	}
	if a.Category == "zap" && a.VerificationStatus == "verified" {
		n.meta = joinNonEmpty(" · ", n.meta, c.t("notif.verified"))
	}
	vp := Rect{0, 0, m.W, bottom}
	top := c.dp(26)
	block, fits := noteBlock(m, n, top, bottom-c.dp(4))
	sc := c.listSceneIn("notif-detail", c.alertTitle(a), false, vp, func(b *listBuilder) {
		if fits {
			b.items = append(b.items, block...)
			return
		}
		// Too long: the names as above, then lines of one width that scroll.
		rest := n
		rest.body = ""
		names, end, _ := noteLines(m, rest, tsBody, top, m.H)
		for _, it := range names {
			it.r.Y -= int(math.Round(b.off))
			b.add(it)
		}
		b.y = float64(end)
		w := m.FitRect(c.dp(104), c.dp(40), c.dp(18)).W
		lh := m.LineHeight(tsBody)
		for _, ln := range m.Wrap(tsBody, n.body, w, 0) {
			if y := int(math.Round(b.y - b.off)); y < vp.Bottom() && y+lh > vp.Y {
				b.add(&uiItem{kind: kLine, r: Rect{(m.W - w) / 2, y, w, lh}, label: ln, ts: tsBody})
			}
			b.y += float64(lh)
		}
		b.gap(34)
	})
	sc.chrome = nil
	return sc
}
