'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const zlib = require('node:zlib');
const { spawnSync } = require('node:child_process');
const Fx = require('../spellbound-fx.js');
const Raster = require('../render-raster.js');
const Canvas = require('../render-canvas.js');
const Font = require('../font5x7.js');

const px = (img, x, y) => {
  const i = (Math.round(y) * img.width + Math.round(x)) * 3;
  return [img.rgb[i], img.rgb[i + 1], img.rgb[i + 2]];
};
const luma = ([r, g, b]) => 0.2126 * r + 0.7152 * g + 0.0722 * b;

const zap = Fx.createZap({ amount: 21000, client: 'outkast', seed: 3 });

test('the sky is truly black away from the action', () => {
  const img = Raster.renderScene(zap.frame(2.8));
  assert.equal(img.width, 390);
  assert.equal(img.height, 450);
  for (const [x, y] of [[4, 4], [385, 4], [4, 100], [385, 150]]) {
    assert.ok(luma(px(img, x, y)) < 40, `sky pixel (${x},${y}) should stay dark`);
  }
  const charge = Raster.renderScene(zap.frame(0.2));
  assert.ok(luma(px(charge, 195, 380)) < 6, 'lower screen is pure black before the strike');
});

test('the return stroke is genuinely bright along the whole channel and the flash fades to black', () => {
  const strike = Raster.renderScene(zap.frame(zap.timeline.strike + 0.03));
  const main = zap.bolt.main;
  let bright = 0;
  for (let i = 1; i < main.length - 1; i += 2) {
    if (luma(px(strike, main[i][0], main[i][1])) > 190) bright++;
  }
  assert.ok(bright >= Math.floor((main.length - 2) / 2) * 0.8, `channel is mostly white-hot (${bright})`);
  const [ix, iy] = zap.strikePoint;
  assert.ok(luma(px(strike, ix, iy)) > 235, 'impact flare is blown out');

  const flashed = Raster.renderScene(zap.frame(zap.timeline.strike + 0.01));
  const later = Raster.renderScene(zap.frame(zap.timeline.strike + 0.9));
  assert.ok(luma(px(flashed, 4, 300)) > luma(px(later, 4, 300)) + 15, 'the screen wash is brief');
  assert.ok(luma(px(later, 4, 300)) < 25, 'and then the sky is black again');
});

test('ignited digit cells render as gold light', () => {
  const img = Raster.renderScene(zap.frame(2.8));
  let gold = 0;
  for (const c of zap.cells) {
    const [r, g, b] = px(img, c.x, c.y);
    if (r > 180 && g > 120 && r > b + 50) gold++;
  }
  assert.ok(gold > zap.cells.length * 0.9, `${gold}/${zap.cells.length} cells are gold`);
  const early = Raster.renderScene(zap.frame(zap.timeline.strike + 0.02));
  const far = zap.cells.reduce((a, c) => (c.tc > a.tc ? c : a));
  assert.ok(luma(px(early, far.x, far.y)) < 60, 'the farthest cell is still dark right after the strike');
});

test('like heart shows the client brand colour, saturated and lit from the middle (no white fog)', () => {
  const sat = ([r, g, b]) => (Math.max(r, g, b) - Math.min(r, g, b)) / Math.max(r, g, b, 1);
  for (const client of ['mialuna', 'outkast']) {
    const l = Fx.createLike({ client, seed: 4 });
    const img = Raster.renderScene(l.frame(1.6));
    const y = 450 * 0.37 + 30;
    const lobe = px(img, 140, y);
    const middle = px(img, 195, y);
    const theme = Fx.themes[client];
    assert.ok(lobe[0] > 200 && sat(lobe) > 0.4, `${client} lobe is saturated (${lobe})`);
    assert.ok(luma(middle) > luma(lobe), `${client} heart is lit from the middle`);
    // Hue follows the theme: red dominates for both, and orange keeps more green than rose keeps blue.
    assert.ok(lobe[0] > lobe[1] && lobe[0] > lobe[2]);
    const edge = theme.heartEdge.map((c) => c * 255);
    assert.ok(Math.abs(Math.atan2(lobe[1] - lobe[2], lobe[0] - lobe[2]) - Math.atan2(edge[1] - edge[2], edge[0] - edge[2])) < 0.5, `${client} hue stays near its palette`);
    assert.ok(luma(px(img, 5, 5)) < 40, 'corners stay dark');
  }
});

