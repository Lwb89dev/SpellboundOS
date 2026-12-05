#!/usr/bin/env node
'use strict';
/*
 * Render SpellboundFx frames to PNG (and optionally a contact sheet).
 *
 *   node fx/bin/render-frames.js --kind zap --client outkast --amount 21000 \
 *        --out build/fx --times 0.2,0.5,0.7,0.8,0.9,1.2,1.8,2.8 --sheet zap.png
 *   node fx/bin/render-frames.js --kind like --client mialuna --fps 12 --out build/fx
 */
const fs = require('node:fs');
const path = require('node:path');
const Fx = require('../spellbound-fx.js');
const { renderScene, encodePng, contactSheet } = require('../render-raster.js');

function parse(argv) {
  const o = { kind: 'zap', client: 'default', amount: 21000, width: 390, height: 450, out: 'build/fx', round: false };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    const next = () => argv[++i];
    if (a === '--kind') o.kind = next();
    else if (a === '--client') o.client = next();
    else if (a === '--amount') o.amount = Number(next());
    else if (a === '--seed') o.seed = Number(next());
    else if (a === '--width') o.width = Number(next());
    else if (a === '--height') o.height = Number(next());
    else if (a === '--times') o.times = next().split(',').map(Number);
    else if (a === '--fps') o.fps = Number(next());
    else if (a === '--out') o.out = next();
    else if (a === '--sheet') o.sheet = next();
    else if (a === '--cols') o.cols = Number(next());
    else if (a === '--author') o.author = next();
    else if (a === '--note') o.note = next();
    else if (a === '--round') o.round = true;
    else throw new Error('unknown argument ' + a);
  }
  return o;
}

const opts = parse(process.argv.slice(2));
const effect = Fx.create(opts.kind, {
  width: opts.width, height: opts.height, amount: opts.amount, client: opts.client,
  seed: opts.seed, author: opts.author, note: opts.note,
});
let times = opts.times;
if (!times) {
  const fps = opts.fps || 12;
  times = [];
  for (let t = 0; t <= effect.duration + 1e-9; t += 1 / fps) times.push(Math.round(t * 1000) / 1000);
}
fs.mkdirSync(opts.out, { recursive: true });
const images = times.map((t) => renderScene(effect.frame(t), { round: opts.round }));
images.forEach((img, i) => {
  const name = `${opts.kind}_${opts.client}_${String(i).padStart(3, '0')}.png`;
  fs.writeFileSync(path.join(opts.out, name), encodePng(img));
});
if (opts.sheet) {
  const cols = opts.cols || Math.min(4, images.length);
  fs.writeFileSync(path.join(opts.out, opts.sheet), encodePng(contactSheet(images, cols)));
  console.log('sheet: ' + path.join(opts.out, opts.sheet) + '  times=' + times.join(','));
} else {
  console.log(`rendered ${images.length} frames into ${opts.out}`);
}
