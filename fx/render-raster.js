'use strict';
/*
 * Dependency-free software renderer for SpellboundFx scenes.
 *
 * Light primitives are composited additively into a float buffer (so overlapping
 * glows bloom naturally), tone-mapped, and optionally clipped to a round face.
 * Used by the tests and by fx/bin/render-frames.js to produce PNG proofs; the
 * browser path (render-canvas.js) draws the very same scenes with Canvas2D.
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory();
  else root.SpellboundRaster = factory();
})(typeof self !== 'undefined' ? self : this, function () {
const clamp = (v, lo, hi) => (v < lo ? lo : v > hi ? hi : v);

const DEFAULT_TONE = { exposure: 1.15, gamma: 1.5 };

// Inverse of the display tone curve. Light sources (bolts, sparks) are meant to
// bloom, but fills and text should show their nominal colour, so those colours
// are mapped through this before being added to the linear buffer.
function toLinear(c, tone) {
  const out = [0, 0, 0];
  for (let i = 0; i < 3; i++) {
    const d = clamp(c[i], 0, 0.995);
    out[i] = -Math.log(1 - Math.pow(d, tone.gamma)) / tone.exposure;
  }
  return out;
}

function makeSurface(width, height) {
  return {
    width, height,
    acc: new Float32Array(width * height * 3),
    mask: new Float32Array(width * height),
    bounds: { x0: width, y0: height, x1: -1, y1: -1 },
  };
}

function touch(s, x0, y0, x1, y1) {
  const b = s.bounds;
  if (x0 < b.x0) b.x0 = x0;
  if (y0 < b.y0) b.y0 = y0;
  if (x1 > b.x1) b.x1 = x1;
  if (y1 > b.y1) b.y1 = y1;
}

// Add c * a * mask over the touched area, then clear it for the next item.
function flush(s, c, a) {
  const { width, acc, mask, bounds: b } = s;
  for (let y = Math.max(0, b.y0); y <= Math.min(s.height - 1, b.y1); y++) {
    for (let x = Math.max(0, b.x0); x <= Math.min(width - 1, b.x1); x++) {
      const i = y * width + x;
      const v = mask[i];
      if (v > 0) {
        acc[i * 3] += c[0] * a * v;
        acc[i * 3 + 1] += c[1] * a * v;
        acc[i * 3 + 2] += c[2] * a * v;
        mask[i] = 0;
      }
    }
  }
  b.x0 = s.width; b.y0 = s.height; b.x1 = -1; b.y1 = -1;
}

function bbox(s, minX, minY, maxX, maxY) {
  return [
    Math.max(0, Math.floor(minX)), Math.max(0, Math.floor(minY)),
    Math.min(s.width - 1, Math.ceil(maxX)), Math.min(s.height - 1, Math.ceil(maxY)),
  ];
}

/* ---------------------------------------------------------------- lines */

function stampSegment(s, ax, ay, bx, by, half, sigma, gg) {
  const reach = half + 0.5 + (sigma > 0 ? sigma * 3 : 0);
  const [x0, y0, x1, y1] = bbox(s, Math.min(ax, bx) - reach, Math.min(ay, by) - reach, Math.max(ax, bx) + reach, Math.max(ay, by) + reach);
  if (x1 < x0 || y1 < y0) return;
  touch(s, x0, y0, x1, y1);
  const dx = bx - ax;
  const dy = by - ay;
  const len2 = dx * dx + dy * dy || 1;
  const inv = sigma > 0 ? 1 / (2 * sigma * sigma) : 0;
  const mask = s.mask;
  for (let y = y0; y <= y1; y++) {
    for (let x = x0; x <= x1; x++) {
      const px = x + 0.5 - ax;
      const py = y + 0.5 - ay;
      const t = clamp((px * dx + py * dy) / len2, 0, 1);
      const ex = px - dx * t;
      const ey = py - dy * t;
      const d2 = ex * ex + ey * ey;
      const d = Math.sqrt(d2);
      let v = clamp(half + 0.5 - d, 0, 1);
      if (inv) v += gg * Math.exp(-d2 * inv);
      const i = y * s.width + x;
      if (v > mask[i]) mask[i] = v;
    }
  }
}