test('scaling a scene keeps the picture in the same relative place at lower cost', () => {
  const scene = zap.frame(zap.timeline.strike + 0.03);
  const full = Raster.renderScene(scene);
  const half = Raster.renderScene(Raster.scaleScene(scene, 0.5));
  assert.equal(half.width, 195);
  assert.equal(half.height, 225);
  const [ix, iy] = zap.strikePoint;
  assert.ok(luma(px(half, ix / 2, iy / 2)) > 200 && luma(px(full, ix, iy)) > 200);
  assert.ok(luma(px(half, 4 / 2, 440 / 2)) < 60, 'dark regions stay dark');
  assert.equal(Raster.scaleScene(scene, 1), scene, 'scale 1 is the identity');
});

test('round face clips the corners and keeps the centre', () => {
  const round = Fx.createZap({ amount: 2100, width: 450, height: 450, seed: 1 });
  const img = Raster.renderScene(round.frame(round.timeline.strike + 0.03), { round: true });
  assert.deepEqual(px(img, 1, 1), [0, 0, 0]);
  assert.deepEqual(px(img, 448, 448), [0, 0, 0]);
  assert.ok(luma(px(img, round.strikePoint[0], round.strikePoint[1])) > 150);
});

test('PNG output is a valid, lossless 8-bit RGB image', () => {
  const img = Raster.renderScene(zap.frame(1.0));
  const png = Raster.encodePng(img);
  assert.deepEqual([...png.subarray(0, 8)], [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  assert.equal(png.readUInt32BE(16), img.width);
  assert.equal(png.readUInt32BE(20), img.height);
  assert.equal(png[24], 8);
  assert.equal(png[25], 2);
  // Walk the chunks, verify CRCs and inflate the IDAT back to the raw pixels.
  let off = 8;
  const idat = [];
  let sawEnd = false;
  while (off < png.length) {
    const len = png.readUInt32BE(off);
    const tag = png.toString('ascii', off + 4, off + 8);
    const body = png.subarray(off + 8, off + 8 + len);
    assert.equal(png.readUInt32BE(off + 8 + len), zlib.crc32(png.subarray(off + 4, off + 8 + len)), `CRC of ${tag}`);
    if (tag === 'IDAT') idat.push(body);
    if (tag === 'IEND') sawEnd = true;
    off += 12 + len;
  }
  assert.ok(sawEnd);
  const raw = zlib.inflateSync(Buffer.concat(idat));
  const stride = img.width * 3;
  assert.equal(raw.length, (stride + 1) * img.height);
  for (const y of [0, 200, 449]) {
    assert.equal(raw[y * (stride + 1)], 0, 'filter type none');
    assert.deepEqual([...raw.subarray(y * (stride + 1) + 1, (y + 1) * (stride + 1))], [...img.rgb.subarray(y * stride, (y + 1) * stride)]);
  }
});

test('contact sheet tiles frames with gaps', () => {
  const a = Raster.renderScene(zap.frame(0.2));
  const sheet = Raster.contactSheet([a, a, a], 2, 4);
  assert.equal(sheet.width, 2 * 390 + 3 * 4);
  assert.equal(sheet.height, 2 * 450 + 3 * 4);
});

test('rendering one frame is fast enough for a lower-resolution phone player', () => {
  const scene = Raster.scaleScene(zap.frame(zap.timeline.strike + 0.05), 0.5);
  Raster.renderScene(scene);
  const t0 = process.hrtime.bigint();
  for (let i = 0; i < 5; i++) Raster.renderScene(scene);
  const ms = Number(process.hrtime.bigint() - t0) / 5e6;
  assert.ok(ms < 120, `half-scale frame took ${ms.toFixed(1)} ms`);
});

/* ------------------------------------------------------------- canvas player */

class FakeImageData {
  constructor(data, width, height) { this.data = data; this.width = width; this.height = height; }
}

function fakeCanvas(log, name) {
  const ctx = {
    putImageData: (img, x, y) => log.push({ name, op: 'putImageData', w: img.width, h: img.height, alpha: img.data[3], len: img.data.length }),
    drawImage: (src, x, y, w, h) => log.push({ name, op: 'drawImage', w, h }),
    clearRect: () => log.push({ name, op: 'clearRect' }),
  };
  return { name, width: 0, height: 0, style: {}, getContext: () => ctx };
}

function harness(extra) {
  globalThis.ImageData = FakeImageData;
  const log = [];
  const clock = { t: 0 };
  const queue = [];
  const surfaces = [];
  const opts = Object.assign({
    raf: (fn) => { queue.push(fn); return queue.length; },
    caf: () => { queue.length = 0; },
    now: () => clock.t,
    createCanvas: () => { const c = fakeCanvas(log, 'scratch'); surfaces.push(c); return c; },
    devicePixelRatio: 2,
  }, extra);
  const screen = fakeCanvas(log, 'screen');
  const effect = Fx.createZap({ amount: 21000, seed: 3 });
  const player = Canvas.createPlayer(screen, effect, opts);
  const step = (ms) => { clock.t += ms; const fn = queue.shift(); if (fn) fn(); };
  return { log, clock, queue, screen, effect, player, step, surfaces };
}

test('player sizes the canvas for the device pixel ratio and blits the rendered frame', () => {
  const h = harness({ scale: 0.5, adaptive: false });
  h.player.play();
  assert.equal(h.screen.width, 780);
  assert.equal(h.screen.height, 900);
  assert.equal(h.screen.style.width, '390px');
  h.step(16);
  const put = h.log.find((e) => e.op === 'putImageData');
  assert.deepEqual([put.w, put.h, put.alpha, put.len], [195, 225, 255, 195 * 225 * 4], 'half-scale RGBA, opaque');
  const draw = h.log.find((e) => e.op === 'drawImage');
  assert.deepEqual([draw.w, draw.h], [780, 900], 'stretched to the full canvas');
  assert.equal(h.queue.length, 1, 'keeps animating');
});

test('player loops after the hold, or stops on the last frame when not looping', () => {
  const seen = [];
  const h = harness({ adaptive: false, hold: 1 });
  h.player.onFrame((t) => seen.push(t));
  h.player.play();
  h.step(500);
  h.step(1000);
  assert.ok(seen[1] > seen[0]);
  h.step(3000); // beyond duration + hold: restarts
  h.step(16);
  assert.ok(seen[seen.length - 1] < 0.1, 'timeline restarted after the hold');

  const once = harness({ adaptive: false, loop: false });
  const times = [];
  once.player.onFrame((t) => times.push(t));
  once.player.play();
  once.step(10000);
  assert.equal(times[times.length - 1], once.effect.duration, 'rests on the final frame');
  assert.equal(once.queue.length, 0, 'and stops scheduling frames');
});

test('player pause, resume and seek behave', () => {
  const h = harness({ adaptive: false });
  const seen = [];
  h.player.onFrame((t) => seen.push(t));
  h.player.play();
  h.step(1000);
  const before = seen[seen.length - 1];
  h.player.pause();
  assert.equal(h.queue.length, 0, 'pause cancels the pending frame');
  h.clock.t += 5000;
  h.player.play();
  h.step(0);
  assert.ok(Math.abs(seen[seen.length - 1] - before) < 0.05, 'resume continues from where it paused');
  h.player.seek(1.25);
  assert.equal(seen[seen.length - 1], 1.25);
});

test('player lowers its internal resolution when frames are slow, and recovers when fast', () => {
  let slow = true;
  const clock = { t: 0 };
  const h = harness({ now: () => (clock.t += slow ? 60 : 1), scale: 0.5, hold: 1e6, loop: true });
  h.player.play();
  for (let i = 0; i < 24; i++) h.step(0);
  assert.ok(h.player.scale < 0.5, `scale dropped to ${h.player.scale.toFixed(2)}`);
  assert.ok(h.player.scale >= 0.35 - 1e-9, 'never below the floor');
  const dropped = h.player.scale;
  slow = false;
  for (let i = 0; i < 48; i++) h.step(0);
  assert.ok(h.player.scale > dropped, 'recovers once frames are cheap again');
});

test('rgbToRgba expands RGB with opaque alpha', () => {
  const out = Canvas.rgbToRgba({ width: 2, height: 1, rgb: new Uint8Array([1, 2, 3, 4, 5, 6]) });
  assert.deepEqual([...out], [1, 2, 3, 255, 4, 5, 6, 255]);
});

/* -------------------------------------------------------------- shared font */

test('the JS font is generated from, and identical to, the watch font in kernel/fb.c', () => {
  const root = path.resolve(__dirname, '..', '..');
  const res = spawnSync(process.execPath, [path.join(root, 'fx', 'bin', 'gen-font.js'), '--check'], { encoding: 'utf8' });
  assert.equal(res.status, 0, res.stderr);
  assert.equal(Font.COLUMNS.length, 95);
  assert.deepEqual(Font.COLUMNS['0'.charCodeAt(0) - Font.FIRST], [0x3e, 0x51, 0x49, 0x45, 0x3e]);
});
