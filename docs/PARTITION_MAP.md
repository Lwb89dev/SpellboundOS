# Pixel Watch 3 (`sol`) Live Partition Map

Source: Live read-only `fastboot -s "$SERIAL" getvar all` on physical Pixel Watch 3 **`sol`** (`solios`, `SWP EMMC`, `logical-block-size: 0x200`, `version-bootloader: seluna-5.28-15165501`) collected on 2026-12-08.

> [!CAUTION]
> **Critical Slot Observation:** On this watch, **`current-slot` is `b`** (`slot-successful:b=yes`, `slot-unbootable:b=no`), while **`slot-unbootable:a=yes`**! Slot `_a` is NOT currently bootable. Never switch active slots or overwrite `_b` without an explicitly approved Gate E plan and verified recovery path.

## 1. Critical Bootloader, TEE & Qualcomm Firmware Partitions (NEVER TOUCH)

| Partition | Size (Hex) | Size (Human) | Slotted | Classification |
|---|---|---|---|---|
| `xbl_a`, `xbl_b` | `0x380000` | 3.5 MiB | A/B | **CRITICAL — NEVER TOUCH** |
| `xbl_config_a`, `xbl_config_b` | `0x20000` | 128 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `abl_a`, `abl_b` | `0x100000` | 1 MiB | A/B | **CRITICAL — NEVER TOUCH** (Fastboot bootloader) |
| `tz_a`, `tz_b` | `0x400000` | 4 MiB | A/B | **CRITICAL — NEVER TOUCH** |
| `hyp_a`, `hyp_b` | `0x80000` | 512 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `rpm_a`, `rpm_b` | `0x80000` | 512 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `devcfg_a`, `devcfg_b` | `0x20000` | 128 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `qupfw_a`, `qupfw_b` | `0x10000` | 64 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `keymaster_a`, `keymaster_b` | `0x80000` | 512 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `uefisecapp_a`, `uefisecapp_b` | `0x200000` | 2 MiB | A/B | **CRITICAL — NEVER TOUCH** |
| `imagefv_a`, `imagefv_b` | `0x200000` | 2 MiB | A/B | **CRITICAL — NEVER TOUCH** |
| `multiimgoem_a`, `multiimgoem_b` | `0x8000` | 32 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `multiimgqti` | `0x8000` | 32 KiB | Single | **CRITICAL — NEVER TOUCH** |
| `apdp_a`, `apdp_b` | `0x40000` | 256 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `eseproxy_a`, `eseproxy_b` | `0x10000` | 64 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `eseservice_a`, `eseservice_b` | `0x20000` | 128 KiB | A/B | **CRITICAL — NEVER TOUCH** |
| `adsp_oda_a`, `adsp_oda_b` | `0x300000` | 3 MiB | A/B | **CRITICAL — PRESERVE** (DSP firmware) |
| `modem_a`, `modem_b` | `0x8200000` | 130 MiB | A/B | **CRITICAL — DO NOT REPURPOSE** (radio/WLAN/BT firmware; GlieseOS modem-repurposing explicitly rejected) |
| `toolsfv` | `0x100000` | 1 MiB | Single | **CRITICAL — NEVER TOUCH** |

## 2. Device-Unique Calibration, Identity & Security Partitions (NEVER TOUCH / NEVER ERASE)

| Partition | Size (Hex) | Size (Human) | Classification |
|---|---|---|---|
| `persist` | `0x2000000` | 32 MiB | **UNIQUE CALIBRATION / IDENTITY — NEVER TOUCH** |
| `sensorstore` | `0x500000` | 5 MiB | **SENSOR CALIBRATION — NEVER TOUCH** |
| `modemst1`, `modemst2` | `0x200000` | 2 MiB each | **EFS / RADIO CALIBRATION — NEVER TOUCH** |
| `fsg` / `fsc` | `0x200000` / `0x20000` | 2 MiB / 128 KiB | **GOLDEN EFS / FS COOKIE — NEVER TOUCH** |
| `ddr` | `0x100000` | 1 MiB | **DDR TRAINING DATA — NEVER TOUCH** |
| `devinfo` | `0x1000` | 4 KiB | **DEVICE LOCK/BOARD INFO — NEVER TOUCH** |
| `dip` | `0x100000` | 1 MiB | **DEVICE IDENTITY — NEVER TOUCH** |
| `limits` | `0x1000` | 4 KiB | **THERMAL/POWER LIMITS — NEVER TOUCH** |
| `secdata` | `0x6400` | 25 KiB | **SECURITY DATA — NEVER TOUCH** |
| `ssd` | `0x2000` | 8 KiB | **QUALCOMM SSD KEYS — NEVER TOUCH** |
| `storsec` | `0x20000` | 128 KiB | **STORAGE SECURITY — NEVER TOUCH** |
| `spunvm` | `0x800000` | 8 MiB | **SPU NVM — NEVER TOUCH** |
| `uefivarstore` | `0x80000` | 512 KiB | **UEFI VARIABLES — NEVER TOUCH** |
| `frp` | `0x80000` | 512 KiB | **FACTORY RESET PROTECTION — NEVER TOUCH** |
| `keystore` | `0x80000` | 512 KiB | **KEYSTORE — NEVER TOUCH** |
| `pad`, `pad_ro1`, `pad_ro2`, `pad_rw` | various | alignment | **UNIDENTIFIED/ALIGNMENT — DO NOT TOUCH** |

## 3. Boot-Chain, AVB & OS Partitions

| Partition | Size (Hex) | Size (Human) | Slotted | Notes |
|---|---|---|---|---|
| `boot_a`, `boot_b` | `0x4000000` | **64 MiB** | A/B | Active kernel image (`boot_b`). M1 uses RAM-only `fastboot boot` (zero writes here). |
| `init_boot_a`, `init_boot_b` | `0x800000` | **8 MiB** | A/B | Generic Android ramdisk. |
| `vendor_boot_a`, `vendor_boot_b` | `0x4000000` | **64 MiB** | A/B | Vendor ramdisk + bootconfig + vendor cmdline. |
| `vendor_kernel_boot_a`, `vendor_kernel_boot_b` | `0x4000000` | **64 MiB** | A/B | Base DTB + vendor kernel `.ko` modules. |
| `dtbo_a`, `dtbo_b` | `0xA00000` | **10 MiB** | A/B | Device-tree board overlays. |
| `vbmeta_a`, `vbmeta_b` | `0x10000` | 64 KiB | A/B | Root AVB metadata. |
| `vbmeta_system_a`, `vbmeta_system_b` | `0x10000` | 64 KiB | A/B | System AVB metadata. |
| `vbmeta_vendor_a`, `vbmeta_vendor_b` | `0x10000` | 64 KiB | A/B | Vendor AVB metadata. |
| `super` | `0x1BA000000` | **6.91 GiB** | Single (dynamic) | Holds dynamic `system`, `product`, `vendor`, `system_ext`, `odm`, `vendor_dlkm`, `system_dlkm`. |
| `userdata` | `0x55ADFBE00` | **21.42 GiB** | Single | User data (wiped by OEM unlock or `fastboot -w`). |
| `metadata` | `0x1000000` | 16 MiB | Single | Android encryption/FBE metadata. |
| `misc` | `0x100000` | 1 MiB | Single | Bootloader control block (BCB). |
| `splash` | `0x20A4000` | 32.64 MiB | Single | Boot splash images. |
| `logdump` / `logfs` / `mdcompress` | 8 MiB / 2 MiB / 20 MiB | logs/dumps | Single | Bootloader/crash logs — leave untouched. |
