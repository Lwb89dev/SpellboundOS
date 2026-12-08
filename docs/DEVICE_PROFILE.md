# Pixel Watch 3 Device Profile

Status: **MILESTONE M0 & M1 HARDWARE VERIFIED (RAM Boot `SPELLBOUND_PID1_READY` confirmed on physical `sol`)** — 2026-12-08

> [!NOTE]
> Raw device identifiers (serial numbers, MAC addresses, IMEI/EID) are intentionally omitted from Git. Raw ADB and Fastboot dumps are stored locally in ignored `build/pixel-watch3/local-diagnostics/`.

## 1. Host & Transport Verification

- Host OS: `Linux omarchy 7.3.6-11-omarchy x86_64`
- `adb` / `fastboot`: `37.0.1-15733141` (`/home/antona89/Android/Sdk/platform-tools/`)
- USB IDs observed on official 4-pin charging cradle:
  - ADB mode: `18d1:4e11` (Google Inc.)
  - Fastboot mode: `18d1:4ee0` (Google Inc., `is-userspace: no`)
- Single Android device connected; all commands bound explicitly with `-s "$SERIAL"`.

## 2. Verified Physical Hardware & Firmware Identity

| Field | Verified Live Value | Source |
|---|---|---|
| Physical Variant | **`sol`** (Pixel Watch 3, **45 mm Wi-Fi/Bluetooth**) | `ro.product.device` / `fastboot getvar product` |
| Firmware Family | **`solios`** | `ro.product.vendor.device` / `ro.product.board` |
| Model / SKU / Revision | `Pixel Watch 3` / **`GGE4J`** / `MP1.0` (`hw-revision: 10000`) | `ro.product.model` / `ro.boot.hardware.sku` / `getvar` |
| SoC / Platform | Qualcomm **`sw5100`** (`monaco`), 4× ARMv8 cores (`0x51/0x801`) | `ro.boot.hardware.soc` / `/proc/cpuinfo` |
| Storage Type | `SWP EMMC` (`logical-block-size: 0x200`) | `fastboot getvar variant` |
| Build Fingerprint | `google/sol/sol:17/CP2A.260603.001.S1/15396605:user/release-keys` | `ro.build.fingerprint` |
| Build ID / Incremental | **`CP2A.260603.001.S1`** / `15396605` | `ro.build.id` / `ro.build.version.incremental` |
| Android Release / Security Patch | Android `17` / **`2026-06-05`** | `ro.build.version.release` / `security_patch` |
| Stock Kernel Release | **`6.6.118-android15-8-ge6d21220be73-ab15042318-4k`** (`#1 SMP PREEMPT Tue Mar 17 2026`, 4 KiB pages) | `uname -a` |
| Stock Android Userspace ABI | 32-bit `armeabi-v7a,armeabi` on ARM64 kernel (`armv8l`) | `ro.product.cpu.abilist` |
| Bootloader Version | **`seluna-5.28-15165501`** (`kernel: uefi`) | `ro.boot.bootloader` / `fastboot getvar` |
| Baseband Version | `g5100-00273.2-260511-W-15392150` | `fastboot getvar version-baseband` |
| Active Slot & Slot Health | **`b`** (`slot-successful:b=yes`, `slot-unbootable:b=no`, **`slot-unbootable:a=yes`**) | `fastboot getvar all` |
| Verified Boot & Lock State | `verifiedbootstate=green`, `unlocked=no`, `secure=yes` | `getprop` / `fastboot getvar` |
| OEM Unlock Ability | **`0`** (OEM unlocking not yet enabled in Wear OS Developer Options) | `fastboot flashing get_unlock_ability` |
| Max Fastboot Download Size | `0x18000000` (384 MiB) | `fastboot getvar max-download-size` |

## 3. Memory, Storage, Power & Thermal Baseline (Under Stock Wear OS)

- **RAM:** `MemTotal: 1,786,776 kB` (~1.70 GiB); `MemAvailable: 661,744 kB` (~646 MiB) under Wear OS.
- **Usable `/data` storage:** `21 GiB` (`userdata` partition `0x55ADFBE00` ≈ 21.42 GiB; `super` `0x1BA000000` ≈ 6.91 GiB).
- **Battery & Charging (during inspection):** `100%`, `4487 mV` (`4447 mV` OCV in fastboot), `24.9 °C`, USB powered (`500 mA` max charging current), `battery-soc-ok: yes`.
- **Power supplies in sysfs:** `battery`, `bms`, `qcom_usb`, `sw5100_bms`, `usb`.
- **Thermal zones (24 zones):** `cpuss-0` (28.8°C), `cpuss-1` (28.5°C), `gpu` (27.1°C), `sdm-skin-therm` (25.6°C), `battery` (24.9°C), `sw5100_bms` (24.9°C), `pm5100-tz` (26.4°C), `xo-therm` (26.4°C), `wlan` (27.5°C), `audio-therm` (25.4°C), `mapss` (28.1°C), `pm5100-bcl-lvl{0..2}`, `pm5100-ibat-lvl{0..1}`, etc.

## 4. Display, Input, Sensors & Radios (Observed via Stock ADB)

- **Display:**
  - Resolution: **`456 × 456`** circular OLED (`321.73 dpi`, corner radius `228 px`), refresh rates `60 / 30 / 20 Hz`.
  - Panel command line: `msm_drm.dsi_display0=qcom,mdss_dsi_wj014sgm_amoled_14_cmd:`.
  - Kernel interfaces: **`/dev/dri/card0`** + `/dev/dri/renderD128` + `/sys/class/backlight/panel0-backlight`. **No `/dev/fb0`** present!
- **Input (`evdev`):**
  - `/dev/input/event7`: `NVTCapacitiveTouchScreen` (`TOUCH | TOUCH_MT`) — Novatek `nt383x0`.
  - `/dev/input/event5`: `petc_pixart_pat9xxx` (`ROTARY_ENCODER`) — PixArt optical rotary crown bridged via `soc:petc_if@0` MCU.
  - `/dev/input/event0`: `gpio-keys` (`soc:gpio_keys`).
  - `/dev/input/event1`: `qpnp_pon` (`pm5100@0:pon_hlos@1300`).
  - `/dev/input/event4` (`petc`), `/dev/input/event6` (`petc_qpnp_pon`) — MCU-bridged buttons.
- **Sensors (76 Android hardware/fused sensors reported by `sensorservice`):**
  - TDK Accelerometer & Gyroscope (up to 200 Hz, 3000-event FIFO)
  - STMicro Magnetometer (up to 100 Hz)
  - AMS Ambient Light Sensor
  - Goermicro Barometer / Pressure Sensor (up to 64 Hz)
  - Google Heart Rate, Step Counter/Detector, and fused orientation/gravity/linear-accel sensors
  - `/sys/bus/iio/devices/` is SELinux-restricted under stock ADB shell (`Permission denied`); sensor hub transport (ADSP/MCU vs IIO) will be confirmed in RAM-boot diagnostics.
- **Radios & Connectivity:**
  - Wi-Fi interface: `wlan0` (production policy: disabled by default).
  - Bluetooth: Qualcomm controller (`bluetooth.profile.*`, `bluetooth_gci`; no `/sys/class/bluetooth/` in Android stack — uses Android BT HAL / HCI transport).
  - GNSS: Hardware `GnssService` (`MP1.0`), supports satellite bearing/speed/altitude.
  - USB: `persist.sys.usb.config=adb`, `/sys/class/udc/` restricted under stock ADB shell.
