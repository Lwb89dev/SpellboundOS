# SpellboundOS Declarative Persistent Installation Manifest (Gate E)

> [!CAUTION]
> **PERSISTENT_FLASH_AUTHORIZED: YES — `boot_b` and `userdata` ONLY (owner approvals, 2026-12-10)**  
> The owner approved Gate E on 2026-12-10 and confirmed the flash of `boot_b`. The owner then separately approved using `userdata` for SpellboundOS state; this erases the Wear OS user data. Every other partition in Section 2 stays untouched. Any other persistent write needs a new owner approval.

## 1. Exact Physical Device Profile

| Field | Verified Value (2026-12-08) |
|---|---|
| `DEVICE_VARIANT` | `sol` (`solios`, 45 mm Wi-Fi) |
| `STOCK_FIRMWARE` | `CP2A.260603.001.S1`. The `CP3A.260905.002` factory set requires bootloader `seluna-6.08` and is **not** a valid restore for this unit's boot chain; use the §3a backup. |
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
| `boot_b` *(only after Stage H5/H6 + owner Gate E sign-off)* | `b` | `64 MiB` (`0x4000000`) | Signed Android v4 `spellbound-os-6.6.img` (~34 MiB, `< 64 MiB`, embedded initramfs) | Watch fails to boot userspace; `abl_b` Fastboot remains intact (hold crown + side button) | `fastboot flash boot_b boot_b-stock.img && fastboot reboot`, using the bit-exact backup of this unit's own `boot_b` (`c7444438…`, see §3a). The CP3A factory `boot.img` does not match this unit. |

> [!WARNING]
> Because `slot-unbootable:a=yes` on this unit, A/B automatic fallback to `_a` is **NOT** available unless `_a` is first populated with a verified bootable stock image. Therefore, before any Gate E flash of `boot_b`, a bit-exact restore image of the unit's own `boot_b` and the Fastboot entry must be confirmed on the desk. Both were confirmed on 2026-12-10 (§3a).

## 3a. Gate E Execution Record (2026-12-10)

