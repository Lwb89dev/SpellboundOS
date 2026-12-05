'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const Fx = require('../spellbound-fx.js');
const Font = require('../font5x7.js');

function walk(value, visit, path) {
  if (typeof value === 'number') visit(value, path);
  else if (Array.isArray(value)) value.forEach((v, i) => walk(v, visit, path + '[' + i + ']'));
  else if (value && typeof value === 'object') for (const k of Object.keys(value)) walk(value[k], visit, path + '.' + k);
}

function assertFinite(scene, label) {
  walk(scene, (n, p) => assert.ok(Number.isFinite(n), `${label}: non-finite number at ${p}`), 'scene');
}

// The leader channel is the dim blue-white prefix of the main bolt; the random
// micro-forks drawn ahead of its tip are deliberately excluded.
const leaderTipY = (scene) => {
  const ch = scene.items.find((it) => it.k === 'line' && it.glow === 8 && it.c[0] === 0.7 && it.c[1] === 0.85);
  return ch ? ch.pts[ch.pts.length - 1][1] : null;
};

const popcount = (v) => { let n = 0; for (let x = v; x; x >>= 1) n += x & 1; return n; };

test('formatAmount groups thousands and compacts huge values', () => {
  assert.equal(Fx.formatAmount(0), '0');
  assert.equal(Fx.formatAmount(21), '21');
  assert.equal(Fx.formatAmount(21000), '21,000');
  assert.equal(Fx.formatAmount(1500000), '1,500,000');
  assert.equal(Fx.formatAmount(12500000), '12.5M');
  assert.equal(Fx.formatAmount(250000000), '250M');
  assert.equal(Fx.formatAmount(-5), '0');
  assert.equal(Fx.formatAmount('abc'), '0');
  assert.equal(Fx.formatAmount(4294967295), '4.3B', 'a full u32 amount stays short');
  assert.equal(Fx.formatAmount(1e15), '1000T');
  assert.equal(Fx.formatAmount(Infinity), '0');
  assert.equal(Fx.formatAmount(NaN), '0');
});

test('hostile or absurd options never break an effect', () => {
  assert.equal(Fx.createZap({ amount: Infinity }).text, 'ZAP', 'infinite amount is treated as unknown');
  for (const client of ['__proto__', 'constructor', 'toString', 'hasOwnProperty']) {
    const z = Fx.createZap({ amount: 21, client, seed: 1 });
    assert.equal(z.theme, 'default', client + ' falls back to the generic theme');
    z.frame(2.5);
    Fx.createLike({ client, seed: 1 }).frame(1.5);
  }
});

test('zapTier grows with the amount', () => {
  const tiers = [21, 100, 1000, 21000, 100000, 5e6].map(Fx.zapTier);
  assert.deepEqual(tiers, [0, 1, 2, 3, 4, 4]);
});

test('same seed is deterministic, different seed differs, frames are pure', () => {
  const a = Fx.createZap({ amount: 21000, seed: 7 });
  const b = Fx.createZap({ amount: 21000, seed: 7 });
  const c = Fx.createZap({ amount: 21000, seed: 8 });
  for (const t of [0.1, 0.5, 0.82, 1.4, 2.8]) {
    assert.equal(JSON.stringify(a.frame(t)), JSON.stringify(b.frame(t)), 't=' + t);
  }
  assert.notEqual(JSON.stringify(a.frame(0.9)), JSON.stringify(c.frame(0.9)));
  const first = JSON.stringify(a.frame(1.1));
  a.frame(0.2);
  assert.equal(JSON.stringify(a.frame(1.1)), first, 'frame(t) must not depend on call history');
});

test('bolt runs from above the top edge down to the impact point without branching past the ground', () => {
  const z = Fx.createZap({ amount: 21000, seed: 3 });
  const [x1, y1] = z.strikePoint;
  const main = z.bolt.main;
  assert.ok(main[0][1] <= 0, 'bolt must start at the top of the screen');
  assert.deepEqual(main[main.length - 1], [x1, y1]);
  assert.ok(y1 > z.height * 0.5 && y1 < z.height * 0.8, 'impact lands in the lower screen');
  for (let i = 1; i < main.length; i++) assert.ok(main[i][1] >= main[i - 1][1], 'channel never climbs back up');
  assert.ok(z.bolt.branches.length >= 3);
  for (const br of z.bolt.branches) {
    assert.ok(br.pts.every((p) => p[1] < y1), 'branches stay above the ground');
    if (br.level === 0) assert.ok(main.some((p) => p[0] === br.pts[0][0] && p[1] === br.pts[0][1]), 'branch forks from the channel');
  }
});

