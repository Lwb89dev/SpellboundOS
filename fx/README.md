# SpellboundFx

Deterministic eye-candy for Nostr reactions, written in plain JavaScript with no
dependencies. It runs unchanged in Node (tests, PNG proofs), in a browser, and in
an Android WebView.

- **Zap.** A stepped leader tears down through the black sky from the top edge, the
  return stroke slams into the lower screen and the released energy races along
  the ground, throws sparks, and ignites the zap amount one pixel cell at a time:
  the number is literally built from the energy. Bigger zaps get a thicker, more
  branched bolt, more re-strikes, more sparks and a harder camera shake.
- **Like.** An energy comet traces a heart, which blooms past its size, bursts into
  rings and little hearts, then beats while tiny hearts drift upward.

Both are themed per client (`outkast`, `mialuna`, or a generic fallback) from the
clients' real palettes: Outkast orange `#FF6238`; Mialuna twilight rose `#EFA1AC`,
lavender `#A49BBE` and moonlight cream `#FFF3DF`.

## Use

```js
const Fx = require('./spellbound-fx.js');
const { renderScene, encodePng } = require('./render-raster.js');

const zap = Fx.createZap({ amount: 21000, client: 'outkast', author: 'npub1q...z4p', seed: 3 });
const png = encodePng(renderScene(zap.frame(1.2)));   // any t >= 0; the idle part loops forever
```

In a page, load `font5x7.js`, `spellbound-fx.js`, `render-raster.js` and
`render-canvas.js`, then:

```js
SpellboundCanvas.createPlayer(canvas, SpellboundFx.createLike({ client: 'mialuna' })).play();
```

Open [`preview.html`](preview.html) for an interactive playground (effect, client,
amount, seed, scrubbing, round Pixel Watch face and sample notifications).

## Design

`effect.frame(t)` is a **pure function of time**: the same seed always gives the
same picture, and any frame can be scrubbed, replayed or tested in isolation.
It returns a *scene*, a list of light primitives (`line`, `dot`, `ring`, `poly`,
`cells`) plus `sky`, `flash` and `shake`.

There is exactly **one renderer**, `render-raster.js`. It composites the primitives
additively into a float buffer (so overlapping glows bloom), tone-maps, and can clip
to a round face. Light sources bloom; fills and text are mapped through the inverse
tone curve so they keep their nominal brand colour. The Canvas player does not
re-implement any of this: it runs the same code and blits the result, at an adaptive
internal resolution so it stays smooth on a phone. What the tests check is therefore
what the device shows.

`font5x7.js` is generated from the watch's own bitmap font in `kernel/fb.c`
(`node fx/bin/gen-font.js`), so digits and labels match the watch glyph for glyph;
`--check` fails if it drifts.

## Timeline (zap)

| t (s) | phase |
| --- | --- |
| 0.00 – 0.30 | charge: crackle and a growing spark at the top edge |
| 0.30 – 0.78 | stepped leader descends in bursts with branches growing behind it |
| 0.78 | return stroke: white-hot channel, screen flash, camera shake, shock rings |
| 0.78 – 1.6 | ground arcs crawl both ways, sparks fly |
| 0.95 – 2.30 | an energy wavefront ignites the amount cell by cell, nearest to the impact first |
| 2.30 → | idle: the number breathes and micro-arcs crackle between its cells |

## In the Android app

The companion's **Effetti** tab plays these effects in a WebView, with native
controls for effect, client and amount, and a button that sends the same
notification to the watch. `android/SpellboundFit/app/src/main/assets/fx/effects.html`
is the page; the engine scripts are not copied into git, `build_apk.py` (and the
Gradle `stageFxAssets` task) stage them from this folder at build time.
`test/page.test.js` runs that page against the real scripts in a fake DOM.

## Commands

```sh
make fx-test   # node:test suite (engine, renderer, PNG, canvas player, font parity)
make fx-demo   # contact sheets into build/fx/
node fx/bin/render-frames.js --kind zap --client mialuna --amount 1000000 --out build/fx --sheet z.png
```
