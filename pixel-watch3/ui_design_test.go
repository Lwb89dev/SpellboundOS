//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThemeDefaultIsOutkastOrange(t *testing.T) {
	th := buildTheme(ThemeConfig{})
	if th.AccentHex != "#FF7A18" || th.Accent != (RGB{255, 122, 24}) || th.Accent != colorOrange {
		t.Fatalf("default accent = %s %+v, want #FF7A18", th.AccentHex, th.Accent)
	}
	if th.AccentName != "Outkast Orange" {
		t.Fatalf("default accent name %q", th.AccentName)
	}
	// The bright orange tile must take a dark foreground, not white.
	if th.OnAccent != (RGB{0, 0, 0}) {
		t.Fatalf("OnAccent on orange = %+v, want dark", th.OnAccent)
	}
	if th.Background != (RGB{}) || th.Surface != (RGB{0x15, 0x15, 0x17}) {
		t.Fatalf("surface tokens changed: %+v %+v", th.Background, th.Surface)
	}
}

func TestAccentPresetsAreValidAndReadable(t *testing.T) {
	if len(accentPresets) < 16 {
		t.Fatalf("only %d presets", len(accentPresets))
	}
	seen := map[string]bool{}
	for _, p := range accentPresets {
		c, err := parseHexColor(p.Hex)
		if err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		if seen[p.Hex] {
			t.Fatalf("duplicate preset %s", p.Hex)
		}
		seen[p.Hex] = true
		th := buildTheme(ThemeConfig{AccentHex: p.Hex})
		if th.Accent != c || th.AccentName != p.Name {
			t.Fatalf("%s: theme accent %+v name %q", p.Name, th.Accent, th.AccentName)
		}
		// Text on an accent-filled tile: WCAG AA for normal text.
		if r := contrastRatio(th.OnAccent, th.Accent); r < 4.5 {
			t.Errorf("%s: OnAccent contrast %.2f < 4.5", p.Name, r)
		}
		// The accent itself is a control on black: 3:1 for non-text.
		if r := contrastRatio(th.Accent, th.Background); r < 3 {
			t.Errorf("%s: accent on background %.2f < 3", p.Name, r)
		}
	}
	// Primary and secondary text on the surfaces they sit on.
	for _, hc := range []bool{false, true} {
		th := buildTheme(ThemeConfig{HighContrast: hc})
		for name, pair := range map[string][2]RGB{
			"primary/bg": {th.TextPrimary, th.Background}, "primary/surface": {th.TextPrimary, th.Surface},
			"secondary/bg": {th.TextSecondary, th.Background}, "secondary/surface": {th.TextSecondary, th.Surface},
			"secondary/elev": {th.TextSecondary, th.SurfaceElev},
		} {
			if r := contrastRatio(pair[0], pair[1]); r < 4.5 {
				t.Errorf("highContrast=%v %s: %.2f < 4.5", hc, name, r)
			}
		}
	}
}

