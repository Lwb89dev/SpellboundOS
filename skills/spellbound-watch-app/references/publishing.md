# Trying an app on a watch, and publishing it

Contents: [try it on your watch](#try-it-on-your-watch) ·
[the listing](#the-listing) · [the file](#the-file) · [the events](#the-events) ·
[sign](#sign) · [send](#send) · [updates](#updates) · [what can go wrong](#what-can-go-wrong)

**State of things (2026-12-21):** the phone app has a store screen that reads the
public catalogue ([spellbound-os/store](https://github.com/spellbound-os/store))
and Nostr relays, and installs. To publish, open a pull request there: a program
checks it and merges it, and its README has the rules. Relays are an addition.

## Try it on your watch

```sh
$SB apps bundle -dev-key build/dev.key build/tides.wasm build/tides.bundle
```

The test key is made on first use. It is not the user's identity: keep it out of
the repository and never publish with it. Use the same file every time, because
the watch accepts updates only from the same key. To change to the real key,
remove the app from the watch first (this deletes what it saved).

Today the bundle goes in through the watch's USB console, in pieces of at most
2000 base64 characters (a multiple of 4):

```text
apps load <base64 piece>      repeat for the whole file, in order
apps install
apps open com.example.tides
sys log                       what the app wrote with sb_log, and why it stopped
```

## The listing

`listing.json` is what people read before they install:

```json
{
  "summary": "High and low tide for one harbour",
  "description": "Longer text, markdown.",
  "release_notes": "First version.",
  "repository": "https://codeberg.org/example/tides",
  "icon": "https://example.org/tides-icon.png",
  "images": ["https://example.org/tides-1.png"],
  "tags": ["sea", "tides"],
  "urls": ["https://blossom.example.org/<sha256>.wasm"],
  "channel": "main"
}
```

`summary`, `description` and `repository` are required. The repository must be
public: people install code that they can read. Describe what the app does today,
including its limits. Use the pictures from `apps shot`. Channels: `main`,
`beta`, `nightly`, `dev`. No link may lead to a Google host.

## The file

The packed `.wasm` goes on any HTTPS server; a [Blossom](https://github.com/hzrd149/blossom)
server is the natural one, because the address is the file's own hash:
`https://<server>/<sha256>.wasm`. Get the hash with `sha256sum`, and put two or
three addresses in `urls`, so the app outlives one server. The address may be
written before the upload: the hash does not change.

## The events

For the catalogue, commit the app, push the commit to the public repository, and
make the release from it:

```sh
CLANG=/path/to/wasi-sdk-35/bin/clang WASM_LD=/path/to/wasi-sdk-35/bin/wasm-ld \
  $SB apps release <clone> v1.0.0 <app directory, or .> npub1… build/events
```

It reads the app's directory at that commit (with `listing.json`; leave
`commit` and `source_path` out of it), builds `app.wasm` by the fixed recipe,
and writes it with `source.tar` and `app.json` (kind 32267), `release.json`
(30063) and `asset.json` (3063), unsigned. The asset names the commit and the
directory. The catalogue fetches that commit and builds the app again with
[wasi-sdk 35](https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-35):
with another compiler the bytes differ and it refuses the app, so heed the
warning if `apps release` prints one.

For relays only, `$SB apps events build/tides.wasm listing.json npub1… build/events`
writes the three events of a file built any other way. The release holds the id of the asset, and an event's id covers its
author and time: so sign exactly these, changing nothing.

## Sign

`go run ./cmd/store-sign build/events build/signed` (in `pixel-watch3/`) has the
three signed by the user's own signer, such as Amber: the user runs it and types
the `bunker://` address there, never in the chat. Or they sign in a tool of their
choice that signs an event as it is (a NIP-07
extension, a NIP-46 bunker such as Amber on the phone, a command-line signer that
talks to a bunker). Save the signed events under the same names in a new
directory and check them:

```sh
$SB apps verify build/tides.wasm build/signed
```

If it says that the id does not match, the signer changed the time or the key:
make the events again with the right npub, do not edit them.

Never ask the user to paste an `nsec`, never put one in a command line, a file or
an environment variable. If they paste one anyway, do not use it: tell them to
treat it as exposed.

## Send

To the catalogue: a pull request that adds `apps/<npub>/<app id>/` with `app.wasm`
and `source.tar` from `apps release`, and the three signed events. The catalogue then hosts the file too. To relays:

Show the user what will go out and where, and wait for a clear yes: the file
first, then asset, release, app, so that nobody sees a release without its file.
Relays: the phone app looks on `wss://relay.damus.io`, `wss://nos.lol` and
`wss://relay.primal.net` unless its owner changed the list (Zapstore's relay
takes Android apps only), so at least one of these
must have the events (publishing there is not tried yet; a relay may refuse). Afterwards read the three events back from a relay, and
download the file and compare its hash.

## Updates

Raise `version` in the manifest, write new `release_notes`, build, and make the
events again. The app event replaces the old one; releases and assets stay. The
watch refuses a lower version, and refuses any version signed by another key. The
app keeps its storage, so read old formats, or store a number for the format from
the first release on.

## What can go wrong

| Message | Cause |
| --- | --- |
| `import env.… does not exist on the watch` | a C library function, or WASI. Replace it with your own code |
| `needs the permission …` | add it to the manifest, or remove the call |
| `asks for … but the app never uses it` | remove the permission |
| `uses a Google service or library` | remove the dependency: never disguise the name |
| `did not answer in time` | a loop that does not end, or too much work in one call |
| `drawing is only possible inside sb_frame()` | move it there, and call `sb_redraw()` |
| `paints more than 16 times the screen` | too many large shapes on top of each other |
| `the file is not the one that was signed` | the module was rebuilt after the events were made |
| `includes a file from outside its directory` | copy `spellbound.h` (and anything else it needs) into the app's directory |
| `cannot be fetched` | the commit is not pushed, or `repository` is not an address git clones |
| `name must be 1 to 30 printable characters` | invisible characters, or letters of two alphabets mixed |
| `a table must declare its maximum`, `more than … locals` | the module's shape is bounded; stock clang and wasm-ld stay far below |
| `compiling it takes the watch too much memory or time` | split very large functions; stock clang output of an ordinary app compiles in milliseconds |
| `looks like the name of …, by another author` | choose a name of your own: a person will look at it |
| `the app comes out different` | not built with `apps release` and wasi-sdk 35, or not from that commit |
| `by another author is installed` | a different key: see above |
