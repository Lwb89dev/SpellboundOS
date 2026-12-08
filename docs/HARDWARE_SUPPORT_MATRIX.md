# Pixel Watch 3 Hardware Support Matrix

Target platform: Qualcomm Snapdragon W5 Gen 1 (SW5100 / `monaco`).  
Physical variants: `helios` (41mm Wi-Fi, `solios`), `sol` (45mm Wi-Fi, `solios`), `selene` (41mm LTE, `seluna`), `luna` (45mm LTE, `seluna`).

Evidence sources inspected:
- Live read-only ADB & Fastboot inventory on physical **`sol`** (`solios`, `CP2A.260603.001.S1`, kernel `6.6.118`, bootloader `seluna-5.28-15165501`) collected 2026-12-08.
- Stock `CP3A.260905.002` `vendor_kernel_boot.img` (126 `.ko` modules + DTB) and `dtbo.img`.
- Existing SpellboundOS `pixel-watch3/` Go userspace and QEMU verification.
- Physical SpellboundOS RAM boot: **VERIFIED (Milestones M1 & M2 complete on 2026-12-08)** — Linux `6.6.118` + full 10-service PID 1 (`/spellbound_init`, `109.1 / 1729.3 MiB`) + real 456×456@60Hz OLED DRM/KMS rendering (`wj014sgm_amoled_14_cmd` + `panel0-backlight`), real battery (`98% 4453mV 27°C`), real thermal zones (`27.5–28.9°C`), real RTC (`/dev/rtc0`), read-only 20-partition eMMC discovery, and Novatek touch (`NVTCapacitiveTouchScreen`) + side buttons.

