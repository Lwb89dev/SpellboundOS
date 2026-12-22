# Watch apps

Anyone can write an app for SpellboundOS, sign it with their Nostr key and
publish it on relays. There is no store owner and no account. This page is the
reference; [the skill](../skills/spellbound-watch-app/SKILL.md) is the
step-by-step guide for an agent (or a person) who builds one.

**Status (2026-12-21).** Apps run on the watch: the two examples draw 30 frames
a second, and an animation that never stops takes about 60% of one core, so
draw only when something changes. The phone app has a store screen that searches
relays, installs, updates and removes. The two
examples are in the public catalogue; installing them from there on a watch is
still to be tried. Publishing is done with the developer tool.

## The pieces

| Piece | Where |
| --- | --- |
| Package format, checks, NIP-82 events, sandbox, installed apps | `pixel-watch3/watchapps/` |
| Screen, touch, crown, Settings → Apps | `pixel-watch3/ui_apps.go` |
| `apps` command: the watch's console and the developer tool | `pixel-watch3/app_cmd.go` |
| What an app can call (the reference) | `sdk/spellbound.h` |
| Example | `sdk/examples/breathe/` |

## An app is one file

A WebAssembly module of at most 2 MiB with its manifest inside, in the custom
section `spellbound.manifest`. NIP-82 asks for one installable file per asset
and refuses generic archives, so there is no zip. The SHA-256 the author signs
covers code, manifest and pictures together.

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

| Field | Rule |
| --- | --- |
| `id` | Reverse domain, lower case, 2 to 8 parts. It never changes: it is how updates find the app |
| `name`, `names` | 1 to 30 characters; `names` holds translations by two-letter language code |
| `version` | SemVer. The watch refuses to go back to an older one |
| `api` | The oldest API level that can run the app. Today: 1 |
| `permissions` | Only what the app uses: one that is missing or not used fails the check |
| `license` | SPDX identifier |

An unknown field is an error. The module may import only from `spellbound` (no
WASI), must export its memory as `memory` and a function `sb_frame`.

A name may not pass for another: no invisible or direction characters, no
letters of two alphabets mixed (Latin may go with Chinese, Japanese or Korean),
at most two accents on a letter. Names that look alike once case, accents and
copied letters are folded (`watchapps.Skeleton`) are marked on the phone when
two authors use them, and in the catalogue such an app waits for a person.
When the catalogue has one of the two, the phone marks only the other: anybody
can put an app on a relay, and that alone must not cast doubt on the original.

Before anything compiles a module, its shape is bounded (`watchapps/shape.go`):
tables must declare a maximum of at most 65 536 entries, at most 50 000 locals
in a function, 512 KiB in a function, 16 384 functions, one memory starting at
16 MiB or less, no shared or 64-bit memory. wazero alone would accept a table
of 134 million entries, allocated when the app starts.

Shape alone cannot bound what compiling costs: wazero's compiler took 2.6 GB and
over a minute for a 42 KiB module that reads 4000 locals after 4000 loops, while
the interpreter of `Check` reads it in milliseconds. So before it installs or
starts an app, the watch compiles it once in a child process (the init binary
run again) with 192 MiB of address space and 5 s of processor; past either, the
kernel ends the child and the app is refused. Only then does PID 1 compile it,
the same bytes with the same compiler. The catalogue compiles every new app
with that compiler too and refuses one that takes more than 2 s or 128 MiB on
its computer.

## Open source

An app in the catalogue has a free licence (`license`, by its SPDX name) and its
whole source at the public `repository` address. `apps check` refuses a licence
that is not free. `sdk/template/` is a starting point, and
[structure.md](../skills/spellbound-watch-app/references/structure.md) explains how
the code of an app is put together.

### Built from its source

