//go:build linux

package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The theme engine. A Theme is an immutable snapshot of semantic colour tokens:
// components never read colorOrange or colorWhite, they ask the Theme they were
// given, so a change of accent reaches every control on the next frame without
// any shared mutable colour state (renderers keep using the snapshot they
// started with).

const (
	// themeVersion is the schema version of the theme fields in OSConfig.
	themeVersion = 1

	defaultAccentHex = "#FF7A18" // the OUTKAST orange
	defaultTextScale = 1.0
	minTextScale     = 0.85
	maxTextScale     = 1.5
)

// AccentPreset is a named accent colour offered by the watch.
type AccentPreset struct {
	Name string
	Hex  string
}

// RGB is the colour of the preset (presets are validated by tests).
func (p AccentPreset) RGB() RGB {
	c, _ := parseHexColor(p.Hex)
	return c
}

// accentPresets is the swatch grid of Settings → Appearance → Accent colour.
var accentPresets = []AccentPreset{
	{"Outkast Orange", "#FF7A18"},
	{"Bitcoin Amber", "#F7931A"},
	{"Sunset", "#FF9F43"},
	{"Gold", "#F9DB54"},
	{"Forest", "#22C55E"},
	{"Emerald", "#34D399"},
	{"Mint", "#5EEAD4"},
	{"Cyan", "#22D3EE"},
	{"Glacier", "#38BDF8"},
	{"Electric Blue", "#3B82F6"},
	{"Indigo", "#6366F1"},
	{"Violet", "#8B5CF6"},
	{"Lavender", "#A78BFA"},
	{"Mialuna Pink", "#F472B6"},
	{"Crimson", "#FF4757"},
	{"Monochrome", "#F5F5F7"},
}

// Theme holds every colour a component may use plus the accessibility switches
// that change geometry or timing. Treat it as read-only after buildTheme.
type Theme struct {
	Accent        RGB
	OnAccent      RGB // readable foreground for accent-filled surfaces
	AccentMuted   RGB // accent tinted into the surface: selected rows, chips
	AccentPressed RGB

	Background     RGB
	Surface        RGB
	SurfaceElev    RGB
	SurfacePressed RGB

	TextPrimary   RGB
	TextSecondary RGB
	TextDisabled  RGB

	Border RGB
	Focus  RGB

	Success RGB
	Warning RGB
	Danger  RGB

	TextScale     float64
	ReducedMotion bool
	HighContrast  bool

	AccentHex  string // canonical "#RRGGBB"
	AccentName string // preset name, or "Custom"
}

// ThemeConfig is the persisted part of the theme; it lives inside OSConfig.
type ThemeConfig struct {
	AccentHex     string
	TextScale     float64
	ReducedMotion bool
	HighContrast  bool
}

func rgbHex(c RGB) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// parseHexColor accepts "#RGB", "#RRGGBB", with or without the hash. It never
// guesses: anything else is an error so callers can fall back to a known value.
func parseHexColor(s string) (RGB, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	switch len(s) {
	case 3:
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	case 6:
	default:
		return RGB{}, fmt.Errorf("colour %q: want #RGB or #RRGGBB", s)
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return RGB{}, fmt.Errorf("colour %q: %w", s, err)
	}
	return RGB{uint8(v >> 16), uint8(v >> 8), uint8(v)}, nil
}

// normalizeAccentHex returns the canonical form of s, or the default accent
// when s is not a valid colour.
func normalizeAccentHex(s string) string {
	c, err := parseHexColor(s)
	if err != nil {
		return defaultAccentHex
	}
	return rgbHex(c)
}

func accentName(hex string) string {
	for _, p := range accentPresets {
		if strings.EqualFold(p.Hex, hex) {
			return p.Name
		}
	}
	return "Custom"
}

// accentText is the name of the colour hex in the language of the interface.
func accentText(lang, hex string) string {
	for i, p := range accentPresets {
		if strings.EqualFold(p.Hex, hex) {
			return tr(lang, fmt.Sprintf("accent.%d", i))
		}
	}
	return tr(lang, "accent.custom")
}

func clampTextScale(v float64) float64 {
	if math.IsNaN(v) || v == 0 {
		return defaultTextScale
	}
	return math.Min(maxTextScale, math.Max(minTextScale, v))
}

