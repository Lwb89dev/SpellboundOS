#!/bin/sh
# build.sh <app.c> <out.wasm>: compiles a C app with stock LLVM (clang, wasm-ld).
# CLANG and WASM_LD choose other binaries. A release is built by
# "spellbound apps release" with the same flags (watchapps/build.go), from the
# app's directory alone and with wasi-sdk 35: keep the two in step.
set -eu
sdk=$(cd "$(dirname "$0")" && pwd)
"${CLANG:-clang}" --target=wasm32 -Os -nostdlib -ffreestanding -Wall -Wextra -Werror \
  -I "$sdk" -c "$1" -o "$2.o"
"${WASM_LD:-wasm-ld}" --no-entry --strip-all -z stack-size=16384 "$2.o" -o "$2"
rm "$2.o"
