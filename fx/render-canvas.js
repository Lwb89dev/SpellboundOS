'use strict';
/*
 * Browser / Android WebView player for SpellboundFx effects.
 *
 * The picture is produced by the same software renderer the tests exercise
 * (render-raster.js), so what you see here is byte-for-byte what the Node proofs
 * show. The Canvas only displays the result. To stay smooth on a phone the
 * renderer works at an adaptive internal resolution and the browser stretches it.
 *
 *   const player = SpellboundCanvas.createPlayer(canvasEl, SpellboundFx.createZap({ amount: 21000 }));
 *   player.play();
 */
(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory(require('./render-raster.js'));
  else root.SpellboundCanvas = factory(root.SpellboundRaster);
})(typeof self !== 'undefined' ? self : this, function (Raster) {
  // `root` belongs to the UMD wrapper, not to this factory: resolve the global again.
  const host = typeof self !== 'undefined' ? self : globalThis;

  // RGB8 image -> RGBA8 pixel data for ImageData / putImageData.
  function rgbToRgba(image, target) {
    const n = image.width * image.height;
    const rgba = target && target.length === n * 4 ? target : new Uint8ClampedArray(n * 4);
    for (let i = 0, j = 0, k = 0; i < n; i++, j += 3, k += 4) {
      rgba[k] = image.rgb[j];
      rgba[k + 1] = image.rgb[j + 1];
      rgba[k + 2] = image.rgb[j + 2];
      rgba[k + 3] = 255;
    }
    return rgba;
  }

  function createPlayer(canvas, initialEffect, options) {
    const opts = Object.assign({
      scale: 0.6, minScale: 0.35, maxScale: 1, adaptive: true,
      loop: true, hold: 1.2, speed: 1, round: false,
      raf: typeof requestAnimationFrame === 'function' ? requestAnimationFrame.bind(host) : null,
      caf: typeof cancelAnimationFrame === 'function' ? cancelAnimationFrame.bind(host) : null,
      now: () => (typeof performance !== 'undefined' ? performance.now() : Date.now()),
      createCanvas: () => document.createElement('canvas'),
      devicePixelRatio: typeof devicePixelRatio === 'number' ? devicePixelRatio : 1,
    }, options);

    let effect = initialEffect;
    let handle = null;
    let startedAt = 0;
    let pausedAt = null;
    let scale = opts.scale;
    let avgMs = 16;
    let frames = 0;
    let scratch = null;
    let rgba = null;
    let listeners = [];

    function fit() {
      const dpr = opts.devicePixelRatio || 1;
      const w = Math.round(effect.width * dpr);
      const h = Math.round(effect.height * dpr);
      if (canvas.width !== w) canvas.width = w;
      if (canvas.height !== h) canvas.height = h;
      if (canvas.style) {
        canvas.style.width = effect.width + 'px';
        canvas.style.height = effect.height + 'px';
      }
    }

    function draw(t) {
      const began = opts.now();
      const scene = Raster.scaleScene(effect.frame(t), scale);
      const image = Raster.renderScene(scene, { round: opts.round });
      if (!scratch || scratch.width !== image.width || scratch.height !== image.height) {
        scratch = opts.createCanvas();
        scratch.width = image.width;
        scratch.height = image.height;
        rgba = null;
      }
      rgba = rgbToRgba(image, rgba);
      const sctx = scratch.getContext('2d');
      sctx.putImageData(new ImageData(rgba, image.width, image.height), 0, 0);
      const ctx = canvas.getContext('2d');
      ctx.imageSmoothingEnabled = true;
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      ctx.drawImage(scratch, 0, 0, canvas.width, canvas.height);
      frames++;
      const cost = opts.now() - began;
      avgMs = avgMs * 0.9 + cost * 0.1;
      if (opts.adaptive && frames % 8 === 0) {
        if (avgMs > 34 && scale > opts.minScale) scale = Math.max(opts.minScale, scale - 0.1);
        else if (avgMs < 12 && scale < opts.maxScale) scale = Math.min(opts.maxScale, scale + 0.1);
      }
      for (const fn of listeners) fn(t);
    }

    function elapsed() {
      return ((pausedAt != null ? pausedAt : opts.now()) - startedAt) / 1000 * opts.speed;
    }

    function tick() {
      handle = null;
      let t = elapsed();
      if (t > effect.duration + opts.hold) {
        if (!opts.loop) {
          draw(effect.duration);
          return;
        }
        startedAt = opts.now();
        t = 0;
      }
      draw(t);
      handle = opts.raf(tick);
    }

    const player = {
      play() {
        fit();
        if (pausedAt != null) {
          startedAt += opts.now() - pausedAt;
          pausedAt = null;
        } else if (!handle) {
          startedAt = opts.now();
        }
        if (!handle) handle = opts.raf(tick);
        return player;
      },
      pause() {
        pausedAt = opts.now();
        if (handle && opts.caf) opts.caf(handle);
        handle = null;
        return player;
      },
      stop() {
        if (handle && opts.caf) opts.caf(handle);
        handle = null;
        pausedAt = null;
        return player;
      },
      restart() {
        player.stop();
        startedAt = opts.now();
        return player.play();
      },
      seek(t) {
        fit();
        draw(t);
        return player;
      },
      setEffect(next) {
        effect = next;
        scratch = null;
        return player.restart();
      },
      onFrame(fn) {
        listeners.push(fn);
        return () => { listeners = listeners.filter((f) => f !== fn); };
      },
      get scale() { return scale; },
      get frames() { return frames; },
    };
    return player;
  }

  return { createPlayer, rgbToRgba };
});
