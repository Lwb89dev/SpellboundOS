# Counter

Counts taps on a SpellboundOS watch and remembers the number.

- **Stores:** the number, on the watch. Nothing leaves it.
- **Permissions:** `vibrate`, a tick for each tap.
- **Google:** no service, library or file.

## Build

With the [SpellboundOS](https://github.com/Lwb89dev/SpellboundOS) repository in `$OS`
and its tool in `$SB` (`spellbound.h` here is a copy of `$OS/sdk/spellbound.h`):

```sh
mkdir -p build
"$OS/sdk/build.sh" app.c build/module.wasm
"$SB" apps pack build/module.wasm manifest.json build/app.wasm
"$SB" apps check build/app.wasm .
```

A release is built from a commit, the way the catalogue builds it again, with
[wasi-sdk 35](https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-35)
in `CLANG` and `WASM_LD`:

```sh
"$SB" apps release . <commit> . npub1… build/release
```

## Licence

MIT, see `LICENSE`.
