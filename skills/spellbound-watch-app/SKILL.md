---
name: spellbound-watch-app
description: Structure, design, write, test, package and publish apps for SpellboundOS, the Google-free Linux system for the Pixel Watch 3. Apps are open source, use no Google Play Services or any other Google service, and are small WebAssembly modules drawn on a round 456-unit screen, published as signed NIP-82 events in the public catalogue and on Nostr relays. Use it whenever someone asks for a watch app, game, timer, tracker or tool for SpellboundOS or "the watch", wants to port one, gets an error from `spellbound apps check`, or wants to release or update a watch app, even if they never say WebAssembly, Nostr or SpellboundOS SDK.
license: MIT
---

# Build an app for SpellboundOS

You are writing for a disc 35 mm wide, worn by someone who looks at it for three
seconds, on a 450 mAh battery. A good app here does one thing, shows it at once
and works with one finger. Most of the quality comes from deciding what to leave
out.

## The two rules that are not negotiable

1. **Zero Google.** No Google Play Services, and no other Google service, library
   or file.
2. **Open source.** A free licence, and the whole source in a public repository.

An app that breaks either is not published, whatever else it does well. If a
request cannot be met within them, say so before writing code. Never look for a
way around the checks.

### Zero Google

The app must not depend on Google in any form. SpellboundOS exists so that a
watch works without Google; one app that calls home undoes that for its wearer.
The tool and the watch refuse such apps, but they only find known names, so the
responsibility is yours.

| Not allowed | Use instead |
| --- | --- |
| Google Maps, Places, Routes, Street View | OpenStreetMap data |
| Google Fonts, `gstatic`, Material icons fetched from Google | the watch's own text (Inter) and shapes you draw |
| Firebase, Analytics, Crashlytics, AdMob, any tracking | nothing: apps do not phone home |
| Google Play Services, Google sign-in, Play Store links | Nostr keys, NIP-82 publishing |
| Gemini, ML Kit, Google speech or translation | code inside the module |
| Libraries published by Google (`com.google.*`, `@google/*`, `github.com/google/*`, `firebase`, `googleapis`), also as a dependency of a dependency | a small open library, or the twenty lines you need |
| Links, images or documentation hosted by Google or YouTube | your repository, Blossom, any other host |

Apply it to the source, the dependencies, the build scripts, the README and the
listing. If the request needs a Google service ("show my Google Calendar"), say
so plainly and offer the nearest thing that does not. Never hide a name to get
past the check. The word "Google" in ordinary text is fine.

The rule is about what the app uses and ships. Open-source compilers are tools,
not dependencies: prefer stock LLVM, Rust or Zig.

### Open source