// ---- colour maths ----------------------------------------------------------

func srgbToLinear(v uint8) float64 {
	f := float64(v) / 255
	if f <= 0.04045 {
		return f / 12.92
	}
	return math.Pow((f+0.055)/1.055, 2.4)
}

// relativeLuminance is the WCAG 2.x relative luminance of c.
func relativeLuminance(c RGB) float64 {
	return 0.2126*srgbToLinear(c.R) + 0.7152*srgbToLinear(c.G) + 0.0722*srgbToLinear(c.B)
}

// contrastRatio is the WCAG contrast ratio between two colours, 1..21.
func contrastRatio(a, b RGB) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// mixRGB returns a*(1-t) + b*t per channel.
func mixRGB(a, b RGB, t float64) RGB {
	t = math.Max(0, math.Min(1, t))
	mix := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*(1-t) + float64(y)*t)) }
	return RGB{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B)}
}

// onAccentFor picks black or white, whichever reads better on the accent.
func onAccentFor(accent RGB) RGB {
	black, white := RGB{0, 0, 0}, RGB{255, 255, 255}
	if contrastRatio(accent, black) >= contrastRatio(accent, white) {
		return black
	}
	return white
}

// buildTheme derives a Theme from the persisted configuration. Any invalid
// value is replaced by its default, so it cannot fail.
func buildTheme(cfg ThemeConfig) *Theme {
	hex := normalizeAccentHex(cfg.AccentHex)
	accent, _ := parseHexColor(hex)
	t := &Theme{
		Background:     RGB{0x00, 0x00, 0x00},
		Surface:        RGB{0x15, 0x15, 0x17},
		SurfaceElev:    RGB{0x23, 0x23, 0x26},
		SurfacePressed: RGB{0x30, 0x30, 0x34},
		TextPrimary:    RGB{0xF5, 0xF5, 0xF7},
		TextSecondary:  RGB{0xA1, 0xA1, 0xAA},
		TextDisabled:   RGB{0x73, 0x73, 0x7D},
		Border:         RGB{0x2E, 0x2E, 0x33},
		Success:        RGB{0x34, 0xD3, 0x99},
		Warning:        RGB{0xF5, 0xA6, 0x23},
		Danger:         RGB{0xFF, 0x47, 0x57},
		TextScale:      clampTextScale(cfg.TextScale),
		ReducedMotion:  cfg.ReducedMotion,
		HighContrast:   cfg.HighContrast,
		AccentHex:      hex,
		AccentName:     accentName(hex),
	}
	if t.HighContrast {
		// Lift every secondary text and surface edge: pure white text, brighter
		// grey for secondary and disabled, visible borders.
		t.TextPrimary = RGB{0xFF, 0xFF, 0xFF}
		t.TextSecondary = RGB{0xD4, 0xD4, 0xD8}
		t.TextDisabled = RGB{0x9A, 0x9A, 0xA3}
		t.Border = RGB{0x70, 0x70, 0x78}
		t.Surface = RGB{0x1C, 0x1C, 0x1F}
	}
	t.Accent = accent
	t.OnAccent = onAccentFor(accent)
	t.AccentMuted = mixRGB(t.Surface, accent, 0.28)
	t.AccentPressed = mixRGB(accent, RGB{0, 0, 0}, 0.22)
	t.Focus = accent
	return t
}

// themeFromConfig reads the theme fields of an OSConfig.
func themeFromConfig(c OSConfig) *Theme {
	if c.ThemeVersion > themeVersion {
		// Written by a newer build: its fields may mean something else, so use
		// the defaults instead of guessing. normalize() leaves them untouched.
		return buildTheme(ThemeConfig{})
	}
	return buildTheme(ThemeConfig{
		AccentHex:     c.AccentColor,
		TextScale:     c.TextScale,
		ReducedMotion: c.UIReducedMotion,
		HighContrast:  c.HighContrast,
	})
}

// key identifies the visible content of a theme, to detect changes cheaply.
func (t *Theme) key() string {
	return fmt.Sprintf("%s|%.2f|%t|%t", t.AccentHex, t.TextScale, t.ReducedMotion, t.HighContrast)
}

// scaled multiplies a design-time pixel size by the text scale.
func (t *Theme) scaled(px int) int {
	return int(math.Round(float64(px) * t.TextScale))
}
