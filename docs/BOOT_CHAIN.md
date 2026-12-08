# Pixel Watch 3 Boot Chain & Candidate Image Analysis

Offline analysis derived from the verified `CP3A.260905.002` stock archives (`seluna` and `solios`), WOA `mu_seluna_platforms` `v0` UEFI images, and rebuilt SpellboundOS trial candidates (`build/pixel-watch3/trial-boot*.img`).

## 1. Stock Pixel Watch 3 Boot Chain (`CP3A.260905.002`)

```text
Qualcomm Primary Bootloader (PBL, ROM)
  └─> XBL (xbl.img, xbl_config.img) + TrustZone / Hypervisor / RPM / DevCfg / QUPFW
        └─> ABL (abl.img — Android Bootloader / Fastboot, version seluna-6.08-15857178)
              ├─> Reads vbmeta / vbmeta_system (AVB2 verification when locked)
              ├─> Loads boot_{a,b} (Android v4, raw ARM64 4 KiB Image, ramdisk=0)
              ├─> Loads init_boot_{a,b} (Android v4, generic ramdisk, LZ4)
              ├─> Loads vendor_kernel_boot_{a,b} (VNDRBOOT v4: DTB + 126 vendor .ko modules, LZ4)
              ├─> Loads vendor_boot_{a,b} (VNDRBOOT v4: bootconfig + vendor ramdisk, LZ4)
              └─> Applies matching overlay from dtbo_{a,b} (selected by board ID)
```

### Observed Stock Boot Metadata (`CP3A.260905.002`)
- **Stock kernel version:** `6.12.69-android16-6-g8348ff4d333b-ab15646682-4k` (Android 16 GKI, 4 KiB pages, raw ARM64 `Image`).
- **Stock `boot.img`:** 64 MiB (67,108,864 B), Android header v4, `kernel_size = 42,101,248`, `ramdisk_size = 0`, **`boot.img signature size = 0`**, AVB footer at end of partition image.
- **Stock `init_boot.img`:** 8 MiB (8,388,608 B), Android header v4, `kernel_size = 0`, `ramdisk_size = 2,617,755` (LZ4), `os_version = 17.0.0`, `os_patch_level = 2026-08`.
- **Stock `vendor_kernel_boot.img`:** 64 MiB, `VNDRBOOT` v4, page size `0x1000`, `dtb_size = 470,944` (identical SHA-256 `4ca2f9cd...` across `seluna` and `solios`), `vendor_ramdisk00 = 5,487,188` bytes (LZ4 cpio with 126 `.ko` modules including `dwc3-msm.ko`, `phy-msm-snps-hs.ko`, `eud.ko`, `google-extcon-shim.ko`, `msm_drm.ko`, `mcu_display.ko`, `touch_nt383x0.ko`, `google-battery.ko`, `qpnp-smblite-main.ko`, `sdhci-msm.ko`).
- **Stock `vendor_boot.img`:** 64 MiB, `VNDRBOOT` v4, `bootconfig` = `androidboot.console=ttyMSM0` / `androidboot.memcg=1`, vendor cmdline includes `swiotlb=noforce kpti=off bootconfig printk.devkmsg=on ...`.
- **Stock `dtbo.img`:** 8 MiB (differs between `seluna` SHA-256 `72471028...` and `solios` SHA-256 `c24d5f56...`); carries board-specific overlays (Novatek `nt383x0` touch, `qcom,pm5100@0` BMS/battery/charger, `google,extcon-usb-shim`, NXP `sn220` NFC, NXP `sr1xx` UWB).

## 2. Candidate RAM Boot Images vs. Stock & WOA UEFI

| Property | `trial-boot.img` (Common 6.12) | `trial-boot-msm.img` (MSM 5.15) | Stock `boot.img` (`CP3A.260905.002`) | WOA `luna-uefi.img` / `selene-uefi.img` |
|---|---|---|---|---|
| Source / Commit | Android Common `6.12.69` (`8348ff4d333b`) | Google MSM `5.15.164` (`android-wear-15.0.0_r0.12`, `3033cf168e7e`) | Google GKI `6.12.69` (`8348ff4d333b`) | `WOA-Project/mu_seluna_platforms` `v0` |
| Architecture / Pages | ARM64 raw `Image`, 4 KiB pages | ARM64 raw `Image`, 4 KiB pages | ARM64 raw `Image`, 4 KiB pages | ARM64 UEFI payload |
| Header Version | Android v4 (`header_size=1584`) | Android v4 (`header_size=1584`) | Android v4 | Android v4 |
| Total Image Size | 38,354,944 B (36.6 MiB) | 33,382,400 B (31.8 MiB) | 67,108,864 B (64 MiB partition) | 38,412,288 B (36.6 MiB) |
| Kernel Size | 38,349,312 B | 33,376,768 B | 42,101,248 B | 38,400,112 B |
| External Ramdisk Size | `0` (built-in `INITRAMFS_FORCE=y`) | `0` (built-in `INITRAMFS_FORCE=y`) | `0` (uses `init_boot`) | `0` |
| GKI `boot_signature` Size | `0` | `0` | `0` (AVB footer at 64 MiB) | **`4096` bytes** |
| Embedded Cmdline | `rdinit=/init spellbound.trial=45` (`CMDLINE_EXTEND=y`) | `rdinit=/init spellbound.trial=45` (`CMDLINE_EXTEND=y`) | From `vendor_boot` + DTB | N/A |
| Monaco USB Drivers | **Missing** (no built-in `dwc3-msm`/`phy-msm-snps-hs`/`eud`; serial output over USB not expected) | **Built-in** (`USB_DWC3_MSM`, `MSM_HSUSB_PHY`, `QCOM_EUD`, `QPNP_SMBLITE`, `USB_G_SERIAL`) | Out-of-tree `.ko` in `vendor_kernel_boot` | UEFI USB stack |
| QEMU 45s Smoke | **PASS** (verified 2026-12-08) | **PASS** (verified 2026-12-08) | N/A | N/A |
| Physical Boot | `NOT_TESTED` | `NOT_TESTED` | Stock OS | Upstream reported on `luna` |
| SHA-256 (current file) | `02f9dc8af042ca4964475a55f186e8b358c243e0a72bcbdfea3c5a82e870da24` | `a473bd2c546c47daa70165ce699c8ac9ca87e2d797406b32a30b8a345af40a83` | `1af7f4f3...` (`seluna`) / `9948bf6e...` (`solios`) | `679b36d7...` (`luna`) / `86ff9283...` (`selene`) |

