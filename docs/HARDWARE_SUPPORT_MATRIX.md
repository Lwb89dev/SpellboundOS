# Pixel Watch 3 Hardware Support Matrix

Target platform: Qualcomm Snapdragon W5 Gen 1 (SW5100 / `monaco`).  
Physical variants: `helios` (41mm Wi-Fi, `solios`), `sol` (45mm Wi-Fi, `solios`), `selene` (41mm LTE, `seluna`), `luna` (45mm LTE, `seluna`).

Evidence sources inspected:
- Live read-only ADB & Fastboot inventory on physical **`sol`** (`solios`, `CP2A.260603.001.S1`, kernel `6.6.118`, bootloader `seluna-5.28-15165501`) collected 2026-12-08.
- Stock `CP3A.260905.002` `vendor_kernel_boot.img` (126 `.ko` modules + DTB) and `dtbo.img`.
- Existing SpellboundOS `pixel-watch3/` Go userspace and QEMU verification.
- Physical SpellboundOS RAM boot: **VERIFIED (Milestone M1 complete on 2026-12-08)** — Linux `6.6.118` + PID 1 (`/spellbound_init`) + 45/45 stock Monaco/PM5100/USB modules + `4e00000.dwc3` CDC-ACM serial (`0525:a4a7`) + clean 45s reboot to stock Wear OS.

| Subsystem | Observed Stock PW3 Hardware / Driver (`CP3A.260905.002`) | SpellboundOS Userspace Support | Current Status | Notes / Blockers |
|---|---|---|---|---|
| SoC / CPU / Timers | SW5100 (`monaco`), 4x Cortex-A53, `gcc-monaco.ko`, `qcom-cpufreq-hw.ko` | Linux ARM64 4 KiB pages, PID 1 (`/spellbound_init`) | **`HARDWARE_TESTED`** | Verified on `Google Sol DVT 1.0` (`6.6.118`, RAM boot, ~2.2s to PID 1 + USB serial) |
| USB Device (Diagnostics) | `dwc3-msm.ko`, `phy-msm-snps-hs.ko`, `eud.ko`, `google,extcon-usb-shim` | `first_boot.go` (`/dev/ttyGS0`), `extcon-google-shim.c`, `usb_gadget.go` | **`HARDWARE_TESTED`** | Verified `4e00000.dwc3` + `0525:a4a7` `/dev/ttyACM0` streaming 44× `SPELLBOUND_PID1_READY` (45/45 modules loaded) |
| eMMC Storage (Read-only) | `sdhci-msm.ko`, `cqhci.ko`, `qcom_ice.ko` | `diag.go` partition discovery | `QEMU_TESTED` | Read-only enumeration first (Stage H1) |
| PMIC / Battery / Charger | `qcom,pm5100@0`, `spmi-pmic-arb.ko`, `qpnp-smblite-main.ko`, `qti-qbg-main.ko`, `google-battery.ko`, `google-bms.ko`, `google-charger.ko`, `sw5100_bms.ko` | `power.go` (`/sys/class/power_supply`) | `QEMU_TESTED` | Auto-suspend safely disabled until physical battery/charger sysfs validated |
| RTC | `rtc-pm8xxx.ko` | `clock.go` (`/dev/rtc0`) | `UNIT_TESTED` | Needs physical `/dev/rtc0` validation |
| Thermal Zones | `qcom-spmi-adc5-gen3.ko`, SoC & skin thermal zones | `thermal.go` (`/sys/class/thermal`) | `QEMU_TESTED` | Thresholds need calibration against real PW3 zone names |
| Hardware Watchdog & pstore | `qcom_soc_wdt.ko`, `qcom_wdt_core.ko`, `qcom-reboot-reason.ko`, `pstore` | `watchdog.go` (opt-in via `spellbound.watchdog=1`) | `QEMU_TESTED` | Keep disabled during first physical boot |
| OLED Display (MIPI-DSI) | `msm_drm.ko`, `dispcc-monaco.ko`, `mcu_display.ko`, `rm69090_amoled_178` | `display_drm.go` (DRM dumb-buffer + `DIRTYFB`), `display.go` (`/dev/fb0` + memory fallback) | `PARTIAL` | PW3 hybrid MCU display (`mcu_display.ko`/`mcu_transport.ko`) requires careful investigation in Stage H3 |
| GPU (Adreno 702) | `msm_kgsl.ko`, `gpucc-monaco.ko` | CPU rendering currently (no GPU dependency) | `NOT_IMPLEMENTED` | Software/dumb-buffer rendering preferred initially for simplicity |
| Touchscreen | Novatek `touch_nt383x0.ko`, `wear_touch_interface.ko` (`novatek_ts_fw_*.bin`) | `input.go` (`evdev` MT touch decoder) | `QEMU_TESTED` | Requires Novatek touch firmware blob from vendor |
| Crown & Side Buttons | `pm8941-pwrkey.ko`, `qcom-pon.ko`, rotary crown driver (TBD via ADB `dumpsys input`) | `input.go` (`REL_WHEEL`/`REL_WHEEL_HI_RES`, `KEY_*`) | `QEMU_TESTED` | Exact keycodes & rotary axis to be confirmed via `adb shell dumpsys input` |
| Haptics / Vibrator | QTI/vibrator hardware (exact IC TBD via ADB/sysfs) | `haptics.go` (sysfs vibrator, `evdev` FF, software) | `PARTIAL` | `evdev` FF backend has immediate-remove bug; needs fix before hardware testing |
| Bluetooth / BLE | Qualcomm radio + firmware (exact transport TBD via ADB) | `bluez.go` (BlueZ D-Bus GATT) | `UNIT_TESTED` | Requires `dbus-daemon`, `bluetoothd`, HCI transport & radio firmware in userspace |
| Wi-Fi | Qualcomm WLAN (production policy: disabled by default) | `net.go` (`wpa_supplicant` client) | `QEMU_TESTED` | Isolate behind dev-only build flag for production |
| Cellular / LTE Modem | `g5100` (`seluna` variants only; production policy: disabled) | None | `NOT_IMPLEMENTED` | Disabled in production; never repurpose modem partition |
| Fitness Sensors (IMU/PPG/Baro/Mag/Temp/SpO2/ECG) | Co-processor / ADSP / MCU (`qcom_q6v5_pas.ko`, `mcu_transport.ko`, `qcom_glink.ko`, `qmi_helpers.ko`) | `sensors.go` (assumes Linux IIO `/sys/bus/iio/devices`) | `PARTIAL` | **Critical risk:** PW3 sensors likely live behind ADSP/MCU sensor hub (QMI/RPMsg/MCU transport), not plain IIO; verify via ADB `dumpsys sensorservice` |
| GNSS | Qualcomm GNSS / ADSP / MCU (TBD via ADB) | None in `pixel-watch3/` | `NOT_IMPLEMENTED` | Stage H6; requires firmware/QMI investigation |
| Audio (Speaker / BT Audio) | `audio_pkt_dlkm.ko`, `spf_core_dlkm.ko`, `gpr_dlkm.ko`, `wcd_usbss_i2c.ko`, `monaco_snd` | None in `pixel-watch3/` | `NOT_IMPLEMENTED` | Stage H6; native offline audio player planned in M7 |
| NFC / UWB | NXP `sn220@28` (NFC), NXP `sr1xx` (`srxxx@0`, UWB) | None | `NOT_IMPLEMENTED` | Disabled by default per Section 11 |