| Step | Result |
|---|---|
| Device check | `product=sol`, serial matches, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000` |
| Restore image | The `CP3A.260905.002` factory `boot.img` (`9948bf6e…`) does **not** match this unit, which runs bootloader `seluna-5.28` while CP3A needs `seluna-6.08`. A bit-exact copy of the live `boot_b` was taken instead from a RAM-booted SpellboundOS: the partition was opened `O_RDONLY` by `diag part-dump`, sent as base64 over the USB console and rebuilt with `tools/rebuild_part_dump.py`. Every 8 MiB range and the whole partition matched the on-device SHA-256 (`diag part-hash`). |
| Backup set | `boot_b` `c7444438…5fa5893`, `init_boot_b` `26729e3a…`, `vendor_boot_b` `1dc685bf…`, `vendor_kernel_boot_b` `2f2930a6…`, `dtbo_b` `f0cea316…`, `vbmeta_b` `40fe794e…`. Stored outside the repo, in two host locations. |
| Image | `gate-e-v19-boot.img` (`f95870c3…dd4ff0d4`, 34.5 MiB, header v4, kernel `6.6.118` with embedded initramfs). Kernel command line: `spellbound.m2=h1 spellbound.autostart=1`, no safety reboot. The exact bytes were RAM-tested with `fastboot boot` before the flash. |
| Flash | `fastboot flash boot_b gate-e-v19-boot.img` → OKAY. `slot-unbootable:b=no` afterwards. |
| Verification | Booted from flash. The autostart bring-up (stock modules, battery, DRM display, input, Cortex-M33 MCU) completed without a host. On-device `boot_b` SHA-256 `0fd4b31d…` equals the image followed by the untouched stock tail. |

| Update (same night) | `gate-e-v21-boot.img` (`e926b17b…`) replaced v19 on `boot_b` after a RAM test. Input devices that appear after boot (the Novatek touch and the PixArt crown) are now picked up; the crown driver is loaded from the read-only stock `vendor_dlkm`. On-device `boot_b` SHA-256 is `08226838…` (image followed by the stock tail). |

| `userdata` (owner approval) | The host formatted `userdata` once as ext4 with label `spellbound-data`: Android `mke2fs -E android_sparse`, 5,615,099 × 4 KiB blocks, with a journal, sent with `fastboot flash userdata` (6.4 MB sparse). Init never formats. Early in boot it loads the eMMC driver and mounts `userdata` on `/var/lib/spellbound` (`nosuid,nodev,noexec,noatime`), and only when the superblock carries that label. Otherwise the state stays in RAM. |
| BLE + clock | The pairing key is created once at `ble/psk` (0600, fsync'd) and rotated with `companion pairing-key --rotate`. From `gate-e-v63` the owner no longer has to read it: Settings → Pair phone makes a new key together with the phone (six-digit number compared on both screens, `PAIRING.md`) and replaces `ble/psk` atomically only after the owner's tap and the phone's proof. From the image after `gate-e-v51` the watch also draws its own Bluetooth address once and keeps it at `ble/addr` (0600; `companion ble-address`), so the phone has to be paired again once after that image. BLE now starts automatically, and the Pixel 10 reconnects after every reboot (v3, ECDH-P256 + AES-256-GCM). The PMIC RTC cannot be set, so, as Android does, the wall-clock offset from the RTC is stored at `clock/rtc_offset.json` on every companion sync and applied at boot. After a reboot the clock was within 282 ms of the phone before BLE connected. |
| Fitness service | A single USF session on the sensor hub: `/dev/nanohub` is one channel, and diagnostic sessions take it over while they run. **Steps:** the hub's own low-power Step Counter is subscribed all the time, with no LEDs. Its count restarts with every subscription and boot, so a daily total is kept at `steps/today.json` (0600) and reset at local midnight; verified 157 steps counted for 157 walked, kept across a reboot. **Heart rate:** a 45 s raw-PPG window every 5 minutes, with the median of at least 3 estimates above quality 0.4 (58–59 bpm on the wrist). There is no window on USB power: on the cradle the PPG measured false pulses (50–100 bpm), and the watch cannot be on the wrist there. **No wrist, no light (candidate v54, RAM-booted only):** a window first looks for a wrist for 5 s (lag-1 smoothness of the high-passed PPG contact channels, or the hub's off-body reading); without one the LEDs go off and the sensor rests until the step counter, the tilt or the gaze sensor reports, with a hold of 10 s doubling to 1 min after repeated misses. Each window's per-channel PPG statistics go to `fitness/hr_windows.log` (0600, 64 KiB rotation). |
| Charging | The autostart loads the stock `google-charger.ko` (read-only `vendor_dlkm`). Without it the PMIC charger stayed disabled on USB, and the battery drained on the cradle. Verified: `Charging`, 150 → 92 mA tapering at the 4.48 V float on a PC USB port. |
| Image | `gate-e-v28-boot.img` (`97960187…`) on `boot_b`. On-device hash `bd520f92…` (image followed by the stock tail). |
| Image (2026-12-11, owner approval) | `gate-e-v42-boot.img` (`f5b264f8…`) replaced v28 on `boot_b` after a RAM test: suspend that releases the boot votes, auto sleep on by default, deep idle (s2idle). On-device hash `dcf655ee…` (image followed by the stock tail). |
| Image (2026-12-11 night, owner approval) | `gate-e-v48-boot.img` (`2d25c941…`) replaced v42 on `boot_b` after a RAM test and a 33 min wrist test: heart-rate window that lets the SoC sleep, window closed on time, 0.5 s wake for hub data. Pre-flash check: `product=sol`, serial, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`. On-device hash `6ea7ccc3…` (image followed by the stock tail). Booted from flash: 11 services, deep idle on, step total kept. |
| Image (2026-12-11 late night, owner approval) | `gate-e-v51-boot.img` (`f08cf738…`) replaced v48 on `boot_b` after a RAM test and a wrist test of the same code (v50): the screen wakes on a raise of the wrist (hub `TiltToWake` and `GazeSensor`), and goes off 5 s after the last touch. Same pre-flash checks as for v48 (`product=sol`, serial, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`). On-device hash `de979ba0…` (image followed by the stock tail). Booted from flash: 11 services, deep idle on, both gesture sensors subscribed, stored screen timeouts 3/5/20 s. |
| Image (2026-12-12, owner approval) | `gate-e-v55-boot.img` (`b3d07075…`, 35,885,056 bytes) replaced v51 on `boot_b`: the branch `ui/native-design-system` (native UI, Quick Settings, Settings) plus the heart-rate search for a wrist, and everything of the v52 audit (per-watch Bluetooth address, first-boot console question). **Only the cradle and a RAM boot have seen it; nothing was tried on the wrist or with a finger.** Same pre-flash checks as before (`product=sol`, serial <watch-serial>, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`). On-device hash `b8b1c0ef…` = the image followed by the stock tail from its length on (computed on the host from `boot_b-stock.img`). Booted from flash: 11 services, boot healthy, deep idle on, `ui status` screen=home, DRM display 456×456. Restore: flash `gate-e-v51-boot.img` (`f08cf738…`, 35,426,304 bytes) to `boot_b`; the tail beyond it is no longer the stock tail between 35,426,304 and 35,885,056 bytes, so its on-device hash will differ from the one recorded for v51, and `boot_b-stock.img` restores the stock Wear OS image. |
| Image (2026-12-12 afternoon, owner approval) | `gate-e-v63-boot.img` (`67ccce0c…`, 35,885,056 bytes) replaced v55 on `boot_b` after a RAM boot of the same file: the smooth UI of v62 (57 fps Home swipe and notification scroll measured on the watch), ring pager, crown press = exercise menu with 44 types, the phone finding the watch by its service, and pairing by comparing a six-digit number (`PAIRING.md`). Pre-flash checks: `current-slot=b`, the on-device hash of the old image equal to the host's image-plus-stock-tail computation (`b8b1c0ef…`); the other `getvar` checks of the earlier rows were not repeated. On-device hash `b0f0f13a…` = the image followed by the stock tail, equal to the host's computation. Booted from flash: services up, BLE advertising, pairing window closed. The owner then paired the real phone with the real watch by the new method ("funziona"). **Not yet seen: a day on the wrist with this image.** The previous app on the phone was uninstalled (it carried the Android debug signature) and the project-signed APK installed. |
| Image (2026-12-12 evening, owner approval "si") | `gate-e-v64-boot.img` (`1fab19d2…`, 35,885,056 bytes) replaced v63 on `boot_b` after a RAM boot of the same file: the fixes of the first day on v63 (`f600c71`): crown press = KEY_POWER and side button = KEY_VOLUMEDOWN on `qpnp_pon` (v63 mapped the first to Back and dropped the second), crown rotation noise no longer wakes the screen or fills the log (ring 1024 lines), the "phone connected" indicator follows the authenticated GATT session, and each `auto_suspend` change is logged. On-device hash `ce09adad…` = the image followed by the stock tail. Booted from flash, the phone authenticated again. **Restore to v63:** flash `gate-e-v63-boot.img` (on-device hash `b0f0f13a…`). **Not in this image (source only, not built):** sealed Wi-Fi and NIP-46 credentials and the auto-sleep guard. |
| Image (2026-12-13 afternoon, owner approval "scrivila su boot_b") | `gate-e-v65-boot.img` (`d4061b55…`, 35,950,592 bytes) replaced v64 on `boot_b` after a RAM boot of the same file: the stock fuel gauge `hvdcp_opti` runs (kernel percentage now follows the battery: 85% frozen before, 45–48% read after), heart-rate windows are shown only when trustworthy, the screen lights on a tilt plus a gaze (not on a gaze alone, never on the charger), and the health history for the phone (`fitness/history.bin`, `msgHealthQuery` 0x54). Same pre-flash checks (`product=sol`, serial, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`); on-device `diag part-hash boot_b` = `7229f5bf…` = image followed by the stock tail. Restore to v64 = flash `gate-e-v64-boot.img`. New on `userdata`: `gauge/hvdcp_opti/` (bind-mounted at `/mnt/vendor/persist/hvdcp_opti`) and `fitness/history.bin`. The stock `persist` partition is not touched. |

**Restore to stock Wear OS:**
1. Enter Fastboot with `reboot bootloader` on the USB console, or with the crown and side button held from power-off.
2. Run `fastboot flash boot_b boot_b-stock.img` with the verified backup (`c7444438…`).
3. Run `fastboot -w`. `userdata` now holds the SpellboundOS ext4 volume, so Wear OS needs it wiped, together with `metadata`, and recreates its encrypted user data on first boot.
4. Run `fastboot reboot`.

## 4. Offline Signed Update Architecture (`pixel-watch3/updater.go`)

- Signed Ed25519 manifest (`SignedUpdateManifest` v1) + SHA-256 payload check + board (`sol`) + minimum bootloader (`seluna-5.28-15165501`) + anti-rollback `version_code` check + battery guard (`>= 30%` or charging) + atomic staging + explicit user confirmation.
- No generic partition-flashing API is ever exposed to the Android companion app.
