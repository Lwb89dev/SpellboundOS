#!/usr/bin/env bash
# Builds the public SpellboundOS boot image for the Pixel Watch 3 from the
# committed tree, and checks that nothing personal is inside it.
#
#   pixel-watch3/tools/build_release_image.sh <name>     e.g. v83
#
# Output: build/pixel-watch3/release/<name>/
#   spellboundos-pw3-<name>-boot.img   the image (Android boot header v4)
#   kernel.config                      the kernel configuration it was built with
#   SHA256SUMS
#
# Differences from the development build: the kernel banner says
# spellbound@spellboundos and the commit time instead of the local user, host
# and clock; the tree must be committed (no tracked change, no untracked Go
# file under pixel-watch3/); the image is scanned for the local user name,
# host name, home path and git identity, and is not kept if one shows up.
#
# Needs: the kernel tree already prepared by build-first-boot-6.6.sh
# (KERNEL_SRC, KERNEL_OUT), the Android NDK clang (NDK_BIN), Go via mise, and
# the ARM32 helpers in build/pixel-watch3/gate-d-tools/ built from
# tools/stock_agm_probe.c and tools/stock_log_shim.c.
set -euo pipefail

name=${1:?usage: build_release_image.sh <name, e.g. v83>}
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
out=$B/release/$name

# 1. A committed tree: what is published is what the commit says.
if [[ -n $(git status --porcelain --untracked-files=no) ]]; then
    echo "tracked files have changes: commit first" >&2; exit 1
fi
if git ls-files --others --exclude-standard -- 'pixel-watch3/*.go' | grep -q .; then
    echo "untracked Go files under pixel-watch3/ would be built in: commit or move them" >&2; exit 1
fi
commit=$(git rev-parse HEAD)
when=$(git log -1 --format=%cd --date=rfc)
[[ -e $out ]] && { echo "$out already exists" >&2; exit 1; }
mkdir -p "$out"
work=$(mktemp -d "$B/release/.work-XXXXXX")
trap 'rm -f -- "$work/init" "$work/Image.strings"; rmdir -- "$work" 2>/dev/null || true' EXIT

# 2. The init, the initramfs (at the path the kernel config embeds), the kernel.
(cd pixel-watch3 && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOFIPS140=v1.0.0 \
    $GO build -trimpath -ldflags="-s -w" -o "$root/$work/init" .)
initramfs=$(sed -n 's/^CONFIG_INITRAMFS_SOURCE="\(.*\)"$/\1/p' "$KERNEL_OUT/.config")
[[ -n $initramfs ]] || { echo "the kernel config embeds no initramfs" >&2; exit 1; }
# The path is kept in the image (CONFIG_IKCONFIG): it must be relative, and
# a relative one is read from the kernel's build directory.
[[ $initramfs != /* ]] || { echo "CONFIG_INITRAMFS_SOURCE is an absolute path; make it relative to KERNEL_OUT" >&2; exit 1; }
initramfs=$KERNEL_OUT/$initramfs
python3 pixel-watch3/build_initramfs.py --init-name spellbound_init \
    --stock-agm-probe "$AGM" --stock-log-shim "$SHIM" "$work/init" "$initramfs" >/dev/null
PATH="$NDK_BIN:$PWD/$B/first-boot/tools/usr/bin:$PATH" \
KBUILD_BUILD_USER=spellbound KBUILD_BUILD_HOST=spellboundos KBUILD_BUILD_TIMESTAMP="$when" \
    make -s -C "$KERNEL_SRC" O="$KERNEL_OUT" ARCH=arm64 LLVM=1 -j"$(nproc)" Image
img=$out/spellboundos-pw3-$name-boot.img
python3 $B/mkbootimg/mkbootimg.py --header_version 4 --kernel "$KERNEL_OUT/arch/arm64/boot/Image" -o "$img"
cp "$KERNEL_OUT/.config" "$out/kernel.config"

# 3. Nothing personal inside. The values are only compared, never printed.
pats=("$(id -un)" "$(uname -n)" "$HOME" "/home/" "$(git config user.name || true)" "$(git config user.email || true)")
strings -n 4 "$KERNEL_OUT/arch/arm64/boot/Image" > "$work/Image.strings"
# The configuration inside the kernel is compressed: read it out as well.
"$KERNEL_SRC/scripts/extract-ikconfig" "$KERNEL_OUT/arch/arm64/boot/Image" >> "$work/Image.strings"
found=0
for f in "$work/Image.strings" "$work/init" "$AGM" "$SHIM" "$img" "$out/kernel.config"; do
    for i in "${!pats[@]}"; do
        p=${pats[$i]}
        [[ ${#p} -ge 3 ]] || continue
        if grep -aqiF -- "$p" "$f"; then
            echo "personal string #$i found in $(basename "$f")" >&2
            found=1
        fi
    done
done
if (( found )); then
    rm -f -- "$img" "$out/kernel.config"; rmdir -- "$out"
    echo "image not kept" >&2; exit 1
fi
grep -m1 "Linux version" "$work/Image.strings"

(cd "$out" && sha256sum -- "$(basename "$img")" kernel.config > SHA256SUMS)
cat "$out/SHA256SUMS"
echo "commit $commit"
echo "size $(stat -c %s "$img") bytes"
