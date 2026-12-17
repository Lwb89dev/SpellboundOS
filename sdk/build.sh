#!/bin/sh
# build.sh <app.c> <out.wasm>: compiles a C app with stock LLVM (clang, wasm-ld).
# CLANG and WASM_LD choose other binaries.
set -eu
sdk=$(cd "$(dirname "$0")" && pwd)
"${CLANG:-clang}" --target=wasm32 -Os -nostdlib -ffreestanding -Wall -Wextra -Werror \
  -I "$sdk" -c "$1" -o "$2.o"
"${WASM_LD:-wasm-ld}" --no-entry --strip-all -z stack-size=16384 "$2.o" -o "$2"
rm "$2.o"
