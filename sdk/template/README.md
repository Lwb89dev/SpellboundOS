# Counter

Counts taps on a SpellboundOS watch and remembers the number.

- **Stores:** the number, on the watch. Nothing leaves it.
- **Permissions:** `vibrate`, a tick for each tap.
- **Google:** no service, library or file.

## Build

With the [SpellboundOS](https://github.com/Lwb89dev/SpellboundOS) repository in `$OS`
and its tool in `$SB`:

```sh
mkdir -p build
"$OS/sdk/build.sh" app.c build/module.wasm
"$SB" apps pack build/module.wasm manifest.json build/app.wasm
"$SB" apps check build/app.wasm .
```

## Licence

MIT, see `LICENSE`.
