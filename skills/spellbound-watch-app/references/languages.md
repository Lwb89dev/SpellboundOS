# Other languages than C

Only the C way (`sdk/build.sh`) has been tested. The watch does not care about
the language, only about the module: imports from `spellbound` and nothing else,
exports `memory`, `sb_frame`, and optionally `sb_start` and `sb_event`. What
follows is a starting point: check the result with `apps check`.

Whatever the language: no standard library that expects an operating system, no
garbage collector if you can avoid it (it costs size and pauses), and look at the
whole dependency tree for Google libraries (`cargo tree`, the lock file), not
only at the direct ones. Commit the lock file.

## Rust

Target `wasm32-unknown-unknown` (not `wasip1`), `#![no_std]`, crate type `cdylib`:

```rust
#![no_std]

#[link(wasm_import_module = "spellbound")]
unsafe extern "C" {
    fn clear(rgba: u32);
    fn text(x: f32, y: f32, s: *const u8, len: usize, size: i32, style: i32, rgba: u32);
}

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! { core::arch::wasm32::unreachable() }

#[unsafe(no_mangle)]
pub extern "C" fn sb_frame() {
    let s = "Ciao";
    unsafe {
        clear(0x000000ff);
        text(228.0, 228.0, s.as_ptr(), s.len(), 40, 3 | 4, 0xffffffff);
    }
}
```

In `Cargo.toml`, `[profile.release]`: `opt-level = "s"`, `lto = true`,
`panic = "abort"`, `strip = true`. The default stack is 1 MiB; it fits, but
`-C link-arg=-zstack-size=16384` makes the module lighter.

## Zig

`zig build-exe app.zig -target wasm32-freestanding -O ReleaseSmall -fno-entry
-rdynamic`. Zig can read the header with `@cImport`, or declare
`extern "spellbound" fn clear(rgba: u32) void;`.

## AssemblyScript, TinyGo and others

They import helper functions of their own (`env.abort`, WASI), which the watch
refuses. Use them only if you can switch those imports off.
