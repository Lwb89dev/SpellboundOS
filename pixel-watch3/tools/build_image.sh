#!/usr/bin/env bash
# Builds a SpellboundOS boot image for the Pixel Watch 3. Every image, for a
# RAM test or for the public, comes from here, so none names whoever built it
# (AGENTS.md, "Builds name nobody").
#
#   pixel-watch3/tools/build_image.sh <name>             development image
#       -> build/pixel-watch3/gate-e-<name>-boot.img (+ init-<name>)
#   pixel-watch3/tools/build_image.sh --release <name>   public image
#       -> build/pixel-watch3/release/<name>/
#          spellboundos-pw3-<name>-boot.img, kernel.config, SHA256SUMS
#
# Both: the kernel banner says spellbound@spellboundos, never the local user
# and host; Go builds with -trimpath; the initramfs path the kernel keeps in
# its embedded configuration must be relative; and tools/check_build_privacy.sh
# checks every output, which is deleted if it fails.
# A release also needs a committed tree (no tracked change, no untracked Go
# file under pixel-watch3/), and its kernel time is the commit's.
#
# Needs: the kernel tree prepared by build-first-boot-6.6.sh (KERNEL_SRC,
# KERNEL_OUT), the Android NDK clang (NDK_BIN), Go via mise, and the ARM32
# helpers in build/pixel-watch3/gate-d-tools/ (tools/stock_agm_probe.c,
# tools/stock_log_shim.c).
set -euo pipefail

release=0
if [[ ${1:-} == --release ]]; then release=1; shift; fi
name=${1:?usage: build_image.sh [--release] <name, e.g. v84>}
[[ $name =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad name: $name" >&2; exit 2; }

root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
cd "$root"
B=build/pixel-watch3
KERNEL_SRC=${KERNEL_SRC:-$B/first-boot/common-6.6}
KERNEL_OUT=${KERNEL_OUT:-$PWD/$B/first-boot/kernel-6.6-m2-out}
NDK_BIN=${NDK_BIN:-$HOME/Android/Sdk/ndk/28.2.13676358/toolchains/llvm/prebuilt/linux-x86_64/bin}
GO=${GO:-mise x go@1.27.5 -- go}
AGM=${AGM:-$B/gate-d-tools/stock-agm-probe-v69}
SHIM=${SHIM:-$B/gate-d-tools/libspellbound_logshim.so}
check=pixel-watch3/tools/check_build_privacy.sh

if (( release )); then
    if [[ -n $(git status --porcelain --untracked-files=no) ]]; then
        echo "tracked files have changes: commit first" >&2; exit 1
    fi
    if git ls-files --others --exclude-standard -- 'pixel-watch3/*.go' | grep -q .; then
        echo "untracked Go files under pixel-watch3/ would be built in: commit or move them" >&2; exit 1
    fi
    when=$(git log -1 --format=%cd --date=rfc)
    out=$B/release/$name
    img=$out/spellboundos-pw3-$name-boot.img
    init=$out/.init
    [[ -e $out ]] && { echo "$out already exists" >&2; exit 1; }
    mkdir -p "$out"
else
    when=$(date -R)
    out=$B
    img=$B/gate-e-$name-boot.img
    init=$B/init-$name
    [[ -e $img ]] && { echo "$img already exists" >&2; exit 1; }
fi
fail() {
    echo "$1: nothing kept" >&2
    rm -f -- "$img"
    if (( release )); then rm -f -- "$init" "$out/kernel.config"; rmdir -- "$out" 2>/dev/null || true; fi
    exit 1
}

# The init, the initramfs (where the kernel config says), the kernel, the image.
(cd pixel-watch3 && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFIPS140=v1.0.0 \
    $GO build -trimpath -ldflags="-s -w -X main.osVersion=$name" -o "$root/$init" .)
initramfs=$(sed -n 's/^CONFIG_INITRAMFS_SOURCE="\(.*\)"$/\1/p' "$KERNEL_OUT/.config")
[[ -n $initramfs ]] || fail "the kernel config embeds no initramfs"
# The path is kept in the image (CONFIG_IKCONFIG): it must be relative, and
# a relative one is read from the kernel's build directory.
[[ $initramfs != /* ]] || fail "CONFIG_INITRAMFS_SOURCE is an absolute path; make it relative to KERNEL_OUT"
initramfs=$KERNEL_OUT/$initramfs
python3 pixel-watch3/build_initramfs.py --init-name spellbound_init \
    --stock-agm-probe "$AGM" --stock-log-shim "$SHIM" "$init" "$initramfs" >/dev/null
PATH="$NDK_BIN:$PWD/$B/first-boot/tools/usr/bin:$PATH" \
KBUILD_BUILD_USER=spellbound KBUILD_BUILD_HOST=spellboundos KBUILD_BUILD_TIMESTAMP="$when" \
    make -s -C "$KERNEL_SRC" O="$KERNEL_OUT" ARCH=arm64 LLVM=1 -j"$(nproc)" Image
python3 $B/mkbootimg/mkbootimg.py --header_version 4 --kernel "$KERNEL_OUT/arch/arm64/boot/Image" -o "$img"
files=("$img" "$init" "$initramfs" "$AGM" "$SHIM")
if (( release )); then
    cp "$KERNEL_OUT/.config" "$out/kernel.config"
    files+=("$out/kernel.config")
fi
"$check" "${files[@]}" || fail "the image names its builder"
# awk reads to the end: an early exit (grep -m1) would kill strings and, with
# pipefail, this script.
strings -n 8 "$KERNEL_OUT/arch/arm64/boot/Image" | awk '/Linux version/ && !f { print substr($0, 1, 120); f = 1 }'

if (( release )); then
    rm -f -- "$init"
    (cd "$out" && sha256sum -- "$(basename "$img")" kernel.config > SHA256SUMS)
    cat "$out/SHA256SUMS"
    echo "commit $(git rev-parse HEAD)"
    echo "Sign it for updates over Bluetooth (the owner, docs/UPDATES.md):"
    echo "  cd pixel-watch3 && go run ./cmd/update-sign sign <private key file> $name ../$img ../$out/update.json"
else
    sha256sum -- "$img"
fi
echo "size $(stat -c %s "$img") bytes"
