#!/usr/bin/env python3
"""Chinese and Japanese for the watch: two subsets of Noto Sans CJK Medium (SIL OFL 1.1).

The same code point is drawn differently in the two countries, hence one file each:
NotoSansSC holds GB 2312 (simplified Chinese), NotoSansJP holds JIS X 0208 levels 1
and 2. That covers the interface and nearly everything in an ordinary message.
Needs fontTools and the system font (noto-fonts-cjk). Run it only to change them.
"""
import sys
from pathlib import Path

from fontTools import subset
from fontTools.ttLib import TTFont

TTC = '/usr/share/fonts/noto-cjk/NotoSansCJK-Medium.ttc'
COMMON = [*range(0x3000, 0x3040), *range(0x3041, 0x3100), *range(0xFF01, 0xFFE7), 0x2014, 0x2026, 0x2022, 0x30FB, 0xFFFD]


def charset(codec, rows):
    out = set()
    for lead in rows:
        for trail in range(0xA1, 0xFF):
            try:
                out.add(ord(bytes((lead, trail)).decode(codec)))
            except (UnicodeDecodeError, TypeError):
                pass
    return out


def build(family, chars, target):
    number = next(i for i in range(10) if TTFont(TTC, fontNumber=i)['name'].getDebugName(1).startswith(family))
    options = subset.Options(layout_features=[], name_IDs=[0, 1, 2, 5, 13], notdef_outline=True, hinting=False,
                             drop_tables=['BASE', 'GDEF', 'GPOS', 'GSUB', 'VORG', 'vhea', 'vmtx'], desubroutinize=False)
    font = subset.load_font(TTC, subset.Options(font_number=number), lazy=False)
    s = subset.Subsetter(options)
    s.populate(unicodes=sorted(chars))
    s.subset(font)
    subset.save_font(font, str(target), options)
    print(target, target.stat().st_size, 'bytes', len(font.getBestCmap()), 'characters')


def main():
    fonts = Path(__file__).resolve().parent.parent / 'fonts'
    build('Noto Sans CJK SC', charset('gb2312', range(0xB0, 0xF8)) | set(COMMON), fonts / 'NotoSansSC-Medium.subset.otf')
    build('Noto Sans CJK JP', charset('euc_jp', range(0xB0, 0xF5)) | set(COMMON), fonts / 'NotoSansJP-Medium.subset.otf')


if __name__ == '__main__':
    sys.exit(main())
