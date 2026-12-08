#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 4 ]]; then
    echo "Usage: $0 KERNEL_SOURCE KERNEL_OUTPUT INITRAMFS_GZ JOBS" >&2
    exit 2
fi

source_dir=$(realpath "$1")
output_dir=$(realpath -m "$2")
initramfs=$(realpath "$3")
jobs=$4
script_dir=$(dirname "$(realpath "$0")")
monaco_config="$source_dir/arch/arm64/configs/vendor/monaco_GKI.config"
test -r "$initramfs"
mkdir -p "$output_dir"

export ARCH=arm64
export LLVM=${LLVM:-1}
export KCONFIG_CONFIG="$output_dir/.config"
make_kernel=(make -C "$source_dir" O="$output_dir")
configs=("$script_dir/first-boot-base.config")
required=(ARCH_QCOM ARM64_4K_PAGES BLK_DEV_INITRD DEVTMPFS INITRAMFS_FORCE
    SERIAL_AMBA_PL011_CONSOLE USB_G_SERIAL)
if [[ -f "$monaco_config" ]]; then
    shim_patch="$script_dir/patches/msm-5.15-google-extcon-shim.patch"
    if [[ -f "$shim_patch" && ! -f "$source_dir/drivers/extcon/extcon-google-shim.c" ]]; then
        patch -d "$source_dir" -p1 < "$shim_patch"
    fi
    configs=("$monaco_config" "${configs[@]}" "$script_dir/first-boot.config")
    required+=(ARCH_MONACO SDW_GCC_MONACO QCOM_APCS_IPC RPMSG_QCOM_SMD
        QCOM_GDSC_REGULATOR REGULATOR_STUB PINCTRL_QCOM_SPMI_PMIC
        QCOM_SPMI_ADC5_GEN3 QTI_QBG EXTCON_GOOGLE_SHIM QCOM_EUD QPNP_SMBLITE
        USB_DWC3_MSM MSM_HSUSB_PHY)
fi

"${make_kernel[@]}" gki_defconfig
"$source_dir/scripts/kconfig/merge_config.sh" -m -O "$output_dir" \
    "$KCONFIG_CONFIG" "${configs[@]}"
"$source_dir/scripts/config" --file "$KCONFIG_CONFIG" \
    --set-str INITRAMFS_SOURCE "$initramfs" \
    --set-str CMDLINE "rdinit=/init spellbound.trial=45"
"${make_kernel[@]}" olddefconfig

for option in "${required[@]}"; do
    if ! grep -Fxq "CONFIG_$option=y" "$KCONFIG_CONFIG"; then
        echo "Kernel rejected CONFIG_$option=y. Check the source revision and Kconfig dependencies." >&2
        exit 1
    fi
done

"${make_kernel[@]}" -j "$jobs" Image
