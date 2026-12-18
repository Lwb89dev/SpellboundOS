#!/bin/sh
# Rebuild pixel-watch3/fonts/*.ttf from the upstream Inter 4.0 release.
#
#   curl -L -o Inter-4.0.zip https://github.com/rsms/inter/releases/download/v4.0/Inter-4.0.zip
#   sha256sum Inter-4.0.zip   # ff970a5d4561a04f102a7cb781adbd6ac4e9b6c460914c7a101f15acb7f7d1a4
#   unzip Inter-4.0.zip 'extras/ttf/Inter-*.ttf' LICENSE.txt
#   tools/subset_fonts.sh <dir-with-extras/ttf> <output-dir>     (needs `pip install fonttools`)
#
# The subset keeps Basic Latin, Latin-1, Latin Extended-A, the Romanian letters,
# modern Greek, Cyrillic (Russian, Bulgarian, Ukrainian, Serbian) and the punctuation,
# arrows and currency signs a watch needs. Hinting and OpenType layout tables are
# dropped: the rasteriser (golang.org/x/image/font/sfnt) uses neither, and the
# tabular digits are produced by the layout code instead of the `tnum` feature.
set -eu
src=${1:?source dir containing extras/ttf}
out=${2:?output dir}
mkdir -p "$out"
for w in Regular Medium SemiBold Bold; do
  pyftsubset "$src/extras/ttf/Inter-$w.ttf" \
    --unicodes='U+0020-007E,U+00A0-00FF,U+0100-017F,U+0192,U+0218-021B,U+02C6,U+02DA,U+02DC,U+037E,U+0384-038A,U+038C,U+038E-03A1,U+03A3-03CE,U+0400-045F,U+0490-0491,U+2010-2015,U+2018-201E,U+2020-2022,U+2026,U+2030,U+2032-2033,U+2039-203A,U+20AC,U+2116,U+2122,U+2190-2193,U+2212,U+2215,U+221E,U+2248,U+2260,U+2264-2265,U+25CF,U+FFFD' \
    --layout-features='' --no-hinting --desubroutinize --drop-tables+=GPOS,GSUB,GDEF,STAT,DSIG \
    --output-file="$out/Inter-$w.subset.ttf"
done
