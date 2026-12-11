# SpellboundOS native UI — accessibility

What the UI does for people who cannot rely on small text, colour, or fast
motion, and what it does not do yet.

## Switches (Settings → Appearance)

| Setting | Effect | Stored in |
| --- | --- | --- |
| Text size | 85 %, 100 %, 115 %, 130 %, 150 %. Scales every text style; layout re-wraps and rows grow, lists scroll. | `TextScale` |
| High contrast | Pure white primary text, lighter secondary/disabled text, visible borders, lighter surfaces. See [UI_THEME](UI_THEME.md). | `HighContrast` |
| Reduce motion | Every tween (screen transition, shade and modal open/close, toggle fade, press feedback) jumps to its end state; scrolling still follows the finger and flings normally. | `UIReducedMotion` |
| Language | English or Italian for every string in the native UI (`ui_strings.go`). | `Language` |
| 12/24 h | Clock format everywhere the time is shown. | `Clock12h` |

All of them apply on the next frame, survive reboot, and are covered by tests
(`TestSettingsPagesChangeRealState`, `TestReducedMotionSkipsTransitions`,
`TestConfigThemeMigrationAndFallbacks`).

## Rules the UI follows

* **Never colour alone.** A Quick Settings tile that is on shows the word "On",
  an accent fill and the filled variant of its icon; off shows "Off" on a
  charcoal tile; pending shows a progress indication; unavailable shows "N/A";
  a failed request shows a red edge. Switches show knob position
  and a check as well as colour. Unread notifications have a dot, not just a brighter card.
  (`TestQuickSettingsTileOffStateIsNotColourOnly`.)
* **Contrast.** Text on an accent-filled control is black or white, whichever
  has the higher WCAG ratio, and at least 4.5:1 for every preset. Primary text
  on OLED black is about 19:1. Accent as a control edge on black is at
  least 3:1 (`TestAccentPresetsAreValidAndReadable`,
  `TestOnAccentAlwaysReadableOnAnyColour`).
* **Touch targets.** Every interactive item is at least 36 dp in both
  directions (≈36 px at 456 px) and fully inside the circle; the test fails the
  build otherwise (`TestEveryScreenFitsTheCircle`). Most targets are much
  larger (Quick Settings tiles are 78 dp high and half the screen wide).
* **Text always fits.** Long text wraps on word boundaries, then ellipsizes;
  nothing is clipped by the bezel because rows are narrowed to the circle chord.
* **Gestures have a visible twin where it matters.** Back is a swipe, a pill
  and the side button; card dismissal is a swipe and a Dismiss button in the
  detail; Home is the crown. The exception is opening the shade and the
  notification centre, which are edge swipes only (see below).
* **Destructive actions ask.** Power off, restart, clear all, finish workout
  and reset watch faces use a modal with a clearly named action and a Cancel.
* **Haptics are optional.** Haptics and Do Not Disturb are toggles in the shade;
  Do Not Disturb keeps alerts in the centre but silences wake, buzz and the
  overlay (`TestDoNotDisturbKeepsAlertsButSilencesThem`).
* **Touch lock is escapable.** A long press of any button unlocks it, and the
  screen turning off clears it.

## Not done yet

* The Quick Settings shade and the notification centre open only by an edge
  swipe; no button opens them yet.
* No screen reader or spoken feedback (there is no TTS on the watch).
* No per-app text-size override and no bold-text switch separate from High
  contrast.
* The crown, which would help people who cannot swipe, is off by default
  because the first units were far too sensitive; it needs a wrist trial
  before the default can change ([UI_GESTURES](UI_GESTURES.md)).
* Contrast ratios are computed on the theme, not measured on the OLED panel;
  anti-aliasing and panel gamma can change the perceived contrast of thin
  strokes.
