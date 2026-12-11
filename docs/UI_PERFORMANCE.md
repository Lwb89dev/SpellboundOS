# SpellboundOS native UI — performance

## Budget

The watch runs on a Cortex-A53; a 456×456 frame is 208 k pixels. The UI draws
only when something changed, only while the screen is on, and at most every
16 ms while something moves. All host numbers below are from an AMD Ryzen 9
8940HX (amd64), so absolute times are **not** watch numbers; ratios and
allocation counts carry over. They have not been measured on the watch.

## Frame loop

* **Idle** → no timer fires faster than 1 s, and that poll only checks whether
  the data changed. **Screen off** → the loop renders nothing
  (`TestRunLoopStaysIdleWhileScreenIsOff` counts flushed frames over 2.5 s: zero).
* **Dirty + coalesced.** Input, bus events and config changes mark the shell
  dirty and signal `renderCh` (capacity 1); a burst of events produces one
  frame.
* **Animations** use a monotonic-clock tween list; the 16 ms tick runs only
  while a tween, a fling or a gesture is active. A frame that arrives late
  advances by elapsed time, not by one step, so animations take the same
  wall-clock time at any frame rate.
* **Locking.** Layout runs under the UI lock from in-memory data only; painting runs outside it on immutable snapshots (`frameData`, a
  frozen scroll position per scene), so input is never blocked by a frame.
  `TestShellConcurrencyUnderLoad` drives input, rendering, config writes and
  bus events from several goroutines under `-race`.
* **Power snapshot** (sysfs reads) is cached for 1 s while frames run; the
  cheap collect used inside the lock never touches sysfs.

## Allocation work in this overhaul

| Change | Before | After |
| --- | --- | --- |
| `Canvas.Clear` (456²) | 300 µs | 17 µs (one pixel, then doubling `copy`) |
| Frame conversion buffer (fbdev, DRM, memory backend) | new 838 KB (XRGB8888) per flush | reused |
| Garbage per rendered Home frame | 887 KB | 54 KB |
| Conversion loop | per-pixel index maths | per-row slices, no bounds re-check in the inner loop |

## Benchmarks (host, 300 iterations)

Run: `cd pixel-watch3 && go test -run xxx -bench 'Clear|Convert|Render' .`
The pre-overhaul baseline is committed in `docs/ui/baseline/bench-host-amd64.txt`.

| Benchmark | Baseline | Now | Notes |
| --- | --- | --- | --- |
| CanvasClear456 | 302 µs | 17 µs | |
| ConvertXRGB8888_456 | 735 µs | 553 µs | benchmark allocates; the backends do not |
| ConvertRGB565_456 | 768 µs | 615 µs | |
| RenderHome456 | 2.45 ms | 0.90 ms | 54 KB, 108 allocs |
| RenderSettings456 | 1.86 ms | 1.45 ms | |
| RenderQuickSettings456 | — | 2.24 ms | six tiles, chips, slider |
| RenderNotifications456 | — | 2.25 ms | 8 cards, 276 allocs (text wrapping) |

On the watch's A53 a rough guess is 4–8× these times, which would put Home and
Settings near one 16 ms tick and the sheets over it, so a drag of the shade may
run below 60 fps there. **This is a guess, not a measurement.** Time `ui render`
in the next RAM-boot session before relying on it, and look at the ideas below
first if it is too slow.

## Known costs and ideas not done

* Every frame repaints the whole canvas; there is no damage-rectangle flush.
  The DRM backend marks the full frame dirty. Partial updates would help the
  shade and scrolling most.
* Text is rasterised per frame (glyph outlines → coverage). A glyph cache keyed
  by (font, size, glyph) would probably cut the notification centre cost noticeably (not measured).
* 276 allocations in the notification centre come from wrapping and
  ellipsizing at layout time; they could be cached per alert.
* The anti-aliased painter uses `float64` maths; the A53 has fast `float32`.
