#!/usr/bin/env bash
# The public image: same as `build_image.sh --release <name>`.
exec "$(dirname "$0")/build_image.sh" --release "$@"
