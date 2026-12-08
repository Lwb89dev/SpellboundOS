#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 4 || $# -gt 5 ]]; then
    echo "Usage: $0 KERNEL_66_SOURCE KERNEL_OUTPUT INITRAMFS_GZ JOBS [CMDLINE]" >&2
    exit 2
fi

source_dir=$(realpath "$1")
output_dir=$(realpath -m "$2")
initramfs=$(realpath "$3")
jobs=$4
cmdline="${5:-rdinit=/spellbound_init spellbound.trial=45}"
script_dir=$(dirname "$(realpath "$0")")
test -r "$initramfs"
mkdir -p "$output_dir"

# Idempotently install the GPL-2.0-only google,extcon-shim pass-through driver.
if [[ ! -f "$source_dir/drivers/extcon/extcon-google-shim.c" ]]; then
    python3 - "$script_dir/patches/msm-5.15-google-extcon-shim.patch" "$source_dir" <<'PY'
import pathlib, sys
patch_text = pathlib.Path(sys.argv[1]).read_text(encoding="utf-8")
src_root = pathlib.Path(sys.argv[2])
c_section = patch_text.split("+++ b/drivers/extcon/extcon-google-shim.c\n@@ -0,0 +1,136 @@\n", 1)[1]
c_lines = [line[1:] for line in c_section.splitlines() if line.startswith("+")]
(src_root / "drivers/extcon/extcon-google-shim.c").write_text("\n".join(c_lines) + "\n", encoding="utf-8")

kconfig = src_root / "drivers/extcon/Kconfig"
ktxt = kconfig.read_text(encoding="utf-8")
if "config EXTCON_GOOGLE_SHIM" not in ktxt:
    idx = ktxt.rfind("\nendif")
    block = (
        "\nconfig EXTCON_GOOGLE_SHIM\n"
        '\ttristate "Google extcon USB pass-through shim"\n'
        "\tdepends on OF\n"
        "\thelp\n"
        "\t  Pass-through extcon driver for google,extcon-shim DTBO nodes.\n"
    )
    kconfig.write_text(ktxt[:idx] + block + ktxt[idx:], encoding="utf-8")

mk = src_root / "drivers/extcon/Makefile"
mtxt = mk.read_text(encoding="utf-8")
if "CONFIG_EXTCON_GOOGLE_SHIM" not in mtxt:
    mk.write_text(mtxt.rstrip() + "\nobj-$(CONFIG_EXTCON_GOOGLE_SHIM) += extcon-google-shim.o\n", encoding="utf-8")
PY
fi

# Handle host OpenSSL 3.5+ without deprecated ENGINE API in certs/extract-cert.c.
python3 - "$source_dir/certs/extract-cert.c" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
txt = p.read_text(encoding="utf-8")
old = "#ifdef OPENSSL_IS_BORINGSSL"
new = "#if defined(OPENSSL_IS_BORINGSSL) || defined(OPENSSL_NO_ENGINE)"
if old in txt and new not in txt:
    txt = txt.replace("#include <openssl/engine.h>", "#ifndef OPENSSL_NO_ENGINE\n#include <openssl/engine.h>\n#endif")
    txt = txt.replace(old, new)
    p.write_text(txt, encoding="utf-8")
PY

export ARCH=arm64
export LLVM=${LLVM:-1}
export KCONFIG_CONFIG="$output_dir/.config"
make_kernel=(make -C "$source_dir" O="$output_dir")

"${make_kernel[@]}" gki_defconfig
"$source_dir/scripts/kconfig/merge_config.sh" -m -O "$output_dir" \
    "$KCONFIG_CONFIG" "$script_dir/first-boot-6.6.config"
"$source_dir/scripts/config" --file "$KCONFIG_CONFIG" \
    --set-str INITRAMFS_SOURCE "$initramfs" \
    --set-str CMDLINE "$cmdline"
"${make_kernel[@]}" olddefconfig

required=(ARCH_QCOM ARM64_4K_PAGES BLK_DEV_INITRD RD_GZIP RD_LZ4 DEVTMPFS
    MODULES MODULE_FORCE_LOAD SERIAL_AMBA_PL011_CONSOLE EXTCON_GOOGLE_SHIM
    USB_GADGET USB_CONFIGFS USB_CONFIGFS_ACM USB_G_SERIAL)
for option in "${required[@]}"; do
    if ! grep -Fxq "CONFIG_$option=y" "$KCONFIG_CONFIG"; then
        echo "Kernel rejected CONFIG_$option=y." >&2
        exit 1
    fi
done
if grep -Fxq "CONFIG_INITRAMFS_FORCE=y" "$KCONFIG_CONFIG"; then
    echo "CONFIG_INITRAMFS_FORCE must remain disabled for vendor_kernel_boot module merge." >&2
    exit 1
fi

"${make_kernel[@]}" -j "$jobs" Image
