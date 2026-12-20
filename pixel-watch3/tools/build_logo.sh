#!/bin/sh
# Renders the SpellboundOS logo (assets/logo.svg) to the PNG the watch embeds
# (assets/logo.png, 512 px, transparent). Needs rsvg-convert (librsvg).
set -eu
cd "$(dirname "$0")/.."
rsvg-convert -w 512 -h 512 -b none assets/logo.svg -o assets/logo.png
echo "assets/logo.png: $(wc -c < assets/logo.png) bytes"
