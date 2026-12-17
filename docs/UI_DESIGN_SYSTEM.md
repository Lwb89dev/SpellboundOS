# SpellboundOS native UI — design system

The watch UI is drawn by the Go program itself into the 456×456 (or 408×408)
RGB canvas. There is no browser, WebView, Qt or Android runtime. This page
describes how the pieces fit; the others cover [navigation](UI_NAVIGATION.md),
[gestures](UI_GESTURES.md), [theme](UI_THEME.md),
[accessibility](UI_ACCESSIBILITY.md), [performance](UI_PERFORMANCE.md) and the
[test matrix](UI_TEST_MATRIX.md). Screenshots of every screen at both sizes are
in [ui/gallery](ui/gallery/README.md).

## Layers

| Layer | Files | Job |
| --- | --- | --- |
| Theme | `ui_theme.go` | Immutable colour tokens, accent presets, contrast maths |
| Typography | `ui_typography.go`, `fonts/` | Inter subset (Regular/Medium/SemiBold/Bold), measure/wrap/ellipsize, 5×7 bitmap fallback |
| Painter | `ui_paint.go` | Anti-aliased fills (SDF), circular clip spans, icon rasteriser, scrims |
| Icons | `ui_icons.go` | Vector icon set on a 24×24 grid (strokes and arcs, no bitmaps) |
| Metrics | `ui_layout.go` | dp = size/456; `FitRect` narrows a rectangle to the circle chord |
| Components | `ui_components.go` | `uiItem` kinds (button, tile, row, slider, card, swatch, chip, progress, empty state, display…) |
| Scenes | `ui_scene.go`, `ui_screens.go`, `ui_quick_settings.go`, `ui_settings.go` | Build items for a route or sheet |
| Compositor | `ui_compose.go` | One layout pass → `[]uiLayer`; painting and hit-testing both use it |
| Gestures | `ui_gestures.go`, `ui_scroll.go`, `ui_input.go` | Pointer events, arena, scroll physics |
| Navigation | `ui_navigation.go` | Route stack, pager, shade, notification sheet, modal, back/home |
| Animation | `ui_animation.go` | Monotonic-clock tweens, reduced-motion aware |
| Shell | `ui_shell.go` | Frame loop, data snapshot, Nostr overlays, SpellboundFx, console setup |

## Rules that keep it honest

1. **Draw geometry is hit geometry.** A scene is a list of `uiItem`s with one
   rectangle each. The painter and the hit-tester read the same rectangle, so a
   control cannot be drawn in one place and respond in another, and an item
   scrolled out of the viewport cannot be tapped.
2. **Display independent.** Nothing uses pixel literals. Sizes are `dp`
   (`size/456`); rows near the top and bottom are narrowed with `FitRect` so no
   button touches the bezel. `TestEveryScreenFitsTheCircle` renders every screen
   at 456 and 408 and fails if content falls outside the circle.
3. **Components never read global colours.** They receive a `*Theme`. Changing
   the accent reaches every control on the next frame with no shared mutable
   colour state.
4. **State is never colour-only.** A toggle shows ON/OFF text and a check or
   knob position as well as the accent fill; pending shows a spinner;
   unavailable and error show text. `TestQuickSettingsTileOffStateIsNotColourOnly`.
5. **Real features only.** Every toggle reads its state back from the service
   it controls (haptics, Do Not Disturb, sensors, power config, console lock…).
   If a feature does not exist on the hardware yet (Bluetooth switch, AOD
   toggle, find-phone, wrist raise), it is not drawn.
6. **No work under the UI lock that can block.** Layout reads in-memory data
   only. Sysfs reads, storage writes and service calls run before or after the
   lock, or are queued.

## Components

| Kind | Use | Notes |
| --- | --- | --- |
| `kButton` | Pill action | primary (accent), neutral (surface), danger |
| `kIconBtn` | Round icon | back pill, media transport |
| `kTile` | Quick Settings toggle/action | five states: on, off, pending, unavailable, error |
| `kApp` | Launcher and settings home (`ui_grid.go`) | round disc, grey shading into the accent, name below; two fixed columns; shrinks near the round edge; discs are rendered once per size and theme, then copied |
| `kRow` | Settings row | icon badge, title, subtitle, switch or chevron or value |
| `kSlider` | Brightness, hue, saturation | thumb + track, coalesced updates |
| `kCard` | Plain card (Roadstr reports) | source badge, age, headline, body (max 2 lines), unread dot |
| `kNote` | Notification in the list | card tinted with the colour of the app, round badge, app, age, headline, body (max 2 lines); narrower and fainter near the edge |
| `kBadge`, `kLine` | Notification block (pop-up and opened notification) | badge, app, sender, text, centred on the screen; a long text scrolls when opened |
| `kSwatch` | Accent colour | selected = ring + check |
| `kChip` | Status | battery, link, DND |
| `kProgress` | Linear progress | media position |
| `kEmpty` | Empty / loading / error | icon, headline, hint |
| `kDisplay` | Large value + caption | clock app |
| `kPreview` | Live preview | accent picker |

## Adding a screen

1. Write a `func (c *sceneCtx) fooScene() *uiScene` that builds items with a
   `listBuilder` (scrolling content) or places fixed items by hand.
2. Register the route in `sceneForRoute` (or `settingsPages` for a Settings
   page) and add strings to `ui_strings.go` (English reference + Italian).
3. Add the screen to `gallerySteps` in `ui_gallery_test.go`; `TestEveryScreenFitsTheCircle`
   and `TestUIStringsComplete` pick it up.
