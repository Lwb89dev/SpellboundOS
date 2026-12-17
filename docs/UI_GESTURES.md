# SpellboundOS native UI — gestures

The old UI translated a finished touch into one of four coarse events (tap,
swipe up/down/left/right). The native UI consumes a continuous pointer stream:
`down`, `move`, `up`, `cancel`, each with a monotonic timestamp. Everything
interactive (shade pull, page swipe, list scroll, slider drag, card dismiss,
swipe-back) is built on it.

## Gesture arena (`ui_gestures.go`)

A touch starts **undecided**. It becomes a tap if released without leaving a
10 dp slop circle; a long press if held 500 ms inside it. Once it leaves the
slop the arena asks the active scene who wants it and assigns exactly one
owner for the rest of the touch:

| Owner | Wins when | Effect |
| --- | --- | --- |
| scroll | vertical drag over a scrollable list | list follows the finger, fling on release |
| page | horizontal drag on Home, or rightward drag on a screen above Home | pager follows the finger and snaps to the nearest page; above Home it is swipe-back |
| slider | touch-down on a slider thumb/track | value follows x; persists on release |
| shade | drag down from the top band of Home | Quick Settings follows the finger |
| notif | drag up from the bottom band of Home | notification centre follows the finger |
| dismiss | horizontal drag on a dismissable card, anywhere on an open notification, or on a notification pop-up | card (or the whole notification) slides, removed past the threshold; the side button goes back without deleting. A ringing call is never swiped away: Answer and Decline are buttons, and so is the ongoing-call screen (volume, mute, watch/phone, hang up) |
| ignore | touch that woke the screen, touch lock, modal outside its panel | swallowed; a tap outside a dialog, the crown, the side button or the screen going dark cancel the dialog (a pairing number is then refused) |

A drag never produces a tap on release; a long press suppresses the tap; moving
after a long press does not start a drag. Lost touches (`cancel`, screen off)
reset the arena. See `ui_gestures_test.go`.

## Scroll physics (`ui_scroll.go`)

* Direct manipulation: 1 px of finger = 1 px of content.
* Release velocity is smoothed over the last samples; a finger that rested
  90 ms before lifting releases with zero velocity (no accidental fling).
* Fling decays exponentially (rate 3.4 s⁻¹), stops below 14 px/s, capped at
  4200 px/s.
* Rubber band: up to 64 px beyond the ends with a resistance curve. A damped
  spring (17 s⁻¹, damping 0.62) brings the content back with one small bounce,
  and a fling that reaches an end carries up to 1500 px/s into the band. The
  spring is computed in closed form, so it is the same at any frame rate.
  Reduced motion: no bounce, a fling stops at the end.
* Content that shrinks (a notification is dismissed) re-clamps without a jump.

## Edge zones

The shade and notification centre start in a 96 dp band at the top and bottom
of Home. Anywhere else a vertical drag scrolls or does nothing — a drag over a
list never opens the shade by mistake.

## Waking and locking

* The touch that wakes the screen is swallowed (no accidental button press).
* **Touch lock** (Quick Settings tile) makes every touch a no-op and draws a
  dimmed cover with "Hold a button to unlock". A long button press unlocks.
  Turning the screen off clears the lock so the watch is never stuck.

## Crown

Rotation is **off by default**: the first units were far too sensitive. In
Settings → Buttons & crown the owner may pick Low / Normal / High. Rotation then only
scrolls the list under it; it never changes brightness, never navigates and
never wakes the screen. The normaliser (`ui_crown.go`) applies a dead zone,
drops leftovers on direction change, caps each event and caps pixels per second:

| Mode | px per detent | dead zone | max / event | max / second |
| --- | --- | --- | --- | --- |
| Low | 14 | 0.35 | 40 | 700 |
| Normal | 28 | 0.25 | 70 | 1100 |
| High | 48 | 0.20 | 110 | 1600 |

The numbers are first guesses chosen from the old complaints. **They have not
been tried on a wrist.** `docs/HARDWARE_SUPPORT_MATRIX.md` lists the crown as
hardware-verified for *events*, not for feel.
