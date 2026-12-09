# SpellboundOS Declarative Persistent Installation Manifest (Gate E Draft)

> [!CAUTION]
> **PERSISTENT_FLASH_AUTHORIZED: NO**  
> This document is a **reviewable declarative plan only**. No persistent partition writes have been executed or authorized. All Pixel Watch 3 hardware testing continues strictly via reversible RAM-only `fastboot boot`.

## 1. Exact Physical Device Profile

| Field | Verified Value (2026-12-08) |
|---|---|
| `DEVICE_VARIANT` | `sol` (`solios`, 45 mm Wi-Fi) |
| `STOCK_FIRMWARE` | `CP2A.260603.001.S1` (stock restore set: `CP3A.260905.002`, SHA-256 verified) |
| `KERNEL_VERSION` | `6.6.118-android15-8-ge6d21220be73-ab15042318-4k` |
| `BOOTLOADER_VERSION` | `seluna-5.28-15165501` |
| `ACTIVE_SLOT` | `b` (`slot-successful:b=yes`, **`slot-unbootable:a=yes`**) |
| `BOOTLOADER_LOCK_POLICY` | **NEVER relock bootloader with custom/unsigned images** |

## 2. Preserved Stock Partitions (ZERO WRITES)

The following partitions MUST NEVER be erased, modified, resized, or repurposed:
- **Boot chain & TEE:** `xbl_a/b`, `xbl_config_a/b`, `abl_a/b`, `tz_a/b`, `hyp_a/b`, `rpm_a/b`, `devcfg_a/b`, `qupfw_a/b`, `keymaster_a/b`, `uefisecapp_a/b`, `imagefv_a/b`, `apdp_a/b`, `eseproxy_a/b`, `eseservice_a/b`, `toolsfv`
- **Hardware firmware (NEVER repurpose modem):** `modem_a/b` (130 MiB), `adsp_oda_a/b` (3 MiB), `super` (`vendor_b`, `vendor_dlkm_b` mounted read-only via `dm-linear`)
- **Device-unique calibration & identity:** `persist`, `sensorstore`, `modemst1`, `modemst2`, `fsg`, `fsc`, `ddr`, `devinfo`, `dip`, `limits`, `secdata`, `ssd`, `storsec`, `spunvm`, `uefivarstore`, `frp`, `keystore`
- **Recovery & AVB/DTB:** `vendor_boot_b`, `vendor_kernel_boot_b`, `dtbo_b`, `init_boot_b`

## 3. Proposed Future Gate-E Target (Pending Independent Owner Approval)

| Target Partition | Slot | Partition Size | Proposed Image | Failure Consequence | Exact Restore Method |
|---|---|---|---|---|---|
| `boot_b` *(only after Stage H5/H6 + owner Gate E sign-off)* | `b` | `64 MiB` (`0x4000000`) | Signed Android v4 `spellbound-os-6.6.img` (~34 MiB, `< 64 MiB`, embedded initramfs) | Watch fails to boot userspace; `abl_b` Fastboot remains intact (hold crown + side button) | `fastboot flash boot_b stock-boot.img && fastboot reboot` (using verified stock `CP3A.260905.002` `boot.img`) |

> [!WARNING]
> Because `slot-unbootable:a=yes` on this unit, A/B automatic fallback to `_a` is **NOT** available unless `_a` is first populated with a verified bootable stock image. Therefore, before any Gate E flash of `boot_b`, the exact stock `boot_b` / `CP3A.260905.002` restore image and Fastboot entry must be confirmed on the desk.

## 4. Offline Signed Update Architecture (`pixel-watch3/updater.go`)

- Signed Ed25519 manifest (`SignedUpdateManifest` v1) + SHA-256 payload check + board (`sol`) + minimum bootloader (`seluna-5.28-15165501`) + anti-rollback `version_code` check + battery guard (`>= 30%` or charging) + atomic staging + explicit user confirmation.
- No generic partition-flashing API is ever exposed to the Android companion app.