func TestParseHexColor(t *testing.T) {
	ok := map[string]RGB{"#FF7A18": {255, 122, 24}, "ff7a18": {255, 122, 24}, "#f80": {255, 136, 0}, " #000000 ": {}}
	for in, want := range ok {
		if got, err := parseHexColor(in); err != nil || got != want {
			t.Errorf("parseHexColor(%q) = %+v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "#", "#12", "#12345", "#GGGGGG", "orange", "#FF7A18FF", "0x1234567"} {
		if _, err := parseHexColor(bad); err == nil {
			t.Errorf("parseHexColor(%q) accepted", bad)
		}
		if got := normalizeAccentHex(bad); got != defaultAccentHex {
			t.Errorf("normalizeAccentHex(%q) = %s", bad, got)
		}
	}
}

func TestOnAccentAlwaysReadableOnAnyColour(t *testing.T) {
	worst := 100.0
	for r := 0; r < 256; r += 5 {
		for g := 0; g < 256; g += 5 {
			for b := 0; b < 256; b += 5 {
				c := RGB{uint8(r), uint8(g), uint8(b)}
				if cr := contrastRatio(c, onAccentFor(c)); cr < worst {
					worst = cr
				}
			}
		}
	}
	if worst < 4.5 {
		t.Fatalf("a colour exists whose best foreground has only %.2f:1", worst)
	}
}

func TestConfigThemeMigrationAndFallbacks(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) *StateStore {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, configFileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return newStateStore(dir, "", newRingLog(16, ""))
	}

	// A config from before the redesign: no theme fields at all.
	old := write(`{"relay_urls":["wss://relay.example"],"active_brightness":42,"haptics_muted":true}`)
	cfg := old.Config()
	th := themeFromConfig(cfg)
	if th.AccentHex != defaultAccentHex || th.TextScale != 1 || cfg.ThemeVersion != themeVersion {
		t.Fatalf("legacy config did not get defaults: %+v theme=%s", cfg, th.AccentHex)
	}
	if cfg.ActiveBrightness != 42 || !cfg.HapticsMuted || len(cfg.RelayURLs) != 1 {
		t.Fatalf("legacy values lost: %+v", cfg)
	}

	// A malformed colour falls back; the rest survives.
	bad := write(`{"active_brightness":55,"accent_color":"not-a-colour","text_scale":99}`).Config()
	if bad.AccentColor != defaultAccentHex || bad.TextScale != maxTextScale || bad.ActiveBrightness != 55 {
		t.Fatalf("bad colour handling: %+v", bad)
	}

	// One field of the wrong type must not reset the others.
	mixed := write(`{"active_brightness":61,"accent_color":12345,"haptics_muted":true,"relay_urls":["wss://a"]}`).Config()
	if mixed.ActiveBrightness != 61 || !mixed.HapticsMuted || len(mixed.RelayURLs) != 1 || mixed.AccentColor != defaultAccentHex {
		t.Fatalf("mixed-type config: %+v", mixed)
	}

	// A theme version this build does not know: use the defaults, keep the rest.
	future := write(`{"active_brightness":70,"theme_version":99,"accent_color":"#22C55E","text_scale":1.3}`).Config()
	if themeFromConfig(future).AccentHex != defaultAccentHex || future.ActiveBrightness != 70 {
		t.Fatalf("future theme version: %+v", future)
	}
	if future.ThemeVersion != 99 || future.AccentColor != "#22C55E" {
		t.Fatalf("future fields were rewritten: %+v", future)
	}

	// A valid accent survives a save and a reload.
	st := write(`{}`)
	if _, err := st.UpdateConfig(func(c *OSConfig) error { c.AccentColor = "#8b5cf6"; c.TextScale = 1.15; return nil }); err != nil {
		t.Fatal(err)
	}
	reloaded := newStateStore(dir, "", newRingLog(16, "")).Config()
	if reloaded.AccentColor != "#8B5CF6" || reloaded.TextScale != 1.15 {
		t.Fatalf("accent did not survive reload: %+v", reloaded)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, configFileName))
	var generic map[string]any
	if json.Unmarshal(raw, &generic) != nil || generic["accent_color"] != "#8B5CF6" {
		t.Fatalf("config file: %s", raw)
	}
}

func TestBatterySaverDoesNotOverwriteStoredBrightness(t *testing.T) {
	cfg := defaultOSConfig()
	cfg.ActiveBrightness, cfg.DimBrightness = 90, 20
	cfg.BatterySaver = true
	pc := cfg.toPowerConfig()
	if pc.ActiveBrightness != batterySaverMaxActive || pc.DimBrightness != batterySaverMaxDim {
		t.Fatalf("saver caps not applied: %+v", pc)
	}
	if cfg.ActiveBrightness != 90 {
		t.Fatal("saver wrote into the stored config")
	}
	cfg.BatterySaver = false
	if pc := cfg.toPowerConfig(); pc.ActiveBrightness != 90 || pc.DimBrightness != 20 {
		t.Fatalf("saver off must restore stored values: %+v", pc)
	}
}

func testMetrics(size int) Metrics { return newMetrics(size, size, 1) }

func TestTypographyMeasuresWrapsAndKeepsEveryCharacter(t *testing.T) {
	m := testMetrics(456)
	if !textEngineInstance().ok {
		t.Fatal("embedded Inter failed to load")
	}
	if w := m.TextWidth(tsBody, "Hello"); w < 40 || w > 140 {
		t.Fatalf("implausible width %d", w)
	}
	if m.TextWidth(tsBody, "Hello world") <= m.TextWidth(tsBody, "Hello") {
		t.Fatal("width not monotonic")
	}
	// Weights differ.
	if m.TextWidth(TextStyle{WeightBold, 24, false}, "Settings") <= m.TextWidth(TextStyle{WeightRegular, 24, false}, "Settings") {
		t.Fatal("bold should be wider than regular")
	}
	// Tabular digits: every digit string of equal length has equal width.
	if a, b := m.TextWidth(tsClock, "1111"), m.TextWidth(tsClock, "0000"); a != b {
		t.Fatalf("tabular digits differ: %d vs %d", a, b)
	}
	if a, b := m.TextWidth(tsBody, "1111"), m.TextWidth(tsBody, "0000"); a == b {
		t.Log("proportional digits happen to match") // not an error: only tabular is guaranteed
	}

	// Lower case and accents are drawn, not upper-cased or blanked.
	c := newCanvas(456, 456)
	p := newPainter(c)
	ink := func(s string) int {
		c.Clear(colorBlack)
		p.Text(m, 40, 200, s, tsLabel, RGB{255, 255, 255})
		n := 0
		for i := 0; i < len(c.Pixels); i += 3 {
			if c.Pixels[i] > 0 {
				n++
			}
		}
		return n
	}
	for _, s := range []string{"perché è così", "Città · Électricité", "Ünïcödé ñ ç œ", "€ 12,50 — ok"} {
		if ink(s) < 200 {
			t.Errorf("%q drew almost nothing", s)
		}
		if strings.ContainsRune(s, '�') {
			t.Fatal("test string corrupted")
		}
	}
	if ink("é") == ink("e") {
		t.Error("é renders like e: accent lost")
	}
	// A character outside the subset must show a replacement glyph, not vanish.
	if ink("A😀B") <= ink("AB") {
		t.Error("an unsupported character disappeared silently")
	}

	// Wrapping respects the width and loses no words.
	text := "Perché il tuo zap da 21000 sats è arrivato esattamente come previsto dal relay"
	lines := m.Wrap(tsBody, text, 260, 0)
	if len(lines) < 3 {
		t.Fatalf("expected wrapping, got %v", lines)
	}
	for _, l := range lines {
		if m.TextWidth(tsBody, l) > 260 {
			t.Errorf("line %q is %d px", l, m.TextWidth(tsBody, l))
		}
	}
	if strings.Join(lines, " ") != text {
		t.Errorf("wrapping changed the text: %q", strings.Join(lines, " "))
	}
	// maxLines ends with an ellipsis and stays inside the width.
	short := m.Wrap(tsBody, text, 260, 2)
	if len(short) != 2 || !strings.HasSuffix(short[1], "…") || m.TextWidth(tsBody, short[1]) > 260 {
		t.Errorf("truncated wrap: %q", short)
	}
	// A single word wider than the line is split by character, not dropped.
	long := m.Wrap(tsBody, "Supercalifragilisticexpialidocious_Supercalifragilistic", 150, 0)
	if len(long) < 2 || strings.Join(long, "") != "Supercalifragilisticexpialidocious_Supercalifragilistic" {
		t.Errorf("long word: %q", long)
	}
	if e := m.Ellipsize(tsBody, "Mialuna Pink Accent Colour", 120); m.TextWidth(tsBody, e) > 120 || !strings.HasSuffix(e, "…") {
		t.Errorf("ellipsize: %q", e)
	}
}