function drawLine(s, item, ox, oy) {
  const pts = item.pts;
  if (!pts || pts.length < 1) return;
  const sigma = item.glow * 0.5;
  const half = item.w / 2;
  if (pts.length === 1) {
    stampSegment(s, pts[0][0] + ox, pts[0][1] + oy, pts[0][0] + ox, pts[0][1] + oy, half, sigma, item.gg);
  }
  for (let i = 1; i < pts.length; i++) {
    stampSegment(s, pts[i - 1][0] + ox, pts[i - 1][1] + oy, pts[i][0] + ox, pts[i][1] + oy, half, sigma, item.gg);
  }
  flush(s, item.c, item.a);
}

/* ----------------------------------------------------------------- dots */

function drawDot(s, item, ox, oy, box) {
  const cx = item.x + ox;
  const cy = item.y + oy;
  const r = box ? item.size / 2 : item.r;
  const sigma = item.glow * 0.5;
  const reach = r + 0.5 + sigma * 3;
  const [x0, y0, x1, y1] = bbox(s, cx - reach, cy - reach, cx + reach, cy + reach);
  if (x1 < x0 || y1 < y0) return;
  touch(s, x0, y0, x1, y1);
  const inv = sigma > 0 ? 1 / (2 * sigma * sigma) : 0;
  const gg = item.gg == null ? 0.5 : item.gg;
  for (let y = y0; y <= y1; y++) {
    for (let x = x0; x <= x1; x++) {
      const px = x + 0.5 - cx;
      const py = y + 0.5 - cy;
      const d = box ? Math.max(Math.abs(px), Math.abs(py)) : Math.sqrt(px * px + py * py);
      let v = clamp(r + 0.5 - d, 0, 1);
      if (inv) {
        const g = Math.max(0, d - r);
        v += gg * Math.exp(-g * g * inv);
      }
      const i = y * s.width + x;
      if (v > s.mask[i]) s.mask[i] = v;
    }
  }
  flush(s, item.c, item.a);
}

function drawCells(s, item, ox, oy, tone) {
  const c = toLinear(item.c, tone);
  for (const p of item.pts) {
    drawDot(s, { x: p[0], y: p[1], size: item.size, glow: item.glow, gg: 0.5, c, a: item.a }, ox, oy, true);
  }
}

/* ----------------------------------------------------------------- ring */

// An ellipse is traced as a closed polyline so its glow uses the exact
// segment distance (a first-order ellipse distance underestimates far from the
// curve, which clips the glow against its bounding box).
function drawRing(s, item, ox, oy) {
  const cx = item.x + ox;
  const cy = item.y + oy;
  const half = item.w / 2;
  const sigma = item.glow * 0.5;
  const circumference = Math.PI * (3 * (item.rx + item.ry) - Math.sqrt((3 * item.rx + item.ry) * (item.rx + 3 * item.ry)));
  const n = Math.max(48, Math.min(512, Math.ceil(circumference / 6)));
  let px = cx + item.rx;
  let py = cy;
  for (let i = 1; i <= n; i++) {
    const th = (i / n) * 2 * Math.PI;
    const x = cx + Math.cos(th) * item.rx;
    const y = cy + Math.sin(th) * item.ry;
    stampSegment(s, px, py, x, y, half, sigma, 0.6);
    px = x;
    py = y;
  }
  flush(s, item.c, item.a);
}

/* ----------------------------------------------------------------- poly */