Settle it at the start: ask the user which licence (MIT if they have no wish) and
where the public repository will be. The licence goes into `manifest.json` by its
SPDX name and into `LICENSE` as text; the repository address goes into
`listing.json`. Everything needed to build the app is in its own directory of the
repository, including a copy of `spellbound.h`, and whatever you took from others
keeps its licence and author. The catalogue refuses an app without a free licence,
and it builds every app again from the commit the release names: if the bytes
differ from the signed file, it refuses that too.
Details: [references/structure.md](references/structure.md#open-source-in-practice).

## Before writing: can it be done today?

API level 1 gives an app: drawing, text, touch, crown, one timer, the clock,
language, accent colour, battery level, 256 KiB of private storage, randomness,
and with permission vibration, keeping the screen on, today's steps and the last
heart rate. API level 2 adds live workout figures from the phone (`workout_link`).

It does **not** give: network, phone data, position, maps, microphone, sound,
notifications, anything while the screen is off, other apps. There is no way
around this from inside an app. So:

- Alarms, reminders, "track my run", "notify me when", weather, messages: not
  possible yet. Tell the user before writing any code, and say what would be
  possible (a stopwatch that resumes from the clock; a note of the last result).
- A countdown works while it is on screen. Store the end time from `sb_now()`,
  so it is right when the app opens again; it cannot ring in between.

Do not invent functions. `sdk/spellbound.h` is the whole interface: read it
before the first line of code, it is short and every function is commented.

## Set up

You need the SpellboundOS repository (for `sdk/` and the tool), Go for building
the tool, and clang with wasm-ld (package `lld` in most distributions).

```sh
make pixel-watch3-host                                  # → build/pixel-watch3/spellbound
export SB=$PWD/build/pixel-watch3/spellbound SDK=$PWD/sdk
```

Ask before installing anything on the user's machine. If wasm-ld is missing,
`WASM_LD=/path/to/wasm-ld` points `sdk/build.sh` at another copy (the Android
NDK contains one).

Keep the app in its own repository:

```text
tides/
├── app.c            code
├── manifest.json    goes inside the module
├── listing.json     what people read before installing
├── README.md  LICENSE
└── build/           not committed
```

Start from a copy of `sdk/template/`: it has these files and the parts of the code
in their order. `sdk/examples/tea/` shows a countdown that survives closing,
`sdk/examples/breathe/` an animation and a clean pause. C is the tested way. For Rust or Zig
read [references/languages.md](references/languages.md).

## How an app runs

The watch calls three functions; between calls the app does not exist.

1. `sb_start()` once: load what you saved. No drawing here.
2. `sb_event(kind, a, b)` when something happens: change your state, then call
   `sb_redraw()` if the picture changed. No drawing here either.
3. `sb_frame()` when the watch wants the picture: draw all of it from your
   state, beginning with `sb_clear`. Change nothing here.

Keeping those apart is what makes an app predictable: the state changes in one
place, and a frame can be drawn at any moment.

- **Animate** by asking for the next step each time: `sb_timer(33)` in
  `SB_TIMER`, and `sb_redraw()`. Compute positions from `sb_uptime()`, never by
  counting frames, because frames get dropped. Stop the timer as soon as nothing
  moves: a still app costs nothing, a running timer costs battery.
- **Save when the value changes**, with `sb_kv_set`. It is cheap (the watch
  writes to flash at most every 5 s and when the app pauses).
- **`SB_PAUSE`** means nobody is looking, and it may be the last thing you hear.
  Timers stop by themselves and go on after `SB_RESUME`.
- **Time of day:** `sb_now()` is UTC; add `sb_utc_offset() * 60000`. For
  measuring use `sb_uptime()`, which never jumps.
- **Memory:** use static arrays. There is no `malloc`, and you rarely need one.
- There is no C library: no `printf`, no `math.h`. The header has `sb_itoa` and
  `sb_puts`. For sine and friends write a small table or polynomial, or use
  `__builtin_sqrtf`, `__builtin_floorf` and `__builtin_fabsf`, which are single
  WebAssembly instructions.
- If one event needs more than about 50 ms of work, split it over timers. At
  500 ms the watch stops the app.

## Structure

Read [references/structure.md](references/structure.md) before the first line of
code. In short, seven parts, always in this order: look, state, words, storage,
actions, events, frame. Actions are the only place where the state changes; the
frame only draws; one variable says which situation the app is in; texts live in
one table. Someone who knows one SpellboundOS app then finds their way in yours.

## Drawing for a round screen

Units are always 456 × 456 with the centre at (228, 228); the watch scales them.

- **Width shrinks away from the middle.** At height `y` the disc is
  `2 * sqrt(228² − (y − 228)²)` wide, less about 12 units of margin on each side.
  At y = 60 only 280 units are left. Put titles near y = 70 and short, the main
  thing in the middle, secondary text near y = 340.
- **The safe square** for anything rectangular goes from 67 to 389 both ways.
- **Touch targets:** at least 84 units across, with 12 between them. Two or three
  on a screen are enough. Better: make the whole screen the button.
- **Text:** 24 units at least, 28 to 34 for what matters, 80 to 120 for the one
  number the app is about. Measure with `sb_text_width` before you trust a long
  word, and test the longest translation. `SB_TABULAR` keeps digits from dancing.
- **Background black** (`0x000000ff`). On this panel black pixels are off, which
  is battery and looks seamless against the bezel. Avoid large bright areas and
  bright things that never move, they wear the panel.
- **Colour:** `sb_accent()` for the one thing that can be pressed or is active,
  white for content, `0x9a9aa2ff` for the rest. Never colour alone for a meaning.
- **Gestures:** a swipe to the right always goes back and a pull from the top
  edge opens Quick Settings: those never reach you. Vertical and leftward drags
  do. The crown may be switched off in Settings, so anything it does must also be
  possible with a finger.
- **Languages:** English always; Italian is welcome. Choose in `sb_start` with
  `sb_lang()`. Plan for words 40 % longer than the English ones.
- **Vibration** is for something the wearer must know without looking: a step
  done, a limit reached. Not for decoration.

## Write the manifest

```json
{
  "id": "com.example.tides",
  "name": "Tides",
  "names": {"it": "Maree"},
  "version": "1.0.0",
  "api": 1,
  "permissions": ["vibrate"],
  "license": "MIT"
}
```

The `id` is a reverse domain the author controls (`io.github.<user>.<app>` works)
and can never change. Ask the user for it, do not use `com.example`. Ask for a
permission only when the app uses it: the owner reads the list before installing,
and the check refuses unused ones. Include the license file.

## Build, check, look

Copy `$SDK/spellbound.h` next to `app.c`: the release is built from the app's
directory alone, and only its `.c` files are compiled (split larger apps into
`.h` files included by `app.c`).

```sh
mkdir -p build
$SDK/build.sh app.c build/module.wasm
$SB apps pack build/module.wasm manifest.json build/tides.wasm
$SB apps check build/tides.wasm .
$SB apps shot build/tides.wasm build/1.png
$SB apps shot -size 408 -lang it -do "tap:228,300 wait:500 crown:80" build/tides.wasm build/2.png
```

`apps shot` runs the real sandbox and the watch's own renderer, then saves the
last frame. Steps: `tap:x,y` `hold:x,y` `drag:dx,dy` `fling:vx,vy` `crown:n`
`wait:ms` `pause` `resume`. It prints vibrations and log lines, so it also tests
behaviour. Each `shot` starts with empty storage.

**Open the pictures and look at them.** Compiling proves nothing about a screen.
Take one of every state: first start, running, finished, empty, error, the
longest text, the largest number, both sizes (456 and 408), every language.
Check in each:

- Is anything cut by the edge of the disc? Do two texts touch?
- In one second, is it clear what it says and what to press?
- Is the number still right at 0, 1, 99 and 100000?

Then try to break it: twenty quick taps, `pause` in the middle of something,
`resume`, a drag far beyond the end of a list. When a check fails, fix the cause;
never raise a limit, rename a symbol or drop a check to get through.

To put it on a watch, read [references/publishing.md](references/publishing.md).

## Publish

Only when the user asks for it, and only after they have seen the screenshots. A
Nostr event cannot be taken back. The full procedure, with the listing, signing
and updates, is in [references/publishing.md](references/publishing.md). Two
things matter before you open it:

- **Never ask for, read or type the user's `nsec`.** You prepare unsigned events,
  the user signs them in their signer.
- The watch trusts the first author it installs an app from. An update signed by
  another key is refused on every watch, so the user must keep that key.
- A release for the catalogue is made from a pushed commit with
  `$SB apps release`, and built with wasi-sdk 35: the catalogue builds it again
  and wants the same bytes.

## Done means

- [ ] It does what was asked, and you said clearly what the platform cannot do.
- [ ] Zero Google: `apps check <app> <source>` says OK, and you looked for what a
      list of names cannot find.
- [ ] Open source: free licence in the manifest, `LICENSE` in the repository, the
      repository public, and the app's directory enough to build it on its own
      (`.c` files, `spellbound.h`, `manifest.json`, `listing.json`).
- [ ] The code has the seven parts, and `sb_frame()` changes nothing.
- [ ] You looked at screenshots of every state at 456 and 408.
- [ ] Nothing moves or ticks when nothing is happening.
- [ ] Everything works without the crown.
- [ ] State survives closing the app.
- [ ] The README says what it does, how to build it, and what it stores.
- [ ] You told the user what you tested and what you did not: a screenshot is not
      a wrist.
