#!/bin/sh
# Rebuilds the modules the tests use. They are kept in the repository because
# the tests must run without a WebAssembly toolchain.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
"$here/../../../sdk/build.sh" "$here/src/probe.c" "$here/probe.wasm"
for app in breathe tea; do
  "$here/../../../sdk/build.sh" "$here/../../../sdk/examples/$app/$app.c" "$here/$app.wasm"
done