function drawPoly(s, item, ox, oy, tone) {
  const edge = toLinear(item.c, tone);
  const core = toLinear(item.c2, tone);
  const pts = item.pts.map((p) => [p[0] + ox, p[1] + oy]);
  if (pts.length < 3) return;
  let minX = Infinity; let minY = Infinity; let maxX = -Infinity; let maxY = -Infinity;
  for (const p of pts) {
    minX = Math.min(minX, p[0]); maxX = Math.max(maxX, p[0]);
    minY = Math.min(minY, p[1]); maxY = Math.max(maxY, p[1]);
  }
  const sigma = item.glow * 0.5;
  const reach = 0.5 + sigma * 3;
  const [x0, y0, x1, y1] = bbox(s, minX - reach, minY - reach, maxX + reach, maxY + reach);
  if (x1 < x0 || y1 < y0) return;
  const cx = (minX + maxX) / 2;
  const cy = (minY + maxY) / 2;
  const rad = Math.max(maxX - minX, maxY - minY) / 2 || 1;
  const inv = sigma > 0 ? 1 / (2 * sigma * sigma) : 0;
  const n = pts.length;
  const { acc } = s;
  for (let y = y0; y <= y1; y++) {
    for (let x = x0; x <= x1; x++) {
      const px = x + 0.5;
      const py = y + 0.5;
      let inside = false;
      let d2 = Infinity;
      for (let i = 0, j = n - 1; i < n; j = i++) {
        const ax = pts[j][0]; const ay = pts[j][1];
        const bx = pts[i][0]; const by = pts[i][1];
        if ((ay > py) !== (by > py) && px < ((bx - ax) * (py - ay)) / (by - ay) + ax) inside = !inside;
        const ex = bx - ax; const ey = by - ay;
        const t = clamp(((px - ax) * ex + (py - ay) * ey) / (ex * ex + ey * ey || 1), 0, 1);
        const qx = px - (ax + ex * t); const qy = py - (ay + ey * t);
        const dd = qx * qx + qy * qy;
        if (dd < d2) d2 = dd;
      }
      const d = Math.sqrt(d2);
      let v = inside ? clamp(d + 0.5, 0, 1) : clamp(0.5 - d, 0, 1);
      if (!inside && inv) v += 0.7 * Math.exp(-d2 * inv);
      if (v <= 0) continue;
      const k = clamp(Math.hypot(px - cx, py - cy) / rad, 0, 1);
      const m = Math.pow(k, 1.2);
      const i3 = (y * s.width + x) * 3;
      acc[i3] += (core[0] + (edge[0] - core[0]) * m) * item.a * v;
      acc[i3 + 1] += (core[1] + (edge[1] - core[1]) * m) * item.a * v;
      acc[i3 + 2] += (core[2] + (edge[2] - core[2]) * m) * item.a * v;
    }
  }
}

/* ---------------------------------------------------------- full scene */

function addSky(s, sky) {
  const { width, height, acc } = s;
  const inv = 2.2 / (sky.r * sky.r);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const dx = x + 0.5 - sky.x;
      const dy = y + 0.5 - sky.y;
      const v = sky.a * Math.exp(-(dx * dx + dy * dy) * inv);
      if (v < 0.002) continue;
      const i = (y * width + x) * 3;
      acc[i] += sky.c[0] * v;
      acc[i + 1] += sky.c[1] * v;
      acc[i + 2] += sky.c[2] * v;
    }
  }
}

function renderScene(scene, options) {
  const opts = Object.assign({ exposure: DEFAULT_TONE.exposure, gamma: DEFAULT_TONE.gamma, round: false }, options);
  const tone = { exposure: opts.exposure, gamma: opts.gamma };
  const { width: W, height: H } = scene;
  const s = makeSurface(W, H);
  const [ox, oy] = scene.shake || [0, 0];
  if (scene.sky) addSky(s, scene.sky);
  for (const item of scene.items) {
    switch (item.k) {
      case 'line': drawLine(s, item, ox, oy); break;
      case 'dot': drawDot(s, item, ox, oy, false); break;
      case 'cells': drawCells(s, item, ox, oy, tone); break;
      case 'ring': drawRing(s, item, ox, oy); break;
      case 'poly': drawPoly(s, item, ox, oy, tone); break;
      default: throw new Error('unknown scene item: ' + item.k);
    }
  }
  // The flash is display-referred: added after tone mapping so the sky snaps
  // to a bright wash for a few frames and then returns to true black.
  const flash = scene.flash || null;
  const rgb = new Uint8Array(W * H * 3);
  const radius = Math.min(W, H) / 2;
  for (let y = 0; y < H; y++) {
    for (let x = 0; x < W; x++) {
      let m = 1;
      if (opts.round) m = clamp(radius - Math.hypot(x + 0.5 - W / 2, y + 0.5 - H / 2) + 0.5, 0, 1);
      for (let c = 0; c < 3; c++) {
        const lin = s.acc[(y * W + x) * 3 + c] + (scene.bg ? scene.bg[c] : 0);
        let mapped = Math.pow(1 - Math.exp(-lin * opts.exposure), 1 / opts.gamma);
        if (flash) mapped += flash.c[c] * flash.a;
        rgb[(y * W + x) * 3 + c] = Math.round(clamp(mapped * m, 0, 1) * 255);
      }
    }
  }
  return { width: W, height: H, rgb };
}

