# SpellboundOS native UI — performance

## Budget

The watch runs on a Cortex-A53; a 456×456 frame is 208 k pixels. The UI draws
only when something changed, only while the screen is on, and at 60 Hz while
something moves. Host numbers (an AMD Ryzen 9 8940HX) are **not** watch
numbers; the table in "Measured on the watch" is.

## Measured on the watch

`ui perf [reset]` on the console reports the last frames: stage times
(data, layout, paint, convert, flip), gaps, late frames, garbage-collector
pauses and where the paint time went by phase. Measured on a Pixel Watch 3
(RAM-booted, schedutil) with injected drags: four Home page swipes, and three
drags up the notification list.

| | Before | After |
| --- | --- | --- |
| Home page swipe | 29 fps, 4 late frames in 160 | 58 fps, 4 late in 160, frames 8 ms on average |
| Notification list scroll | 12.7 fps (layout 12 ms, paint 11 ms) | 55 fps (layout 0.2 ms, paint 5 ms) |
| Notification scroll bar alone | 11.4 ms per frame | 0.15 ms |
| Garbage collector | | 0.5 ms worst pause, two cycles in three seconds |

What was wrong, in the order it was found:

* **30 fps ceiling.** The loop slept 16 ms *after* each frame and the DSI
  flush blocks until the next vsync, so every frame took two periods. Frames are
  now paced from their start (`uiFramePeriod`).
* **A page swipe jumped a page width when released.** `movePageLocked` added
  the shift with the wrong sign, so the content flew off and slid in again at
  every swipe. That was the jerk between pages, and no frame-rate number shows
  it; `TestPagerReleaseKeepsWhatIsOnScreenWhereItIs` does.
* **The scroll bar scanned a square of 220 k pixels** with `sqrt` and `atan2`
  each, to draw a few hundred. `StrokeRing` now visits the band of the ring and
  the box of the arc (identical pixels: `TestStrokeRingBandedMatchesTheFullScan`).
* **Text layout was redone every frame.** Kerning and Latin advances are cached
  per face, `Ellipsize` is one linear pass instead of a re-measure per
  character, and `Wrap` results are memoised.
* **A sheet at rest repainted the face under it** and dimmed it. Layers hidden
  by an opaque layer on the origin are skipped
  (`TestCullingHiddenLayersPaintsTheSameImage`: same image on every screen).
* **Conversion** goes straight into the scan-out buffer with 64-bit stores and
  skips rows that did not change; the CPU minimum clock is raised to 1.36 GHz
  while something moves and restored 600 ms after.

Still not measured on a wrist: the always-on face and the effect animations.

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

The watch is roughly 4–10× slower per frame than these host numbers; use
`ui perf` for the real ones.

## Known costs and ideas not done

* Every frame repaints the whole canvas; there is no damage-rectangle flush.
  The DRM backend marks the full frame dirty (rows identical to the last frame
  are not rewritten, but the panel still takes the whole frame). Shifting the
  previous frame for a scroll and repainting only the exposed strip would cut
  list scrolling further.
* Text glyphs are rasterised once per (font, size, sub-pixel) and cached, but
  the first appearance of a word still costs a frame (a 50–60 ms outlier was
  seen on the first scroll after boot). Warming the cache for the ASCII range
  in the background is the obvious next step.
* The anti-aliased painter uses `float64` maths; the A53 has fast `float32`.
* The flip waits for vsync and its length varies (p95 about 17 ms), so a few
  percent of frames still land a period late.
