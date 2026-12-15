#!/usr/bin/env python3
"""Build pixel-watch3/fonts/emoji.pack from the Noto Color Emoji bitmap font.

    python3 -I tools/build_emoji.py /usr/share/fonts/noto/NotoColorEmoji.ttf fonts/emoji.pack

Needs fonttools and Pillow. The font (SIL OFL 1.1, fonts/OFL-NotoColorEmoji.txt)
holds one PNG per emoji; each is reduced to a small palette PNG, keyed by its
code points without U+FE0F (variation selectors are dropped on both sides).
Sequences that only change the skin tone are left out unless --tones is given:
the watch then shows the same emoji in its default colour.

Layout, little endian:
    "SBEM" | u16 version=1 | u16 count | u16 size (px, square)
    count x { u8 runes | u32 rune[runes] | u32 offset | u16 length }   sorted
    PNG data (offsets count from its start)
"""
import argparse
import io
import struct
import sys

from fontTools.ttLib import TTFont
from PIL import Image

TONES = range(0x1F3FB, 0x1F400)
DROP = {0xFE0F, 0xFE0E}


def sequences(font):
    """glyph name -> set of code point tuples that draw it."""
    cmap = font.getBestCmap()
    rev = {}
    for cp, name in cmap.items():
        rev.setdefault(name, []).append(cp)
    out = {name: {(cp,) for cp in cps} for name, cps in rev.items()}
    for lookup in font["GSUB"].table.LookupList.Lookup:
        for st in lookup.SubTable:
            st = getattr(st, "ExtSubTable", st)
            if st.LookupType != 4:
                continue
            for first, ligs in st.ligatures.items():
                for lig in ligs:
                    names = [first] + lig.Component
                    if not all(n in rev for n in names):
                        continue
                    seq = tuple(min(rev[n]) for n in names)
                    out.setdefault(lig.LigGlyph, set()).add(seq)
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("font")
    ap.add_argument("out")
    ap.add_argument("--size", type=int, default=44)
    ap.add_argument("--colors", type=int, default=48)
    ap.add_argument("--tones", action="store_true", help="keep the skin tone variants")
    args = ap.parse_args()

    font = TTFont(args.font)
    strike = font["CBDT"].strikeData[0]
    entries = {}
    images = {}
    for name, seqs in sorted(sequences(font).items()):
        if name not in strike:
            continue
        strike[name].decompile() if hasattr(strike[name], "decompile") else None
        png = getattr(strike[name], "imageData", b"")
        if not png:
            continue
        for seq in seqs:
            key = tuple(cp for cp in seq if cp not in DROP)
            if not key or (len(key) == 1 and key[0] < 0xA0):
                continue  # plain digits, # and * are text
            if not args.tones and len(key) > 1 and any(cp in TONES for cp in key):
                continue
            if key[0] in range(0xE0000, 0xE0080):
                continue
            entries[key] = name
            images[name] = png

    data, where = io.BytesIO(), {}
    seen = {}
    for name in sorted(images):
        im = Image.open(io.BytesIO(images[name])).convert("RGBA")
        side = max(im.size)
        sq = Image.new("RGBA", (side, side))
        sq.paste(im, ((side - im.width) // 2, (side - im.height) // 2))
        # Resize premultiplied, so transparent borders do not darken the edges.
        sq = sq.convert("RGBa").resize((args.size, args.size), Image.LANCZOS).convert("RGBA")
        q = sq.quantize(args.colors, method=Image.Quantize.FASTOCTREE, dither=Image.Dither.NONE)
        buf = io.BytesIO()
        q.save(buf, "PNG", optimize=True)
        raw = buf.getvalue()
        if raw not in seen:
            seen[raw] = data.tell()
            data.write(raw)
        where[name] = (seen[raw], len(raw))

    index = io.BytesIO()
    for key in sorted(entries):
        off, n = where[entries[key]]
        index.write(struct.pack("<B", len(key)))
        index.write(struct.pack("<%dI" % len(key), *key))
        index.write(struct.pack("<IH", off, n))
    blob = b"SBEM" + struct.pack("<HHH", 1, len(entries), args.size) + index.getvalue() + data.getvalue()
    with open(args.out, "wb") as f:
        f.write(blob)
    print(f"{args.out}: {len(entries)} sequences, {len(seen)} images, {len(blob)} bytes "
          f"(font {font['head'].fontRevision:.3f})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