/* ----------------------------------------------------------------- PNG */

const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function chunk(tag, data) {
  const out = Buffer.alloc(12 + data.length);
  out.writeUInt32BE(data.length, 0);
  out.write(tag, 4, 'ascii');
  Buffer.from(data).copy(out, 8);
  out.writeUInt32BE(crc32(out.subarray(4, 8 + data.length)), 8 + data.length);
  return out;
}

function encodePng(image) {
  const zlib = require('node:zlib'); // Node only: the browser path never encodes PNGs
  const { width, height, rgb } = image;
  const stride = width * 3;
  const raw = Buffer.alloc((stride + 1) * height);
  for (let y = 0; y < height; y++) {
    raw[y * (stride + 1)] = 0;
    Buffer.from(rgb.buffer, rgb.byteOffset + y * stride, stride).copy(raw, y * (stride + 1) + 1);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; ihdr[9] = 2;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(raw, { level: 6 })), chunk('IEND', Buffer.alloc(0)),
  ]);
}

// Tile equally-sized images into one contact sheet (row-major, `cols` wide).
function contactSheet(images, cols, gap) {
  const g = gap == null ? 4 : gap;
  const w = images[0].width;
  const h = images[0].height;
  const rows = Math.ceil(images.length / cols);
  const W = cols * w + (cols + 1) * g;
  const H = rows * h + (rows + 1) * g;
  const rgb = new Uint8Array(W * H * 3).fill(28);
  images.forEach((img, i) => {
    const ox = g + (i % cols) * (w + g);
    const oy = g + Math.floor(i / cols) * (h + g);
    for (let y = 0; y < h; y++) {
      rgb.set(img.rgb.subarray(y * w * 3, (y + 1) * w * 3), ((oy + y) * W + ox) * 3);
    }
  });
  return { width: W, height: H, rgb };
}


// Uniformly scale a scene (geometry, widths and glows) so a renderer can work at
// a lower internal resolution on weak devices and stretch the result.
function scaleScene(scene, k) {
  if (k === 1) return scene;
  const P = (pts) => pts.map((p) => [p[0] * k, p[1] * k]);
  const out = {
    width: Math.round(scene.width * k), height: Math.round(scene.height * k), t: scene.t, bg: scene.bg,
    sky: scene.sky && { x: scene.sky.x * k, y: scene.sky.y * k, r: scene.sky.r * k, c: scene.sky.c, a: scene.sky.a },
    flash: scene.flash, shake: [scene.shake[0] * k, scene.shake[1] * k],
    items: scene.items.map((it) => {
      switch (it.k) {
        case 'line': return Object.assign({}, it, { pts: P(it.pts), w: it.w * k, glow: it.glow * k });
        case 'dot': return Object.assign({}, it, { x: it.x * k, y: it.y * k, r: it.r * k, glow: it.glow * k });
        case 'ring': return Object.assign({}, it, { x: it.x * k, y: it.y * k, rx: it.rx * k, ry: it.ry * k, w: it.w * k, glow: it.glow * k });
        case 'poly': return Object.assign({}, it, { pts: P(it.pts), glow: it.glow * k });
        case 'cells': return Object.assign({}, it, { pts: P(it.pts), size: it.size * k, glow: it.glow * k });
        default: return it;
      }
    }),
  };
  return out;
}
return { renderScene, scaleScene, encodePng, contactSheet };
});