## 3. Physical RAM Boot Results on `sol` (`CP2A.260603.001.S1`, 2026-12-08)

Live ADB/Fastboot inspection established that the connected `sol` watch runs **`CP2A.260603.001.S1`** with stock kernel **`6.6.118-android15-8-ge6d21220be73-ab15042318-4k`** and bootloader **`seluna-5.28-15165501`** (slot `_b`).

| Trial | Image | SHA-256 | Outcome (RAM-only `fastboot boot`, zero persistent writes) |
|---|---|---|---|
| **Trial #1** | `trial-boot-msm.img` (5.15.164 original) | `a473bd2c...` | `Booting OKAY [12.103s]`, immediate reboot back to stock Wear OS (no USB enumeration; missing `QCOM_APCS_IPC`/`RPMSG_QCOM_SMD`/`QCOM_SPMI_ADC5_GEN3`/`QTI_QBG`/`google,extcon-shim` + 5.15 vs 6.6 DTB mismatch). |
| **Trial #2** | `trial-boot-msm.img` (5.15.164 + RPM/PM5100/extcon-shim) | `5d514fda...` | `Booting OKAY [12.108s]`, immediate reboot back to stock Wear OS at normal temperature — confirmed 5.15.164 panics early against stock 6.6.118 DTB. |
| **Trial #3 (VERIFIED)** | **`trial-boot-6.6.img`** (`6.6.118-android15-8-ge6d21220be73-ab15042318-4k` hybrid RAM boot) | **`cb8f2ff19b074e7262a2ce8b90ea0d0f1da59f479b448a5abb3dd945fffe7bd2`** | **`Booting OKAY [12.103s]` → `0525:a4a7` Linux-USB Serial Gadget (`/dev/ttyACM0`) enumerated in ~2.2s → 44 consecutive live markers:** `SPELLBOUND_PID1_READY kernel=6.6.118-android15-8-ge6d21220be73-ab15042318-4k dt="Google Sol DVT 1.0" mods=45/0 udc=4e00000.dwc3` → clean 45s timed reboot back to stock Wear OS! |

### Why the `6.6.118` Hybrid RAM Architecture Worked on the First Try
1. Built from exact AOSP `android15-6.6` commit **`e6d21220be73`** (`CONFIG_LOCALVERSION="-android15-8-ge6d21220be73-ab15042318-4k"`).
2. **`CONFIG_INITRAMFS_FORCE=n`** with embedded `/spellbound_init` (`--init-name spellbound_init`) and `CONFIG_CMDLINE="rdinit=/spellbound_init spellbound.trial=45"` (`CMDLINE_EXTEND=y`): Linux unpacks `/spellbound_init` AND preserves the bootloader-provided LZ4 `vendor_kernel_boot_b` ramdisk (`/lib/modules/*.ko`) without colliding with `init_boot_b`'s `/init`.
3. Built-in GPL-2.0 pass-through driver `extcon-google-shim.c` binds to `google,extcon-usb-shim`, satisfying `fw_devlink.strict=1` while bypassing Google's `google,force-disabled-at-init` lock.
4. PID 1 (`/spellbound_init`) resolves `modules.dep` and loads **45/45** stock Monaco/PM5100/USB `.ko` modules with **0 failures** (`dwc3-msm.ko`, `phy-msm-snps-hs.ko`, `gcc-monaco.ko`, `rpm-smd.ko`, `qpnp-smblite-main.ko`, etc., skipping `google-extcon-shim.ko`), bringing up `4e00000.dwc3` and `/dev/ttyGS0` (`0525:a4a7`) purely in RAM.
5. Confirmed unlocked `seluna-5.28-15165501` ABL accepts Android v4 `boot_signature size = 0` with zero fabricated signatures.