| Subsystem | Observed Stock PW3 Hardware / Driver (`CP3A.260905.002`) | SpellboundOS Userspace Support | Current Status | Notes / Blockers |
|---|---|---|---|---|
| SoC / CPU / Timers | SW5100 (`monaco`), 4x Cortex-A53, `gcc-monaco.ko`, `qcom-cpufreq-hw.ko` | Linux ARM64 4 KiB pages, PID 1 (`/spellbound_init`) | **`HARDWARE_TESTED`** | Verified on `Google Sol DVT 1.0` (`6.6.118`, RAM boot, 10/10 services, `109.1 / 1729.3 MiB`) |
| USB Device (Diagnostics) | `dwc3-msm.ko`, `phy-msm-snps-hs.ko`, `eud.ko`, `google,extcon-usb-shim` | `first_boot.go` (`/dev/ttyGS0`), `extcon-google-shim.c`, `usb_gadget.go` | **`HARDWARE_TESTED`** | Verified `4e00000.dwc3` + `0525:a4a7` `/dev/ttyACM0` interactive shell & telemetry |
| eMMC Storage (Read-only) | `sdhci-msm.ko`, `cqhci.ko`, `qcom_ice.ko` | `diag.go` sysfs + `/dev/block` partition discovery | **`HARDWARE_TESTED`** | Verified 20/20 boot/system/userdata partitions read-only (`mmcblk0p*`) |
| PMIC / Battery / Charger | `qcom,pm5100@0`, `spmi-pmic-arb.ko`, `qpnp-smblite-main.ko`, `qti-qbg-main.ko`, `google-battery.ko`, `google-bms.ko`, `sw5100_bms.ko` | `power.go` (`/sys/class/power_supply`) | **`HARDWARE_TESTED`** | Verified live `Battery (battery): 98% 4453mV 26-27°C`; auto-suspend kept opt-in |
| RTC | `rtc-pm8xxx.ko` | `clock.go` (`/dev/rtc0`) | **`HARDWARE_TESTED`** | Verified `/dev/rtc0` read on real hardware |
| Thermal Zones | `qcom-spmi-adc5-gen3.ko`, `xo-therm`, `audio-therm`, `sdm-skin-therm` | `thermal.go` (`/sys/class/thermal`) | **`HARDWARE_TESTED`** | Verified 3 real zones (`27.5–28.9°C`, `level=nominal`) |
| Hardware Watchdog & pstore | `qcom_soc_wdt.ko`, `qcom_wdt_core.ko`, `qcom-reboot-reason.ko`, `pstore` | `watchdog.go` (opt-in), `diag pstore` | **`HARDWARE_TESTED`** | Verified `console-ramoops-0` pstore capture; hardware WDT remains opt-in |
| OLED Display (MIPI-DSI) | `msm_drm.ko`, `dispcc-monaco.ko`, `mcu_display.ko`, `qcom,mdss_dsi_wj014sgm_amoled_14_cmd` | `display_drm.go` (456×456 aligned 32-bit DRM dumb-buffer + `DIRTYFB`), `power.go` (`panel0-backlight`) | **`HARDWARE_TESTED`** | Verified live 456×456@60Hz OLED rendering (`stride=1920`, `panel0-backlight` 60–70%, visually confirmed by owner) |
| GPU (Adreno 702) | `msm_kgsl.ko`, `gpucc-monaco.ko` | CPU rendering currently (no GPU dependency) | `NOT_IMPLEMENTED` | Software/dumb-buffer rendering preferred initially for simplicity |
| Touchscreen | Novatek `touch_nt383x0.ko`, `wear_touch_interface.ko` | `input.go` (`evdev` MT touch decoder) | **`HARDWARE_TESTED`** | Verified `/dev/input/event2` (`NVTCapacitiveTouchScreen`, IRQ 133) bound to `input-mgr` |
| Crown & Side Buttons | `pm8941-pwrkey.ko`, `qcom-pon.ko`, `petc_pixart_pat9xxx` (crown in `/vendor/lib/modules`) | `input.go` (`REL_WHEEL`/`REL_WHEEL_HI_RES`, `KEY_*`) | **`PARTIAL`** | Side buttons (`qpnp_pon`, `gpio-keys`) **`HARDWARE_TESTED`**; rotary crown module in `/vendor/lib/modules` pending Stage H3b |
| Haptics / Vibrator | Cirrus Logic `cs40l26@43` (in `/vendor/lib/modules`) | `haptics.go` (fixed `evdev` FF duration sleep + async router) | `UNIT_TESTED` | Pending `/vendor/lib/modules` load in Stage H3b |
| Bluetooth / BLE | Qualcomm radio + firmware (exact transport TBD via ADB) | `bluez.go` (BlueZ D-Bus GATT) | `UNIT_TESTED` | Requires `dbus-daemon`, `bluetoothd`, HCI transport & radio firmware in userspace |
| Wi-Fi | Qualcomm WLAN (production policy: disabled by default) | `net.go` (`wpa_supplicant` client) | `QEMU_TESTED` | Isolate behind dev-only build flag for production |
| Cellular / LTE Modem | `g5100` (`seluna` variants only; production policy: disabled) | None | `NOT_IMPLEMENTED` | Disabled in production; never repurpose modem partition |
| Fitness Sensors (IMU/PPG/Baro/Mag/Temp/SpO2/ECG) | Co-processor / ADSP / MCU (`qcom_q6v5_pas.ko`, `mcu_transport.ko`, `qcom_glink.ko`, `qmi_helpers.ko`) | `sensors.go` (assumes Linux IIO `/sys/bus/iio/devices`) | `PARTIAL` | **Critical risk:** PW3 sensors likely live behind ADSP/MCU sensor hub (QMI/RPMsg/MCU transport), not plain IIO; verify via ADB `dumpsys sensorservice` |
| GNSS | Qualcomm GNSS / ADSP / MCU (TBD via ADB) | None in `pixel-watch3/` | `NOT_IMPLEMENTED` | Stage H6; requires firmware/QMI investigation |
| Audio (Speaker / BT Audio) | `audio_pkt_dlkm.ko`, `spf_core_dlkm.ko`, `gpr_dlkm.ko`, `wcd_usbss_i2c.ko`, `monaco_snd` | None in `pixel-watch3/` | `NOT_IMPLEMENTED` | Stage H6; native offline audio player planned in M7 |
| NFC / UWB | NXP `sn220@28` (NFC), NXP `sr1xx` (`srxxx@0`, UWB) | None | `NOT_IMPLEMENTED` | Disabled by default per Section 11 |
