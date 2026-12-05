'use strict';
// Runs the Android app's WebView page (effects.html) against the real engine scripts in a
// minimal fake DOM, so a broken script list, a renamed export or a bad option is caught
// without a device. It cannot replace trying the app on a phone: WebView itself is not here.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.resolve(__dirname, '..', '..');
const pagePath = path.join(root, 'android', 'SpellboundFit', 'app', 'src', 'main', 'assets', 'fx', 'effects.html');
const html = fs.readFileSync(pagePath, 'utf8');

function boot() {
  const calls = [];
  const queue = [];
  const clock = { t: 0 };
  const surface = (name) => ({
    name,
    width: 0,
    height: 0,
    style: {},
    getContext: () => ({
      imageSmoothingEnabled: false,
      putImageData: (img) => calls.push({ name, op: 'put', w: img.width, h: img.height }),
      drawImage: () => calls.push({ name, op: 'draw' }),
      clearRect: () => {},
    }),
  });
  const screen = surface('screen');
  const sandbox = {
    console,
    document: {
      getElementById: (id) => (id === 'screen' ? screen : null),
      createElement: () => surface('scratch'),
    },
    ImageData: class { constructor(data, width, height) { this.data = data; this.width = width; this.height = height; } },
    requestAnimationFrame: (fn) => { queue.push(fn); return queue.length; },
    cancelAnimationFrame: () => { queue.length = 0; },
    performance: { now: () => clock.t },
    devicePixelRatio: 3,
    Uint8ClampedArray,
    Uint8Array,
    Float32Array,
    Float64Array,
    Math,
  };
  sandbox.self = sandbox;
  sandbox.window = sandbox;
  vm.createContext(sandbox);

  // Execute scripts in page order: external files from fx/, then the inline block.
  const tags = [...html.matchAll(/<script(?: src="([^"]+)")?>([\s\S]*?)<\/script>/g)];
  const external = [];
  for (const [, src, inline] of tags) {
    if (src) {
      external.push(src);
      const file = path.join(root, 'fx', src);
      assert.ok(fs.existsSync(file), `${src} referenced by effects.html must exist in fx/`);
      vm.runInContext(fs.readFileSync(file, 'utf8'), sandbox, { filename: src });
    } else if (inline.trim()) {
      vm.runInContext(inline, sandbox, { filename: 'effects.html' });
    }
  }
  const step = (ms) => { clock.t += ms; const fn = queue.shift(); if (fn) fn(); };
  return { sandbox, screen, calls, queue, step, external };
}

test('page loads the shared scripts in dependency order', () => {
  const { external } = boot();
  assert.deepEqual(external, ['font5x7.js', 'spellbound-fx.js', 'render-raster.js', 'render-canvas.js']);
});

test('page autoplays a zap and draws frames into the canvas', () => {
  const { sandbox, screen, calls, step } = boot();
  assert.equal(typeof sandbox.SpellboundApp.play, 'function');
  assert.equal(screen.style.width, '390px', 'sized for the watch face; CSS stretches it to the frame');
  assert.equal(screen.width, 390 * 2, 'device pixel ratio is capped at 2 to keep phones smooth');
  step(16);
  assert.ok(calls.some((c) => c.op === 'put'), 'a frame was rendered');
  assert.ok(calls.some((c) => c.op === 'draw' && c.name === 'screen'), 'and blitted to the visible canvas');
});

test('play() switches between zap and like for each client and ignores bad input', () => {
  const { sandbox, screen, calls, step } = boot();
  for (const options of [
    { kind: 'like', client: 'mialuna', author: 'giulia', note: 'liked your story' },
    { kind: 'zap', client: 'mialuna', amount: 21, author: 'luna' },
    { kind: 'zap', client: 'outkast', amount: 1000000, author: 'npub1q...z4p' },
    { kind: 'like', client: 'outkast', author: 'satoshi' },
    { kind: 'nonsense', client: 'nobody', amount: 'abc' },
    {},
    undefined,
  ]) {
    calls.length = 0;
    sandbox.SpellboundApp.play(options);
    step(16);
    step(400);
    assert.ok(calls.some((c) => c.op === 'put'), 'renders for ' + JSON.stringify(options));
  }
  sandbox.SpellboundApp.play({ kind: 'zap', round: true });
  assert.equal(screen.width, 450 * 2, 'round face is 450 px wide');
});

test('pause stops scheduling frames and resume continues', () => {
  const { sandbox, queue, calls, step } = boot();
  step(16);
  sandbox.SpellboundApp.pause();
  assert.equal(queue.length, 0, 'pause cancels the pending frame');
  const rendered = calls.length;
  sandbox.SpellboundApp.resume();
  step(16);
  assert.ok(calls.length > rendered, 'resume draws again');
});

test('the page cannot reach out: no remote URLs, no forms, no frames', () => {
  assert.doesNotMatch(html, /https?:\/\//i);
  assert.doesNotMatch(html, /<(iframe|form|link|img|object|embed)\b/i);
});
