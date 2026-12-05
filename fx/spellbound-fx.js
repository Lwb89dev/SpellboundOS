'use strict';
/*
 * SpellboundFx -- deterministic eye-candy simulations for Nostr reactions.
 *
 * Two effects are provided, both pure functions of time (no hidden state, so
 * any frame can be rendered, scrubbed or replayed and the same seed always gives
 * the same picture):
 *
 *   createZap(...)   a stepped leader tears down through the black sky, the
 *                    return stroke slams into the lower screen and the released
 *                    energy races along the ground and ignites the zap amount,
 *                    one pixel cell at a time.
 *   createLike(...)  an energy comet traces a heart, which blooms, bursts into
 *                    rings and sparks and then beats while tiny hearts drift up.
 *
 * An effect's frame(t) returns a "scene": a list of light primitives (glowing
 * lines, dots, rings, filled polygons) that a renderer composites additively.
 * Renderers live in render-canvas.js (browser / Android WebView) and
 * render-raster.js (Node, used for tests and PNG proofs).
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory(require('./font5x7.js'));
  else root.SpellboundFx = factory(root.SpellboundFont);
})(typeof self !== 'undefined' ? self : this, function (Font) {
  const VERSION = 1;

  /* ------------------------------------------------------------ utilities */

  function mulberry32(seed) {
    let a = seed >>> 0;
    return function () {
      a = (a + 0x6d2b79f5) >>> 0;
      let t = a;
      t = Math.imul(t ^ (t >>> 15), t | 1);
      t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }

  function hash2(a, b) {
    let h = (Math.imul(a | 0, 0x9e3779b1) ^ Math.imul(b | 0, 0x85ebca6b)) >>> 0;
    h ^= h >>> 15;
    h = Math.imul(h, 0x2c1b3c6d);
    h ^= h >>> 12;
    h = Math.imul(h, 0x297a2d39);
    h ^= h >>> 15;
    return h >>> 0;
  }

  // A fresh generator keyed by (seed, purpose, tick): per-frame randomness that
  // stays a pure function of the timeline.
  function frameRng(seed, tag, tick) {
    return mulberry32(hash2(hash2(seed, tag), tick));
  }

  const clamp = (v, lo, hi) => (v < lo ? lo : v > hi ? hi : v);
  const lerp = (a, b, t) => a + (b - a) * t;
  const smoothstep = (a, b, v) => {
    const t = clamp((v - a) / (b - a), 0, 1);
    return t * t * (3 - 2 * t);
  };
  const easeOutCubic = (t) => 1 - Math.pow(1 - clamp(t, 0, 1), 3);
  const easeOutBack = (t) => {
    const c1 = 1.70158;
    const c3 = c1 + 1;
    const u = clamp(t, 0, 1) - 1;
    return 1 + c3 * u * u * u + c1 * u * u;
  };
  const mixColor = (a, b, t) => [lerp(a[0], b[0], t), lerp(a[1], b[1], t), lerp(a[2], b[2], t)];

  /* --------------------------------------------------------------- themes */

  const hex = (v) => [((v >> 16) & 255) / 255, ((v >> 8) & 255) / 255, (v & 255) / 255];

  // Palettes come from the two clients: Outkast (orange #ff6238 on charcoal
  // #101114) and Mialuna (twilight rose, muted lavender, moonlight cream).
  const THEMES = {
    default: {
      id: 'default', name: 'Nostr',
      accent: hex(0x8a6cff), accent2: hex(0x00d2d3), sky: hex(0x4a5cff),
      heartEdge: hex(0xe0264f), heartCore: hex(0xff8fa6),
    },
    outkast: {
      id: 'outkast', name: 'Outkast',
      accent: hex(0xff6238), accent2: hex(0xffb86b), sky: hex(0x5b48ff),
      heartEdge: hex(0xff2e22), heartCore: hex(0xff9a62),
    },
    mialuna: {
      id: 'mialuna', name: 'Mialuna',
      accent: hex(0xefa1ac), accent2: hex(0xa49bbe), sky: hex(0x6f6bd8),
      heartEdge: hex(0xdc3f74), heartCore: hex(0xffa3bd), cream: hex(0xfff3df),
    },
  };

  function themeOf(client) {
    // Own keys only: "constructor" or "__proto__" must not resolve to Object internals.
    const key = String(client || '').toLowerCase();
    return Object.prototype.hasOwnProperty.call(THEMES, key) ? THEMES[key] : THEMES.default;
  }

  // The electric palette is constant; the client only tints sky and accents.
  const BOLT_CORE = [1, 1, 1];
  const BOLT_MID = [0.55, 0.8, 1];
  const BOLT_OUTER = [0.46, 0.36, 1];
  const GOLD = [1, 0.8, 0.25];
  const GOLD_HOT = [1, 0.95, 0.7];
  const EMBER = [1, 0.5, 0.12];

  /* ----------------------------------------------------- scene primitives */

  const line = (pts, w, c, a, glow, gg) => ({ k: 'line', pts, w, c, a, glow: glow || 0, gg: gg == null ? 0.6 : gg });
  const dot = (x, y, r, c, a, glow, gg) => ({ k: 'dot', x, y, r, c, a, glow: glow || 0, gg: gg == null ? 0.7 : gg });
  const ring = (x, y, rx, ry, w, c, a, glow) => ({ k: 'ring', x, y, rx, ry, w, c, a, glow: glow || 0 });
  const poly = (pts, c, c2, a, glow) => ({ k: 'poly', pts, c, c2: c2 || c, a, glow: glow || 0 });
  const cellsItem = (pts, size, c, a, glow) => ({ k: 'cells', pts, size, c, a, glow: glow || 0 });

  /* ------------------------------------------------------------- amounts */

  function toSats(value) {
    const n = Number(value);
    return Number.isFinite(n) ? Math.max(0, Math.floor(n)) : 0;
  }

  function formatAmount(sats) {
    const n = toSats(sats);
    if (n >= 10000000) {
      // Compact to at most four characters before the suffix: 12.5M, 250M, 4.3B, 21T.
      const units = [[1e12, 'T'], [1e9, 'B'], [1e6, 'M']];
      for (let i = 0; i < units.length; i++) {
        const v = n / units[i][0];
        if (v >= 1 || i === units.length - 1) {
          return (v >= 100 ? String(Math.round(v)) : String(Math.round(v * 10) / 10)) + units[i][1];
        }
      }
    }
    return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  }

  // 0 (<100 sats) .. 4 (>=100k sats). Bigger zaps get a thicker, branchier bolt,
  // more strokes, more sparks and a harder shake.
  function zapTier(sats) {
    const n = Math.max(1, toSats(sats));
    return clamp(Math.floor(Math.log10(n)) - 1, 0, 4);
  }

  /* ----------------------------------------------------------- 5x7 text */

  const ADVANCE = Font.WIDTH + 1;

  function glyphColumns(ch) {
    const code = ch.charCodeAt(0) - Font.FIRST;
    return Font.COLUMNS[code >= 0 && code < Font.COLUMNS.length ? code : 0x3f - Font.FIRST];
  }

  // Cell centres of `str` rendered in the watch font, centred on (cx, cy).
  function textCells(str, cell, cx, cy) {
    const n = str.length;
    const width = (n * ADVANCE - 1) * cell;
    const height = Font.HEIGHT * cell;
    const x0 = cx - width / 2;
    const y0 = cy - height / 2;
    const cells = [];
    for (let i = 0; i < n; i++) {
      const cols = glyphColumns(str[i]);
      for (let col = 0; col < Font.WIDTH; col++) {
        for (let row = 0; row < Font.HEIGHT; row++) {
          if ((cols[col] >> row) & 1) {
            cells.push([x0 + (i * ADVANCE + col + 0.5) * cell, y0 + (row + 0.5) * cell, i]);
          }
        }
      }
    }
    return { cells, width, height, x0, y0 };
  }

  function fitCell(str, maxWidth, maxCell) {
    const span = str.length * ADVANCE - 1;
    return Math.max(2, Math.min(maxCell, Math.floor(maxWidth / span)));
  }

  function ellipsize(str, maxChars) {
    const s = String(str == null ? '' : str);
    return s.length <= maxChars ? s : s.slice(0, Math.max(1, maxChars - 2)) + '..';
  }

  /* ------------------------------------------------------ jagged geometry */

  function displace(a, b, rng, depth, rough, out) {
    if (depth === 0) {
      out.push(b.slice());
      return;
    }
    const dx = b[0] - a[0];
    const dy = b[1] - a[1];
    const len = Math.hypot(dx, dy) || 1;
    const off = (rng() - 0.5) * 2 * len * rough;
    const mid = [(a[0] + b[0]) / 2 - (dy / len) * off, (a[1] + b[1]) / 2 + (dx / len) * off];
    mid[1] = clamp(mid[1], Math.min(a[1], b[1]), Math.max(a[1], b[1]));
    displace(a, mid, rng, depth - 1, rough * 0.62, out);
    displace(mid, b, rng, depth - 1, rough * 0.62, out);
  }

  function jaggedPath(a, b, rng, depth, rough) {
    const out = [a.slice()];
    displace(a, b, rng, depth, rough, out);
    return out;
  }

  function cumulative(pts) {
    const cum = [0];
    for (let i = 1; i < pts.length; i++) {
      cum.push(cum[i - 1] + Math.hypot(pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1]));
    }
    return cum;
  }

  // Polyline from the start up to arc length `dist` (last point interpolated).
  function prefix(pts, cum, dist) {
    if (dist <= 0) return [pts[0].slice()];
    const out = [pts[0].slice()];
    for (let i = 1; i < pts.length; i++) {
      if (cum[i] <= dist) {
        out.push(pts[i].slice());
      } else {
        const seg = cum[i] - cum[i - 1] || 1;
        const f = (dist - cum[i - 1]) / seg;
        out.push([lerp(pts[i - 1][0], pts[i][0], f), lerp(pts[i - 1][1], pts[i][1], f)]);
        break;
      }
    }
    return out;
  }

  function jitterArc(a, b, rng, segments, amp) {
    const pts = [a.slice()];
    const dx = b[0] - a[0];
    const dy = b[1] - a[1];
    const len = Math.hypot(dx, dy) || 1;
    for (let i = 1; i < segments; i++) {
      const f = i / segments;
      const off = (rng() - 0.5) * 2 * amp * Math.sin(Math.PI * f);
      pts.push([a[0] + dx * f - (dy / len) * off, a[1] + dy * f + (dx / len) * off]);
    }
    pts.push(b.slice());
    return pts;
  }

  /* ---------------------------------------------------------------- bolt */

  function generateBolt(rng, spec) {
    const { x0, y0, x1, y1, width, tier, unit } = spec;
    const main = jaggedPath([x0, y0], [x1, y1], rng, 5, 0.3);
    const cum = cumulative(main);
    const total = cum[cum.length - 1];
    const count = 3 + tier * 2;
    const branches = [];
    const used = new Set();
    for (let k = 0; k < count; k++) {
      let idx = 0;
      for (let tries = 0; tries < 8; tries++) {
        idx = Math.floor(main.length * (0.12 + rng() * 0.7));
        if (!used.has(idx)) break;
      }
      used.add(idx);
      const origin = main[idx];
      // Branch direction is measured from straight down (20..60 degrees), so
      // forks fan out and downward instead of running flat across the sky.
      const phi = (rng() < 0.5 ? -1 : 1) * (0.35 + rng() * 0.7);
      const bx = Math.sin(phi);
      const by = Math.cos(phi);
      const reach = (60 + rng() * 90 + tier * 12) * unit;
      const end = [clamp(origin[0] + bx * reach, 4 * unit, width - 4 * unit), Math.min(origin[1] + by * reach, y1 - 6 * unit)];
      if (end[1] <= origin[1] + 6 * unit) continue;
      const pts = jaggedPath(origin.slice(), end, rng, 4, 0.26);
      const parent = branches.length;
      branches.push({ pts, cum: cumulative(pts), fork: cum[idx] / total, parent: -1, anchor: 0, level: 0 });
      if (tier >= 2 && rng() < 0.55 && pts.length > 6) {
        const at = Math.floor(pts.length * (0.4 + rng() * 0.3));
        const o2 = pts[at];
        const sign = rng() < 0.5 ? -1 : 1;
        const e2 = [clamp(o2[0] + sign * (24 + rng() * 40) * unit, 4 * unit, width - 4 * unit), Math.min(o2[1] + (20 + rng() * 50) * unit, y1 - 6 * unit)];
        if (e2[1] > o2[1] + 4 * unit) {
          const p2 = jaggedPath(o2.slice(), e2, rng, 3, 0.25);
          branches.push({ pts: p2, cum: cumulative(p2), fork: cum[idx] / total, parent, anchor: branches[parent].cum[at], level: 1 });
        }
      }
    }
    return { main, cum, total, branches };
  }

  // Stepped leader: bursts of advance separated by pauses, ending in a short
  // hover before the return stroke.
  function buildLeader(rng, t0, t1, steps) {
    const move = 0.014;
    const advance = [];
    const pause = [];
    let sa = 0;
    let sp = 0;
    for (let i = 0; i < steps; i++) {
      advance.push(0.4 + rng() * 1.2);
      pause.push(i === steps - 1 ? 0.7 : 0.3 + rng() * 1.3);
      sa += advance[i];
      sp += pause[i];
    }
    const budget = t1 - t0 - steps * move;
    const out = [];
    let t = t0;
    let p = 0;
    for (let i = 0; i < steps; i++) {
      const p1 = p + advance[i] / sa;
      out.push({ t0: t, t1: t + move, p0: p, p1 });
      t += move + (pause[i] / sp) * budget;
      p = p1;
    }
    return out;
  }

  function leaderProgress(steps, t) {
    if (t < steps[0].t0) return 0;
    let p = 0;
    for (const s of steps) {
      if (t < s.t0) return p;
      if (t < s.t1) return lerp(s.p0, s.p1, (t - s.t0) / (s.t1 - s.t0));
      p = s.p1;
    }
    return p;
  }

  function leaderTimeAt(steps, f) {
    for (const s of steps) if (f <= s.p1) return s.t0 + ((f - s.p0) / (s.p1 - s.p0)) * (s.t1 - s.t0);
    return steps[steps.length - 1].t1;
  }

  /* ------------------------------------------------------------------ zap */

  function createZap(options) {
    options = options || {};
    const W = options.width || 390;
    const H = options.height || 450;
    const amount = toSats(options.amount);
    const theme = themeOf(options.client);
    const seed = (options.seed != null ? options.seed : hash2(amount, 0x5a9)) >>> 0;
    // A notification may not carry the amount: show ZAP rather than a false "0".
    const known = amount > 0;
    const tier = known ? zapTier(amount) : 1;
    const U = Math.min(W, H) / 390;
    const rng = mulberry32(seed);

    const T = { leader0: 0.3, strike: 0.78, ignite0: 0.95, ignite1: 2.3, settle: 2.6 };
    const impactY = Math.round(H * 0.64);
    const digitsY = Math.round(H * 0.775);
    const x0 = W * (0.28 + 0.44 * rng());
    const x1 = W * (0.4 + 0.2 * rng());

    const bolt = generateBolt(rng, { x0, y0: -6 * U, x1, y1: impactY, width: W, tier, unit: U });
    const leader = buildLeader(rng, T.leader0, T.strike, 9 + Math.floor(rng() * 3));
    const GROW = 260 * U; // px/s a branch extends once the leader has passed its fork
    for (const b of bolt.branches) {
      b.start = b.parent < 0 ? leaderTimeAt(leader, b.fork) : bolt.branches[b.parent].start + b.anchor / GROW;
    }

    // Return strokes: [offset, amplitude, decay]. Big zaps re-strike more.
    const strokes = [[0, 1, 0.3], [0.11, 0.85, 0.22]];
    if (tier >= 2) strokes.push([0.21, 0.7, 0.2]);
    if (tier >= 4) strokes.push([0.33, 0.6, 0.25]);

    // Sparks thrown up from the impact point.
    const sparks = [];
    const sparkCount = 24 + tier * 28;
    for (let i = 0; i < sparkCount; i++) {
      const burst = i % 2 === 0 ? 0 : 0.11;
      sparks.push({
        t: T.strike + burst + rng() * 0.05,
        a: -Math.PI / 2 + (rng() - 0.5) * 2.4,
        v: (90 + rng() * (220 + tier * 50)) * U,
        life: 0.45 + rng() * 0.9,
        size: 1 + rng() * 1.6,
        heat: rng(),
      });
    }

    // The amount, as a block of energy cells. Cells ignite in order of their
    // distance from the impact point: a wavefront of electricity crossing the
    // number.
    const text = known ? formatAmount(amount) : 'ZAP';
    const cell = fitCell(text, W * 0.84, 9) * U;
    const block = textCells(text, cell, W / 2, digitsY);
    const cells = block.cells.map((c) => ({ x: c[0], y: c[1], glyph: c[2], tc: 0, phase: rng() }));
    let maxDist = 1;
    for (const c of cells) maxDist = Math.max(maxDist, Math.hypot(c.x - x1, c.y - impactY));
    for (const c of cells) {
      const d = Math.hypot(c.x - x1, c.y - impactY) / maxDist;
      c.tc = T.ignite0 + (T.ignite1 - T.ignite0) * Math.pow(d, 0.8) + (rng() - 0.5) * 0.05;
    }
    const motes = [];
    for (let i = 0; i < cells.length; i += 3) {
      const c = cells[i];
      const mx = (x1 + c.x) / 2;
      const my = (impactY + c.y) / 2;
      const sway = (rng() - 0.5) * 120 * U;
      motes.push({ cell: c, cx: mx + sway, cy: my - 30 * U * rng(), fly: 0.22 });
    }

    // Small status text under the amount.
    const labelCell = 2 * U;
    const labels = [];
    if (known) labels.push({ cells: textCells('SATS', labelCell, W / 2, H * 0.885).cells, c: GOLD, a: 0.85, at: 1.5 });
    const author = ellipsize(options.author || '', Math.floor((W * 0.9) / (ADVANCE * labelCell)));
    if (author) labels.push({ cells: textCells(author, labelCell, W / 2, H * 0.93).cells, c: [0.86, 0.88, 0.95], a: 0.8, at: 1.7 });
    labels.push({ cells: textCells(theme.name.toUpperCase(), labelCell, W / 2, H * 0.972).cells, c: theme.accent, a: 0.95, at: 1.9 });

    function channelBrightness(t) {
      const s = t - T.strike;
      if (s < 0) return 0;
      let b = 0;
      for (const [off, amp, tau] of strokes) {
        const u = s - off;
        if (u >= 0) b = Math.max(b, amp * Math.exp(-u / tau));
      }
      const n = frameRng(seed, 21, Math.floor(t * 45))();
      return b * (0.86 + 0.14 * n) + 0.2 * Math.exp(-s / 1.7);
    }

    function frame(t) {
      const items = [];
      const scene = { width: W, height: H, t, bg: [0, 0, 0], sky: null, flash: null, shake: [0, 0], items };
      const s = t - T.strike;
      const b = channelBrightness(t);

      // Camera shake on the return strokes.
      if (s >= 0 && s < 0.45) {
        const r = frameRng(seed, 11, Math.floor(t * 60));
        const amp = (1 + tier * 1.3) * U * Math.exp(-s / 0.22);
        scene.shake = [(r() - 0.5) * 2 * amp, (r() - 0.5) * 2 * amp];
      }

      // Sky glow above the origin of the bolt, and the full-screen flash.
      let skyA;
      if (t < T.strike) {
        const r = frameRng(seed, 3, Math.floor(t * 24));
        skyA = 0.03 + 0.08 * smoothstep(0, T.strike, t) * (0.4 + r());
      } else {
        skyA = 0.06 + 0.2 * Math.min(1, b);
      }
      scene.sky = { x: bolt.main[0][0], y: -0.05 * H, r: H * 0.5, c: mixColor(theme.sky, [0.5, 0.6, 1], 0.4), a: Math.min(1, skyA) };
      let flashA = 0;
      for (const [off, amp] of strokes) {
        const u = s - off;
        if (u >= 0) flashA += 0.2 * (1 + 0.12 * tier) * amp * amp * Math.exp(-u / 0.05);
      }
      if (flashA > 0.004) scene.flash = { c: [0.85, 0.9, 1], a: Math.min(0.9, flashA) };

      // Charge: crackle at the origin before the leader leaves.
      if (t >= 0.04 && t < T.strike) {
        const r = frameRng(seed, 4, Math.floor(t * 30));
        const charge = smoothstep(0.04, T.leader0, t);
        const o = bolt.main[0];
        items.push(dot(o[0], Math.max(2 * U, o[1] + 4 * U), (1 + 3 * charge) * U, BOLT_CORE, 0.55 + 0.4 * r(), 14 * U, 0.9));
        for (let i = 0; i < 3; i++) {
          const ang = Math.PI * (0.15 + 0.7 * r());
          const len = (6 + 12 * r()) * U * (0.4 + charge);
          items.push(line([[o[0], o[1] + 2 * U], [o[0] + Math.cos(ang) * len * (r() < 0.5 ? -1 : 1), o[1] + 2 * U + Math.sin(ang) * len]], 1.1 * U, BOLT_MID, 0.5 * charge + 0.1, 5 * U));
        }
      }

      // Stepped leader.
      if (t >= T.leader0 && t < T.strike) {
        const p = leaderProgress(leader, t);
        const ch = prefix(bolt.main, bolt.cum, p * bolt.total);
        items.push(line(ch, 1.5 * U, [0.7, 0.85, 1], 0.6, 8 * U, 0.7));
        const tip = ch[ch.length - 1];
        const r = frameRng(seed, 5, Math.floor(t * 40));
        items.push(dot(tip[0], tip[1], 2.6 * U, BOLT_CORE, 0.95, 13 * U, 0.9));
        for (let i = 0; i < 2; i++) {
          const ang = Math.PI * (0.25 + 0.5 * r());
          const len = (5 + 10 * r()) * U;
          items.push(line([tip.slice(), [tip[0] + Math.cos(ang) * len * (r() < 0.5 ? -1 : 1), tip[1] + Math.sin(ang) * len]], 1 * U, BOLT_MID, 0.7, 4 * U));
        }
        for (const br of bolt.branches) {
          if (t <= br.start) continue;
          const reveal = Math.min(br.cum[br.cum.length - 1], (t - br.start) * GROW);
          items.push(line(prefix(br.pts, br.cum, reveal), 1 * U, [0.6, 0.78, 1], 0.45, 5 * U, 0.6));
        }
        // Upward streamer from the ground meets the leader just before impact.
        const lead = T.strike - t;
        if (lead < 0.07) {
          const sr = frameRng(seed, 6, Math.floor(t * 60));
          const top = [x1 + (sr() - 0.5) * 8 * U, impactY - (26 + 14 * (1 - lead / 0.07)) * U];
          items.push(line(jitterArc([x1, impactY], top, sr, 4, 5 * U), 1.4 * U, BOLT_CORE, 0.85, 8 * U));
        }
      }

      // Return stroke and afterglow.
      if (t >= T.strike && b > 0.012) {
        const wob = 5 + tier * 0.9;
        items.push(line(bolt.main, wob * U, BOLT_OUTER, 0.55 * b, (14 + tier * 3) * U, 0.7));
        items.push(line(bolt.main, (2.8 + tier * 0.5) * U, BOLT_MID, Math.min(1, 0.95 * b), 6 * U, 0.7));
        items.push(line(bolt.main, (1.3 + tier * 0.3) * U, BOLT_CORE, Math.min(1, 1.2 * b), 2 * U, 0.5));
        for (const br of bolt.branches) {
          const k = br.level ? 0.7 : 1;
          items.push(line(br.pts, (2.2 + tier * 0.3) * U, BOLT_MID, 0.7 * b * k, 6 * U, 0.6));
          items.push(line(br.pts, 1 * U, BOLT_CORE, Math.min(1, 0.9 * b * k), 1.5 * U, 0.4));
        }
        items.push(dot(x1, impactY, (7 + tier * 2) * U, BOLT_CORE, Math.min(1, b), 30 * U, 1.1));
      }

      if (s >= 0) {
        // Expanding shock rings flattened onto the ground plane.
        for (let i = 0; i < 2; i++) {
          const tau = s - i * 0.1;
          if (tau < 0 || tau > 1.1) continue;
          const rx = (12 + W * 0.55 * easeOutCubic(tau / 1.1)) * U;
          const fade = Math.pow(1 - tau / 1.1, 1.5);
          items.push(ring(x1, impactY, rx, rx * 0.14, 2.2 * U, i ? theme.accent : GOLD_HOT, 0.9 * fade, 7 * U));
        }
        // Ground arcs: energy crawling both ways along the lower screen.
        for (const side of [-1, 1]) {
          const maxLen = (side < 0 ? x1 : W - x1) - 8 * U;
          const len = Math.min(maxLen, 420 * U * s);
          if (s < 0.03 || len < 4 * U) continue;
          const decay = Math.exp(-s / 0.75);
          if (decay < 0.05) continue;
          const r = frameRng(seed, 7 + (side > 0 ? 1 : 0), Math.floor(t * 30));
          const pts = [[x1, impactY]];
          const step = 14 * U;
          for (let d = step; d < len; d += step) {
            const amp = 11 * U * (1 - 0.4 * (d / maxLen));
            pts.push([x1 + side * d, impactY + (r() - 0.5) * 2 * amp]);
            if (r() < 0.3) {
              const up = (r() < 0.55 ? -1 : 1) * (10 + 16 * r()) * U;
              items.push(line([pts[pts.length - 1].slice(), [x1 + side * (d + 6 * U), impactY + up]], 1 * U, GOLD_HOT, 0.6 * decay, 4 * U));
            }
          }
          items.push(line(pts, 3.2 * U, GOLD, 0.55 * decay, 9 * U, 0.7));
          items.push(line(pts, 1.3 * U, BOLT_CORE, 0.9 * decay, 2 * U, 0.5));
        }
        // Sparks.
        for (const sp of sparks) {
          const a = t - sp.t;
          if (a < 0 || a > sp.life) continue;
          const px = (age) => x1 + Math.cos(sp.a) * sp.v * age;
          const py = (age) => impactY + Math.sin(sp.a) * sp.v * age + 0.5 * 620 * U * age * age;
          const x = px(a);
          const y = Math.min(py(a), impactY + 3 * U);
          const fade = 1 - a / sp.life;
          const heat = sp.heat * (1 - fade) + (1 - fade) * 0.3;
          const col = mixColor(mixColor(GOLD_HOT, GOLD, clamp(heat * 2, 0, 1)), EMBER, clamp(heat * 2 - 1, 0, 1));
          items.push(line([[px(Math.max(0, a - 0.035)), Math.min(py(Math.max(0, a - 0.035)), impactY + 3 * U)], [x, y]], sp.size * U, col, 0.9 * fade, 3 * U));
        }
      }

      // The amount: cells ignited by the energy wavefront.
      const lit = [];
      for (const c of cells) {
        const a = t - c.tc;
        if (a < 0) continue;
        lit.push(c);
        const flash = Math.exp(-a / 0.14);
        const breathe = 0.9 + 0.1 * Math.sin(2 * Math.PI * (t * 1.3 + c.phase));
        const col = mixColor(GOLD, GOLD_HOT, flash);
        items.push(dot(c.x, c.y, cell * 0.44 * (1 + 0.5 * flash), col, Math.min(1, breathe), cell * 1.1, 0.5 + 0.7 * flash));
      }

      // Motes of energy flying from the impact point into their cell.
      for (const m of motes) {
        const land = m.cell.tc;
        const launch = Math.max(T.strike + 0.02, land - m.fly);
        if (t < launch || t > land + 0.02) continue;
        const bez = (u) => {
          const k = clamp(u, 0, 1);
          const e = k * k * (3 - 2 * k);
          return [
            (1 - e) * (1 - e) * x1 + 2 * (1 - e) * e * m.cx + e * e * m.cell.x,
            (1 - e) * (1 - e) * impactY + 2 * (1 - e) * e * m.cy + e * e * m.cell.y,
          ];
        };
        const u = (t - launch) / Math.max(0.05, land - launch);
        const head = bez(u);
        const tail = bez(u - 0.22);
        items.push(line([tail, head], 1.6 * U, GOLD_HOT, 0.7, 5 * U));
        items.push(dot(head[0], head[1], 2.2 * U, BOLT_CORE, 0.95, 9 * U, 0.9));
      }

      // Feeder arcs from the impact point to the cells currently igniting.
      if (t > T.ignite0 - 0.05 && t < T.ignite1 + 0.15) {
        const r = frameRng(seed, 31, Math.floor(t * 30));
        const front = cells.filter((c) => Math.abs(t - c.tc) < 0.05);
        const want = Math.min(front.length, 2 + tier);
        for (let i = 0; i < want; i++) {
          const c = front[Math.floor(r() * front.length)];
          items.push(line(jitterArc([x1, impactY], [c.x, c.y], r, 6, 14 * U), 1.2 * U, GOLD_HOT, 0.55, 5 * U));
        }
      }

      // Idle crackle between neighbouring lit cells.
      if (t > T.ignite1 - 0.2 && lit.length > 8) {
        const r = frameRng(seed, 41, Math.floor(t * 14));
        const sparksNow = 1 + Math.floor(tier / 2);
        for (let i = 0; i < sparksNow; i++) {
          const a = lit[Math.floor(r() * lit.length)];
          const bcell = lit[Math.floor(r() * lit.length)];
          if (Math.hypot(a.x - bcell.x, a.y - bcell.y) < cell * 7 && a !== bcell) {
            items.push(line(jitterArc([a.x, a.y], [bcell.x, bcell.y], r, 3, cell * 0.9), 0.9 * U, GOLD_HOT, 0.55, 3 * U));
          }
        }
      }

      // Labels fade in once the number has formed.
      for (const lab of labels) {
        const a = smoothstep(lab.at, lab.at + 0.35, t);
        if (a > 0.01) items.push(cellsItem(lab.cells, labelCell * 0.86, lab.c, lab.a * a, labelCell * 0.6));
      }
      return scene;
    }

    return {
      kind: 'zap', width: W, height: H, amount, known, tier, text, seed, theme: theme.id,
      duration: T.settle + 0.4, timeline: T, bolt, cells, strikePoint: [x1, impactY],
      frame,
    };
  }

  /* ----------------------------------------------------------------- like */

  function heartPoints(cx, cy, s, n) {
    const pts = [];
    for (let i = 0; i < n; i++) {
      const th = Math.PI + (i / n) * 2 * Math.PI;
      const x = 16 * Math.pow(Math.sin(th), 3);
      const y = 13 * Math.cos(th) - 5 * Math.cos(2 * th) - 2 * Math.cos(3 * th) - Math.cos(4 * th);
      pts.push([cx + (s * x) / 17, cy - (s * y) / 17 + s * 0.31]);
    }
    return pts;
  }

  function createLike(options) {
    options = options || {};
    const W = options.width || 390;
    const H = options.height || 450;
    const theme = themeOf(options.client);
    const seed = (options.seed != null ? options.seed : 0x11ce) >>> 0;
    const U = Math.min(W, H) / 390;
    const rng = mulberry32(seed);
    const cx = W / 2;
    const cy = H * 0.37;
    const size = Math.min(W, H) * 0.26;
    const T = { trace: 0.4, bloom: 0.3, burst: 0.52, beat: 0.95 };

    const burst = [];
    for (let i = 0; i < 34; i++) {
      burst.push({
        a: rng() * Math.PI * 2,
        v: (60 + rng() * 200) * U,
        life: 0.7 + rng() * 0.7,
        size: 1 + rng() * 1.8,
        heart: rng() < 0.4,
        tone: rng(),
      });
    }
    const floatSeed = hash2(seed, 0xf10a7);

    const labelCell = 2 * U;
    const labels = [];
    labels.push({ cells: textCells('LIKE', 3 * U, W / 2, H * 0.705).cells, size: 3 * U, c: theme.heartEdge, a: 0.95, at: 1.0 });
    const author = ellipsize(options.author || '', Math.floor((W * 0.9) / (ADVANCE * labelCell)));
    if (author) labels.push({ cells: textCells(author, labelCell, W / 2, H * 0.775).cells, size: labelCell, c: [0.9, 0.9, 0.95], a: 0.85, at: 1.15 });
    const note = ellipsize(options.note || '', Math.floor((W * 0.9) / (ADVANCE * labelCell)));
    if (note) labels.push({ cells: textCells(note, labelCell, W / 2, H * 0.825).cells, size: labelCell, c: [0.62, 0.62, 0.7], a: 0.85, at: 1.3 });
    labels.push({ cells: textCells(theme.name.toUpperCase(), labelCell, W / 2, H * 0.978).cells, size: labelCell, c: theme.accent, a: 0.95, at: 1.4 });

    function pulse(t) {
      if (t < T.beat) return 0;
      const u = (t - T.beat) % 1;
      return Math.exp(-Math.pow(u / 0.07, 2)) + 0.6 * Math.exp(-Math.pow((u - 0.22) / 0.08, 2));
    }

    function frame(t) {
      const items = [];
      const scene = { width: W, height: H, t, bg: [0, 0, 0], sky: null, flash: null, shake: [0, 0], items };
      const beat = pulse(t);
      const bloom = clamp((t - T.bloom) / 0.45, 0, 1);
      const scale = t < T.bloom ? 0.55 : 0.55 + 0.45 * easeOutBack(bloom) + 0.075 * beat;
      const s = size * scale;

      scene.sky = { x: cx, y: cy, r: size * 2.4, c: mixColor(theme.heartEdge, theme.accent, 0.4), a: 0.06 + 0.1 * smoothstep(T.bloom, T.burst, t) + 0.07 * beat };
      if (t >= T.burst && t < T.burst + 0.3) scene.flash = { c: theme.heartCore, a: 0.16 * Math.exp(-(t - T.burst) / 0.09) };

      // Energy comet tracing the outline from the bottom tip.
      const outline = heartPoints(cx, cy, size * 0.55 + size * 0.45 * 0.55, 96);
      if (t < T.trace + 0.35) {
        const prog = clamp(t / T.trace, 0, 1);
        const eased = prog * prog * (3 - 2 * prog);
        const head = Math.max(1, Math.floor(eased * outline.length));
        const tailLen = Math.floor(outline.length * 0.28);
        const fadeOut = 1 - smoothstep(T.trace, T.trace + 0.35, t);
        for (let k = 0; k < 5; k++) {
          const from = Math.max(0, head - Math.floor((tailLen * (k + 1)) / 5));
          const to = Math.max(1, head - Math.floor((tailLen * k) / 5));
          if (to - from < 1) continue;
          items.push(line(outline.slice(from, to + 1), (3.2 - k * 0.45) * U, k === 0 ? [1, 1, 1] : theme.accent2, (0.95 - k * 0.17) * fadeOut, 9 * U, 0.7));
        }
        if (prog < 1) {
          const h = outline[Math.min(head, outline.length - 1)];
          items.push(dot(h[0], h[1], 3.4 * U, [1, 1, 1], 1, 16 * U, 1));
        }
      }

      // Bloom: gradient-filled heart that springs past its size and settles.
      if (t >= T.bloom) {
        const pts = heartPoints(cx, cy, s, 72);
        const glow = (7 + 6 * beat) * U;
        items.push(poly(pts, theme.heartEdge, theme.heartCore, smoothstep(T.bloom, T.bloom + 0.18, t), glow));
        // Thin neon rim keeps the silhouette crisp against its own halo.
        const rim = heartPoints(cx, cy, s, 96);
        rim.push(rim[0]);
        items.push(line(rim, 1.6 * U, theme.cream || theme.heartCore, 0.75 * smoothstep(T.bloom + 0.1, T.bloom + 0.35, t), 5 * U, 0.5));
        // Specular highlight on the left lobe.
        const hl = heartPoints(cx - s * 0.36, cy - s * 0.24, s * 0.16, 24).filter((_, i) => i % 1 === 0);
        items.push(poly(hl, [1, 1, 1], [1, 1, 1], 0.22 * smoothstep(T.bloom + 0.1, T.bloom + 0.4, t), 0));
      }

      // Burst: rings, sparks and little hearts.
      const bs = t - T.burst;
      if (bs >= 0) {
        for (let i = 0; i < 2; i++) {
          const tau = bs - i * 0.1;
          if (tau < 0 || tau > 0.8) continue;
          const r = size * (0.9 + 1.7 * easeOutCubic(tau / 0.8));
          items.push(ring(cx, cy + size * 0.1, r, r, (2.4 - i * 0.6) * U, i ? theme.accent2 : theme.accent, 0.85 * Math.pow(1 - tau / 0.8, 1.4), 8 * U));
        }
        for (const p of burst) {
          if (bs > p.life) continue;
          const drag = (1 - Math.exp(-2.2 * bs)) / 2.2;
          const r0 = size * 0.62;
          const x = cx + Math.cos(p.a) * (r0 + p.v * drag);
          const y = cy + size * 0.1 + Math.sin(p.a) * (r0 + p.v * drag) - 30 * U * bs * bs;
          const fade = 1 - bs / p.life;
          const col = mixColor(mixColor(theme.cream || theme.heartCore, theme.accent, p.tone), theme.accent2, p.tone * 0.5);
          if (p.heart) {
            items.push(poly(heartPoints(x, y, (4 + p.size * 2.6) * U, 16), col, col, 0.9 * fade, 4 * U));
          } else {
            items.push(dot(x, y, p.size * U * 1.2, col, fade, 6 * U, 0.8));
          }
        }
      }

      // Little hearts drifting up while the big one beats.
      if (t > T.beat) {
        const spacing = 0.32;
        const life = 1.7;
        for (let k = Math.max(0, Math.floor((t - life - T.beat) / spacing)); k <= Math.floor((t - T.beat) / spacing); k++) {
          const age = t - (T.beat + k * spacing);
          if (age < 0 || age > life) continue;
          const r = mulberry32(hash2(floatSeed, k));
          const ph = r() * 6.28;
          const x = cx + (r() - 0.5) * size * 1.3 + Math.sin(age * 4 + ph) * 9 * U;
          const y = cy - size * 0.3 - age * 62 * U;
          const fade = smoothstep(0, 0.25, age) * (1 - smoothstep(life * 0.6, life, age));
          const col = mixColor(theme.heartCore, theme.accent, r());
          items.push(poly(heartPoints(x, y, (4 + r() * 4) * U, 16), col, col, 0.85 * fade, 5 * U));
        }
      }

      for (const lab of labels) {
        const a = smoothstep(lab.at, lab.at + 0.35, t);
        if (a > 0.01) items.push(cellsItem(lab.cells, lab.size * 0.86, lab.c, lab.a * a, lab.size * 0.6));
      }
      return scene;
    }

    return { kind: 'like', width: W, height: H, seed, theme: theme.id, duration: 2.4, timeline: T, frame };
  }

  function create(kind, options) {
    if (kind === 'zap') return createZap(options);
    if (kind === 'like') return createLike(options);
    throw new Error('unknown effect kind: ' + kind);
  }

  return {
    VERSION, create, createZap, createLike, themes: THEMES, themeOf,
    formatAmount, zapTier, textCells, fitCell, generateBolt, heartPoints,
    util: { mulberry32, hash2, frameRng, clamp, lerp, smoothstep, mixColor, prefix, cumulative },
  };
});