test('stepped leader only ever advances, then the return stroke lights the whole channel', () => {
  const z = Fx.createZap({ amount: 21000, seed: 3 });
  const impact = z.strikePoint[1];
  assert.equal(leaderTipY(z.frame(0.2)), null, 'no leader channel before it is released');
  let last = -Infinity;
  let advanced = 0;
  for (let t = 0.32; t <= 0.77; t += 0.01) {
    const y = leaderTipY(z.frame(t));
    assert.notEqual(y, null, 'leader channel present at t=' + t);
    assert.ok(y >= last - 1e-9, `leader receded at t=${t}`);
    if (y > last) advanced++;
    last = y;
  }
  assert.ok(advanced >= 5, 'the leader advances in several distinct steps');
  assert.ok(Math.abs(last - impact) < 1, 'the leader reaches the ground just before the strike');
  assert.ok(!z.frame(0.5).items.some((i) => i.pts === z.bolt.main), 'channel is partial mid-descent');
  const strike = z.frame(z.timeline.strike + 0.01);
  assert.ok(strike.items.some((i) => i.pts === z.bolt.main), 'full channel at the return stroke');
  assert.ok(strike.flash && strike.flash.a > 0.1, 'screen flashes on the strike');
  assert.equal(z.frame(0.3).flash, null, 'no flash before the strike');
});

test('the strike shakes the camera and bigger zaps shake harder', () => {
  const small = Fx.createZap({ amount: 21, seed: 5 });
  const big = Fx.createZap({ amount: 210000, seed: 5 });
  const peak = (z) => {
    let m = 0;
    for (let t = z.timeline.strike; t < z.timeline.strike + 0.2; t += 1 / 60) {
      const [dx, dy] = z.frame(t).shake;
      m = Math.max(m, Math.hypot(dx, dy));
    }
    return m;
  };
  assert.ok(peak(small) > 0, 'even a small zap rattles the screen');
  assert.ok(peak(big) > peak(small), 'a 210k zap shakes harder than a 21 sat zap');
  assert.deepEqual(small.frame(0.2).shake, [0, 0]);
});

test('the amount is built from exactly the font cells of its text and ignites outward from the impact', () => {
  const z = Fx.createZap({ amount: 21000, seed: 11 });
  assert.equal(z.text, '21,000');
  let expected = 0;
  for (const ch of z.text) for (const col of Font.COLUMNS[ch.charCodeAt(0) - Font.FIRST]) expected += popcount(col);
  assert.equal(z.cells.length, expected, 'one cell per set font bit');
  assert.ok(z.cells.every((c) => c.x > 0 && c.x < z.width && c.y > z.strikePoint[1]), 'digits sit below the impact point');

  const [x1, y1] = z.strikePoint;
  const dist = (c) => Math.hypot(c.x - x1, c.y - y1);
  const sorted = z.cells.slice().sort((a, b) => dist(a) - dist(b));
  const span = dist(sorted[sorted.length - 1]) - dist(sorted[0]);
  let checked = 0;
  for (let i = 0; i < sorted.length; i += 3) {
    for (let j = i + 1; j < sorted.length; j += 5) {
      if (dist(sorted[j]) - dist(sorted[i]) > span * 0.3) {
        assert.ok(sorted[i].tc < sorted[j].tc, 'nearer cells must ignite before farther ones');
        checked++;
      }
    }
  }
  assert.ok(checked > 50, 'ordering check exercised enough pairs');
  assert.ok(Math.min(...z.cells.map((c) => c.tc)) > z.timeline.strike, 'nothing ignites before the strike');
  assert.ok(Math.max(...z.cells.map((c) => c.tc)) <= z.timeline.ignite1 + 0.03);
});

test('lit digit dots grow monotonically until the whole number is formed', () => {
  const z = Fx.createZap({ amount: 21000, seed: 11 });
  const key = new Set(z.cells.map((c) => c.x.toFixed(3) + ',' + c.y.toFixed(3)));
  const lit = (t) => z.frame(t).items.filter((i) => i.k === 'dot' && key.has(i.x.toFixed(3) + ',' + i.y.toFixed(3))).length;
  assert.equal(lit(z.timeline.strike + 0.01), 0);
  let prev = 0;
  for (let t = 0.9; t <= 2.6; t += 0.1) {
    const n = lit(t);
    assert.ok(n >= prev, `a cell went dark at t=${t}`);
    prev = n;
  }
  assert.equal(lit(z.timeline.ignite1 + 0.1), z.cells.length, 'every cell is lit once ignition completes');
  assert.ok(lit(1.4) > 0 && lit(1.4) < z.cells.length, 'the number is partially formed mid-wave');
});

test('bigger zaps get a branchier bolt, more sparks and more strokes', () => {
  const small = Fx.createZap({ amount: 21, seed: 9 });
  const big = Fx.createZap({ amount: 210000, seed: 9 });
  assert.ok(big.tier > small.tier);
  assert.ok(big.bolt.branches.length > small.bolt.branches.length);
  const sparksAt = (z) => z.frame(z.timeline.strike + 0.15).items.filter((i) => i.k === 'line' && i.glow > 0 && i.glow < 4 * (z.width / 390) + 1e-9 && i.w < 3).length;
  assert.ok(sparksAt(big) > sparksAt(small));
  const flashAt = (z, t) => (z.frame(t).flash || { a: 0 }).a;
  assert.ok(flashAt(big, big.timeline.strike + 0.01) > flashAt(small, small.timeline.strike + 0.01));
  assert.ok(flashAt(big, big.timeline.strike + 0.34) > 0.01, 'a 210k zap re-strikes late');
  assert.ok(flashAt(small, small.timeline.strike + 0.34) < 0.01, 'a 21 sat zap does not');
});

