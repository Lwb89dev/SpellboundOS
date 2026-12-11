# SpellboundOS native UI — theme

## Tokens

`Theme` (`ui_theme.go`) is an immutable struct built from the persisted
`ThemeConfig` (accent, text scale, reduced motion, high contrast). Components
read tokens, never `colorOrange`/`colorWhite`.

| Token | Role |
| --- | --- |
| `Accent`, `OnAccent` | Filled controls and the text on them (OnAccent is black or white, whichever has more contrast) |
| `AccentMuted` | Accent tinted into a surface: selected rows, chips |
| `AccentPressed` | Pressed state of accent controls |
| `Background` | OLED black |
| `Surface`, `SurfaceElev`, `SurfacePressed` | Cards, rows, tiles, modals |
| `TextPrimary`, `TextSecondary`, `TextDisabled` | Text ramp |
| `Border`, `Focus` | Hairlines and the selection ring |
| `Success`, `Warning`, `Danger` | Status; power-off and destructive actions use `Danger` |

The default accent is the Outkast orange `#FF7A18`. High contrast switches the
primary text to pure white, lifts secondary text (`#D4D4D8`) and disabled text
(`#9A9AA3`), draws borders at `#707078` and lightens surfaces slightly.

## Accent presets

Sixteen presets, each validated by `TestAccentPresetsAreValidAndReadable`
(parses, unique, `OnAccent` at least 4.5:1 on the accent, accent at least 3:1 on
OLED black):

Outkast Orange `#FF7A18` · Bitcoin Amber `#F7931A` · Sunset `#FF9F43` ·
Gold `#F9DB54` · Forest `#22C55E` · Emerald `#34D399` · Mint `#5EEAD4` ·
Cyan `#22D3EE` · Glacier `#38BDF8` · Electric Blue `#3B82F6` · Indigo `#6366F1` ·
Violet `#8B5CF6` · Lavender `#A78BFA` · Mialuna Pink `#F472B6` ·
Crimson `#FF4757` · Monochrome `#F5F5F7`.

Settings → Appearance → Accent colour shows the swatch grid, a hue slider for a
custom colour, and a **live preview** (a toggle on, a toggle off, a primary
button and a slider) that changes while you drag. The
preview is a short-lived override (`previewAccent`); only the release writes to
storage. Any text that must sit on the accent (`OnAccent`) is recomputed, so a
yellow or mint accent gets dark text. `TestOnAccentAlwaysReadableOnAnyColour`.

## Persistence and migration

Theme fields live inside `OSConfig` (`AccentColor`, `TextScale`,
`UIReducedMotion`, `HighContrast`, `ThemeVersion`). Loading an old
configuration that lacks them gives the default orange, scale 1.0 and no
accessibility switches; invalid values fall back to the default instead of
failing, and a `ThemeVersion` newer than this build understands is ignored
(defaults are used, the stored fields are left alone)
(`TestConfigThemeMigrationAndFallbacks`). Nothing else in the config is
touched by theme changes.

## Typography

Inter 4.0 (SIL OFL, notice in `fonts/OFL-Inter.txt`), subset to Latin plus the
symbols the UI uses, in four weights embedded with `go:embed` (about 24 KB each,
97 KB in all, `fonts/`). Styles:

| Style | Weight | Size at 456 |
| --- | --- | --- |
| `tsClock` | Bold | 100 |
| `tsDisplay` | Bold | 52 |
| `tsTitle` | SemiBold | 34 |
| `tsLabel` | Medium | 28 |
| `tsBody` | Regular | 24 |
| `tsCaption` | Regular | 20 |
| `tsSmall` | Medium | 18 |

Sizes scale with display (`size/456`) and with the text-size setting
(85 %–150 %). Text is measured, wrapped on word boundaries and ellipsized in the
same code path that draws it. **Kerning is not applied** (the rasteriser places
glyphs by advance width); at these sizes it is not visible, but it is a known
simplification. If a font fails to load the UI falls back to the 5×7 bitmap
font so the watch is never blank (`TestBitmapFallbackStillDraws`).