func TestTypographyScalesWithDisplayAndTextSize(t *testing.T) {
	small, big := testMetrics(408), testMetrics(456)
	if small.TextWidth(tsLabel, "Brightness") >= big.TextWidth(tsLabel, "Brightness") {
		t.Fatal("408 px display should draw smaller text than 456 px")
	}
	large := newMetrics(456, 456, 1.3)
	if large.TextWidth(tsLabel, "Brightness") <= big.TextWidth(tsLabel, "Brightness") {
		t.Fatal("text scale 1.3 did not enlarge text")
	}
}

func TestBitmapFallbackStillDraws(t *testing.T) {
	e := textEngineInstance()
	e.mu.Lock()
	e.ok = false
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.ok = true; e.mu.Unlock() }()
	m := testMetrics(456)
	c := newCanvas(456, 456)
	newPainter(c).Text(m, 40, 200, "Recovery", tsLabel, RGB{255, 255, 255})
	n := 0
	for i := 0; i < len(c.Pixels); i += 3 {
		if c.Pixels[i] > 0 {
			n++
		}
	}
	if n < 100 || m.TextWidth(tsLabel, "Recovery") < 50 {
		t.Fatalf("bitmap fallback drew %d px, width %d", n, m.TextWidth(tsLabel, "Recovery"))
	}
}

func TestMetricsCircleGeometry(t *testing.T) {
	for _, size := range []int{456, 408} {
		m := testMetrics(size)
		// Every rect FitRect returns stays inside the visible circle.
		for y := m.SafeTop(); y+40 < m.SafeBottom(); y += 17 {
			r := m.FitRect(y, 40, 6)
			if r.Empty() {
				continue
			}
			for _, pt := range [][2]float64{{float64(r.X), float64(r.Y)}, {float64(r.Right()), float64(r.Y)}, {float64(r.X), float64(r.Bottom())}, {float64(r.Right()), float64(r.Bottom())}} {
				dx, dy := pt[0]-m.CX, pt[1]-m.CY
				if dx*dx+dy*dy > m.R*m.R {
					t.Fatalf("size %d: corner (%v,%v) of %+v leaves the circle", size, pt[0], pt[1], r)
				}
			}
		}
		if m.dp(24) != int(24*float64(size)/456+0.5) {
			t.Fatalf("dp scaling wrong at %d", size)
		}
	}
}

// A rounded rectangle whose width equals its diameter is a disc: both halves
// must be drawn (the right half once went missing).
func TestFillRoundRectFullCircleIsSymmetric(t *testing.T) {
	c := newCanvas(200, 200)
	p := newPainter(c)
	p.FillRoundRect(Rect{60, 60, 48, 48}, 24, RGB{255, 255, 255}, 255)
	for dy := -20; dy <= 20; dy += 5 {
		l, r := c.PixelAt(84-18, 84+dy), c.PixelAt(84+17, 84+dy)
		if dy*dy+18*18 < 22*22 && (l.R < 200 || r.R < 200) {
			t.Fatalf("disc asymmetric at dy=%d: left=%v right=%v", dy, l, r)
		}
	}
}
