# SpellboundOS native UI — navigation

One controller (`ui_navigation.go`) owns every transition. Screens never switch
themselves; they ask the controller to push, pop, open a sheet or go Home.

## Map

```
                   ┌────────────────────────┐
   pull down from  │  Quick Settings shade  │
   the top edge ─▶ │  toggles, brightness,  │
                   │  Settings shortcut     │
                   └──────────┬─────────────┘
                              │
 Home pager (swipe sideways)  │
 ┌────────┬────────┬────────┬─┴──────┬────────┐
 │  Face  │ Health │Workout │ Music  │ Roadstr│  … tiles chosen in Settings → Tiles
 └────────┴────────┴────────┴────────┴────────┘
                              │
                   ┌──────────┴─────────────┐
   pull up from    │  Notification centre   │
   the bottom ──▶  │  cards, detail, clear  │
                   └────────────────────────┘

 Crown press from Home → Launcher → Clock, Workouts, Health, Music,
 Roadstr, Watch faces, Flashlight, Settings, then installed apps, always in
 the same order
 Crown held → Workouts: every exercise type, one tap to start.
```

* **Home** is page 0 of the pager: the active watch face (the existing
  SpellboundFx and AOD faces are unchanged).
* **The pager is a ring.** Swiping on past the last page lands on the first, and
  swiping back from the first lands on the last, so the pages never run out
  under the finger (`TestPagerReleaseKeepsWhatIsOnScreenWhereItIs`).
* **Tiles** are pages 1…n. Which exist, and in what order, is configurable and
  persisted (`OSConfig.TilesOff` lists the ones switched off). A tile that has no data shows an empty state
  that says what to enable, not a blank screen.
* **Measure now.** The heart tile and the Health app carry a "Measure now"
  button (shown when the heart sensor is on). It looks for the wrist, then
  measures for 30 s while the screen stays lit and the button counts the seconds
  down; the answer is a short toast (the value, "No wrist found", "Keep still,
  retry", "Weak signal", "Sensor busy"). On the cradle it answers "no wrist"
  after 5 s. Console: `sensors hr-now`.
* **Shade and notification centre** start from a 96 dp band at the top or
  bottom of Home. They follow the finger (interactive) and settle open or
  closed on release by position and velocity.
* **Routes** are strings: `launcher`, `settings`, `settings/<page>`,
  `settings/accent`, `settings/pair` (Pair phone: it also comes up by itself
  when a phone shows a number to compare), `app/<name>`, `power`. The stack survives screen-off and
  app switches; apps keep running when you leave them (workout, media, nav).

## Back and Home

| Input | Behaviour |
| --- | --- |
| Side/power button, short | Back: closes the modal, else the sheet, else pops one route, else returns to page 0 |
| Side/power button, long | Home (clears modal and sheets) |
| Crown press | Home; from Home opens the app launcher (held: the exercise menu). The PMIC reports it as KEY_POWER on `qpnp_pon`; the side button is KEY_VOLUMEDOWN (pon_resin), measured 2026-12-12 |
| Crown held | The exercise menu (Workouts), from anywhere |
| Swipe right on any screen above Home | Interactive back: the screen follows the finger and commits past a third of the width or a fast flick; inside a notification detail it returns to the list |
| Back pill (bottom) | Back |
| Screen turns off | Gesture cancelled, animations finished, modal/lock/sheets cleared, flashlight off |

Back **never** leaves a half state: `TestBackClosesModalBeforeScreen`,
`TestButtonsBackHomeAndLauncher`, `TestScreenOffReconcilesTransientState`.

## Confirmations

Power off and reboot (Power screen and Quick Settings tile) always go through a
modal with the action in danger colour and a Cancel. Back dismisses the modal
first. Clearing all notifications also asks. **Turning auto sleep off asks too**
(tile and Settings switch: "Keep the watch awake?"): a day without it halved the
battery. Turning it on does not ask, and it switches itself back on after an
hour and at boot (`power.go`, `ensureAutoSleepAtBoot`).

## CLI

```
ui status                 # route, sheet, page, scroll, modal, accent
ui screen <name>          # open a route (home, launcher, settings, workout, …)
ui render                 # force a frame
input inject tap|swipe|down|move|up|drag|button|crown ...
```

`input inject drag 228 20 228 300 200` pulls the shade with synthetic
timestamps, so gestures can be checked on the watch without a touchscreen tool.