A signature covers the file, not where it came from. So a release for the
catalogue names its source too, inside the signed asset event: `commit` (the
full git commit id) and `source_path` (the app's directory in the repository).
The catalogue then:

1. fetches that commit from `repository` with git (https only, no credentials);
2. requires `source.tar` in the pull request to be exactly that directory at
   that commit (a tar that comes out the same for everyone: names in order, no
   times, plain files only; links and submodules are refused);
3. builds the app again from it and refuses it unless the bytes are the signed
   `app.wasm`;
4. keeps `source.tar` in its repository and serves it next to the file, so the
   source outlives the author's repository.

The build recipe is fixed and the source cannot change it: every `.c` file
directly in the app's directory, in name order, compiled with the flags of
`sdk/build.sh` by the clang of [wasi-sdk 35](https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-35)
(LLVM 23.1.6), linked by its `wasm-ld` and packed with `manifest.json`. No
script, makefile or build file of the author runs. The code may include files of
its own directory and the compiler's headers, nothing else, so the directory
carries a copy of `spellbound.h`; that is checked before anything is compiled.

`spellbound apps release <clone> <commit> <app directory> <npub> <out>` does
the same on the author's computer and writes `app.wasm`, `source.tar` and the
three unsigned events. With another compiler it warns: the bytes will differ
and the catalogue will refuse them.

## No Google dependencies

An app must not need Google: no Google service (Maps, Fonts, Firebase,
Analytics, YouTube, sign-in, Gemini), no Google library, no Google-hosted file,
font or model. SpellboundOS runs on a Google watch without Google software, and
an app that brings it back would undo that for its user.

`apps check` looks for known Google names in the module and, given the source
directory, in the dependency lists and the code. The watch repeats the check on
the module before it installs. The check finds names, not intentions: passing it
is necessary, not sufficient. An app may still say the word "Google" in its text.

## The sandbox

The module runs in [wazero](https://wazero.io) (Apache 2.0, pure Go), compiled
to ARM64 on the watch. Every app has its own memory, its own thread of execution
and nothing else: no files, no network, no sensors beyond its permissions, no
other app's data.

| Limit | Value | What happens |
| --- | --- | --- |
| Start | 5 s | the app is stopped, the reason is shown |
| One event or one frame | 500 ms | same |
| Memory | 16 MiB | growing fails |
| One frame | 4000 commands, 16 screens of painted pixels, 32 KiB of text | stopped |
| Frames | 30 a second | later requests wait |
| Storage | 256 KiB, keys up to 64 bytes | `kv_set` returns 0 |
| Screen kept on | 30 minutes after the last touch | the screen goes dark |

An app runs only while it is on screen. When the screen goes dark or something
covers it, the app gets `SB_PAUSE` and its timers stop; when its screen closes
it ends. There are no background apps: the battery is too small.

The shell keeps for itself: a swipe from left to right (back), a pull from the
top edge (Quick Settings), both buttons, notifications and calls. No app can
stop the wearer from leaving.

Permissions of API level 1: `vibrate`, `stay_lit`, `steps`, `heart_rate`.
**Not available yet:** position, maps, dictation, network or phone data,
background work, watch-face complications.

## Publishing: NIP-82, like Zapstore

The same three events [Zapstore](https://zapstore.dev) uses
([NIP-82](https://github.com/nostr-protocol/nips/blob/master/82.md)):

| Kind | What | Main tags |
| --- | --- | --- |
| 32267 | the app | `d` = id, `name`, `summary`, `icon`, `image`, `repository`, `license`, `f` |
| 30063 | a release | `d` = id@version, `i`, `version`, `c` = channel, `e` = asset ids |
| 3063 | the file | `i`, `x` = SHA-256, `version`, `m` = `application/wasm`, `f`, `size`, `url` |

The platform tag `f` is `spellboundos-wasm32`. Relays carry the events; the file
itself sits on any HTTPS or Blossom server, and it does not matter which: the
hash in the signed event decides whether it is the right file. One thing is
stricter than NIP-82: the source `repository` is required.

**What the watch verifies itself**, whoever brings the app: the event's id and
signature, the file's hash, that event and manifest agree, every rule on this
page, and that an update comes from the **same author** as the installed app
(trust on first install). A phone or a relay that lies can withhold an app, but
it cannot change one.

**What the catalogue verifies besides:** that the file is built from the source
the release names (see [Built from its source](#built-from-its-source)). An app
that comes only from a relay has had no such check: the phone lists the
catalogue's apps first and warns before it installs one from relays only. It
downloads an author's file only from public internet addresses, never from the
owner's own network, and ignores events dated more than an hour ahead.

**What nobody verifies:** that an app does what its description says, and that
the first author you install from is who you think. Look at the author's profile
and the source code.

**Permissions that let data out.** No permission of today lets an app send data
off the watch (`workout_link` passes four fixed commands to the phone's workout).
An app asking for such a permission must name its source in the signed release,
or the watch refuses it; and before the first one is added, the watch must also
check the catalogue's rebuild of the app. A test (`TestNoOutboundPermissionYet`)
fails until that check exists.

## The catalogue

A relay may refuse or forget an app at any time, and a file server may go away.
So the phone also reads a catalogue: a plain web directory with a copy of the
signed events (`catalog.json`) and of the files (`files/<sha256>.wasm`). It needs
no more trust than a relay, since every signature and hash is checked the same
way, and anyone can keep a copy of it. An app in a catalogue needs no `url` tag;
without one, `apps events` writes the address the file will have there.

The public catalogue is [spellbound-os/store](https://github.com/spellbound-os/store).
Authors open a pull request
with `apps/<npub>/<app id>/`; `cmd/store-catalog` applies the rules of the phone
and the watch, and what passes is merged and published without a person. What an
app does is not reviewed.

## The developer tool

`make pixel-watch3-host` builds `build/pixel-watch3/spellbound` (Linux, needs
Go). It is the watch's own code, so what passes here passes there.

```text
spellbound apps pack <module.wasm> <manifest.json> <app.wasm>   put the manifest in and check
spellbound apps check <app.wasm> [source directory]             every rule, and Google in the source
spellbound apps shot [-size 456|408] [-lang en] [-do "<steps>"] <app.wasm> <out.png>
spellbound apps events <app.wasm> <listing.json> <npub> <dir>   the three unsigned events
spellbound apps verify <app.wasm> <dir>                         the same three, signed
spellbound apps bundle <app.wasm> <signed asset.json> <out>     what the phone will send to the watch
spellbound apps bundle -dev-key <file> <app.wasm> <out>         same, signed with a test key
```

On the watch's console: `apps list`, `open <id>`, `close`, `remove <id>`,
`info <file>`; `load <base64>` (repeated) and `install` bring in a bundle.

## Transfer to the watch

Chunks of kind `0x25` inside the encrypted companion session, protocol v2 or
later: 4 bytes little-endian length of the signed 3063 event, the event as JSON,
the module. The watch answers the last chunk only after it has verified and
installed the app.

`0x56` (u8 index) asks for an installed app. `0x57` answers: u8 how many there
are, u8 index, and if there is such an app the author's key (32 bytes), id,
version and name, each with a u8 length. `0x58` (the id) removes an app and its
data.

## The store screen

In the phone app: the **Store** tab of the bottom bar. The phone asks its relays and
catalogues (up to ten, kept in Settings → Nostr → Relays) only while this screen is open, with the tag `f` of
this platform, and stops waiting for a silent relay three seconds after the first answer. It drops events with a wrong signature, releases that do not
belong together, apps that use a Google service, and anything without source
code or a download address. Two authors with the same id are shown as two apps.
Before it sends an app to the watch it downloads the file, checks it against the
signed hash, and shows the permissions. Icons and pictures are not loaded: that
would tell their servers who is looking.
