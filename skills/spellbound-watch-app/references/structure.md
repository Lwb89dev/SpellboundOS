# How an app is put together

Contents: [the repository](#the-repository) · [the seven parts](#the-seven-parts-of-the-code) ·
[states and screens](#states-and-screens) · [time](#time) · [storage](#storage) ·
[larger apps](#larger-apps) · [open source, in practice](#open-source-in-practice) ·
[structures that go wrong](#structures-that-go-wrong)

`sdk/template/` is all of this in fifty lines. Copy it and replace what is inside
the parts; keep the parts.

## The repository

One app, one public repository:

```text
counter/
├── app.c            the code
├── manifest.json    id, version, permissions: goes inside the module
├── listing.json     what people read before they install
├── README.md        what it does, what it stores, how to build it
├── LICENSE          the full text of the licence named in the manifest
├── third_party/     only if needed: each piece with its own licence
└── build/           never committed
```

Whoever clones it must be able to build the same app with the commands in the
README, without asking you for anything.

## The seven parts of the code

In this order, so that every app reads the same way:

| Part | Holds | Must not |
| --- | --- | --- |
| 1. Look | colours, sizes, limits, each named once | |
| 2. State | the few variables the app is about | hold what can be computed from the others |
| 3. Words | every text, one column per language | be scattered over the drawing code |
| 4. Storage | load with checks, save | trust what comes back |
| 5. Actions | functions that change the state, save, call `sb_redraw()` | draw |
| 6. Events | `sb_start`, `sb_event`: gesture → action | contain the logic itself |
| 7. Frame | `sb_frame`: the whole picture from the state | change the state, set timers, save |

The test of a good structure: `sb_frame()` can be called ten times in a row and
the picture is the same; and every change of the state can be found by reading
part 5 alone.

One action for each thing the wearer can do. Touch, crown and long press then
call the same action, and the limits are checked in one place.

## States and screens

Name the situations the app can be in, and let one variable say which:

```c
enum { READY, RUNNING, DONE };
static i32 state;
```

Not `is_running`, `is_done`, `has_started`: three flags make eight combinations,
of which five are bugs. In `sb_frame`, draw one function per state:

```c
void sb_frame(void) {
  sb_clear(BLACK);
  switch (state) {
    case READY: draw_ready(); break;
    case RUNNING: draw_running(); break;
    case DONE: draw_done(); break;
  }
}
```

The same goes for screens: a `screen` variable and one function each. Keep to
two, three at most, and show the way back on the screen itself: a swipe to the
right belongs to the system and closes the app.

## Time

- Keep **when something ends or began**, not how much is left. What is left is
  computed in the frame, so it is right after a pause and after a dropped frame.
- `sb_uptime()` for durations while the app is open, `sb_now()` for moments that
  must survive closing. A clock can be set back: limit the result.
- Ask for the next moment something visible changes: a clock with seconds wakes
  once a second (`sb_timer(left % 1000 + 1)`), an animation every 33 ms, a still
  picture never.
- On `SB_RESUME` look at the clock again: anything may have happened meanwhile.

## Storage

- Save in the action that changes the value, not in `SB_PAUSE`.
- One key per value, named after it. When a value changes meaning in a later
  version, use a new key, and read the old one once.
- After loading, check the range, as you would with a stranger's input. An older
  or newer version of your app may have written it.
- Settings and progress only. Tell in the README what you keep.

## Larger apps

Split at the seams of the parts, not by size: `state.h`, `words.h`, `draw.h`,
included by one `app.c`, so there is still one call to the compiler. Pictures
become C arrays in a generated header; commit the original picture and the
script that makes the header. Before you add a library, count the lines you
need from it: twenty lines of your own are better than a dependency.

## Open source, in practice

It is a condition for the catalogue, and a program checks what it can:

- **The licence** in `manifest.json` is a free one by its SPDX name (MIT, ISC,
  Apache-2.0, MPL-2.0, GPL-3.0-or-later, AGPL-3.0-or-later …) and `LICENSE` holds
  its text. "Source available" and "non-commercial" are not open source.
- **The repository** in `listing.json` is public before you publish, at an
  address git can clone without an account: the catalogue fetches from it.
- **All of the source** is there, for this version, in the app's own directory:
  tag the commit (`v1.0.0`) and make the release from it with `apps release`,
  which puts the commit into the signed events. The catalogue builds the app
  again from that commit and keeps a copy of the directory. No part comes only
  as a binary.
- **What you took from others** keeps its licence and its author's name, and the
  licences fit together. This includes fonts, pictures, sounds and code written
  by an agent from an example it had read.
- Do not hide anything: no minified or obfuscated code, no feature that the
  description leaves out.

## Structures that go wrong

| You see | It leads to | Do instead |
| --- | --- | --- |
| state changed in `sb_frame()` | different results with every redraw | an action |
| `sb_timer(33)` that never stops | an empty battery by noon | stop when nothing moves |
| `frames++` as a clock | wrong as soon as a frame drops | `sb_uptime()` |
| saving only on `SB_PAUSE` | loss when the watch stops the app | save in the action |
| `if (italian)` in twenty places | half translated screens | the table of words |
| a permission "for later" | the check refuses the app | add it with the feature |
| a menu to reach the main thing | nobody opens it twice | show the main thing first |