test('client themes tint the labels and rings with their own palette', () => {
  const o = Fx.createZap({ amount: 100, client: 'outkast', seed: 1 });
  const m = Fx.createZap({ amount: 100, client: 'mialuna', seed: 1 });
  assert.deepEqual(Fx.themes.outkast.accent.map((c) => Math.round(c * 255)), [0xff, 0x62, 0x38], 'Outkast orange');
  assert.deepEqual(Fx.themes.mialuna.accent.map((c) => Math.round(c * 255)), [0xef, 0xa1, 0xac], 'Mialuna twilight rose');
  const rings = (z) => z.frame(z.timeline.strike + 0.3).items.filter((i) => i.k === 'ring');
  assert.notDeepEqual(rings(o).map((r) => r.c), rings(m).map((r) => r.c).map(() => Fx.themes.outkast.accent));
  assert.deepEqual(rings(o)[1].c, Fx.themes.outkast.accent);
  assert.deepEqual(rings(m)[1].c, Fx.themes.mialuna.accent);
  assert.equal(Fx.themeOf('nope').id, 'default');
});

test('every frame of every effect is finite, including the endless idle loop', () => {
  for (const amount of [0, 21, 21000, 12345678]) {
    const z = Fx.createZap({ amount, client: 'outkast', author: 'a-very-long-author-name-that-needs-ellipsizing', seed: 2 });
    for (let t = 0; t < 4; t += 0.07) assertFinite(z.frame(t), `zap ${amount} t=${t}`);
    assertFinite(z.frame(1e4), 'zap idle');
  }
  const l = Fx.createLike({ client: 'mialuna', author: 'x', note: 'liked your story', seed: 4 });
  for (let t = 0; t < 4; t += 0.05) assertFinite(l.frame(t), `like t=${t}`);
  assertFinite(l.frame(1e4), 'like idle');
});

test('like heart blooms with overshoot, beats, and drifts little hearts up', () => {
  const l = Fx.createLike({ client: 'outkast', seed: 4 });
  const heartWidth = (t) => {
    let w = 0;
    for (const it of l.frame(t).items) {
      if (it.k !== 'poly' || it.pts.length !== 72) continue;
      const xs = it.pts.map((p) => p[0]);
      w = Math.max(w, Math.max(...xs) - Math.min(...xs));
    }
    return w;
  };
  assert.equal(heartWidth(0.1), 0, 'no filled heart while the comet is still tracing');
  const overshoot = heartWidth(0.3 + 0.45 * 0.65);
  const settled = heartWidth(1.95 + 0.5);
  assert.ok(overshoot > settled * 1.02, 'spring overshoot before settling');
  assert.ok(heartWidth(l.timeline.beat + 0.001) > heartWidth(l.timeline.beat + 0.6) * 1.05, 'the heart pulses on the beat');
  const floaters = (t) => l.frame(t).items.filter((i) => i.k === 'poly' && i.pts.length === 16).length;
  assert.ok(floaters(1.8) > 0 && floaters(10.3) > 0, 'little hearts keep rising while idle');
  assert.ok(l.frame(0.1).items.some((i) => i.k === 'line'), 'a comet trail is drawn first');
  assert.ok(l.frame(l.timeline.burst + 0.2).items.filter((i) => i.k === 'ring').length === 2, 'two burst rings');
});

test('a zap whose amount is unknown says ZAP instead of a false 0', () => {
  const z = Fx.createZap({ amount: 0, client: 'mialuna', seed: 2 });
  assert.equal(z.known, false);
  assert.equal(z.text, 'ZAP');
  assert.ok(z.cells.length > 0);
  const known = Fx.createZap({ amount: 21, seed: 2 });
  assert.equal(known.known, true);
  assert.equal(known.text, '21');
  for (let t = 0; t <= z.duration; t += 0.25) {
    for (const it of z.frame(t).items) {
      for (const p of it.pts || []) assert.ok(Number.isFinite(p[0]) && Number.isFinite(p[1]));
    }
  }
});

test('create() dispatches and rejects unknown kinds', () => {
  assert.equal(Fx.create('zap', { amount: 1 }).kind, 'zap');
  assert.equal(Fx.create('like', {}).kind, 'like');
  assert.throws(() => Fx.create('comment', {}), /unknown effect kind/);
});

test('text helper lays glyphs out on the watch font grid', () => {
  const t = Fx.textCells('1', 10, 100, 100);
  assert.equal(t.width, 50);
  assert.equal(t.height, 70);
  assert.equal(t.cells.length, [0x00, 0x42, 0x7f, 0x40, 0x00].reduce((n, c) => n + popcount(c), 0));
  assert.equal(Fx.fitCell('21,000', 327, 9), 9);
  assert.equal(Fx.fitCell('1,234,567', 327, 9), 6);
});
