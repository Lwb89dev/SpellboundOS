# SpellboundOS Repository Audit

Audit date: 2026-12-08  
Branch: `pixel-watch3-bringup` (branched cleanly from `main`)  
Base commit: `e92943f` (`Document Pixel Watch 3 OS infrastructure and Day-1 safety pass in PROGRESS and README`)  
Upstream remote: `https://github.com/Lwb89dev/SpellboundOS.git`  
License: MIT (`LICENSE`, Copyright (c) 2026 Lwb89dev). All Go dependencies in `pixel-watch3/go.mod` verified permissive (Unlicense, ISC, MIT, BSD-2-Clause, BSD-3-Clause, Apache-2.0); zero GPL/LGPL/AGPL dependencies in userspace; zero Google Play Services / Firebase / `INTERNET` permission in `android/SpellboundFit/`.

## 1. Git & Workspace State

- **Working tree at audit start:** Clean (`## main...origin/main`), zero stashes, zero uncommitted local changes not upstream.
- **Dedicated bring-up branch created:** `pixel-watch3-bringup` at `e92943f` (non-destructive).
- **Local ignored directories present:** `build/` (contains `pixel-watch3/`, `qemu-virt/`, `android/`, `fx/`, `host/`, `sim-screenshots/`), `firmware/` (legacy Bip 6 OTA archive), `HANDOFF_CLAUDE.md`.
- **Host workstation & toolchain versions verified:**
  - OS: Linux `7.3.6-11-omarchy` (x86_64)
  - Go: `1.27.5` (installed via `mise` at `go@1.27.5`; note no default global `go` shim set)
  - Python: `3.14.10`
  - Clang: `23.1.5` (host), Android NDK/Kleaf LLVM `19.0.1` used to build existing trial kernels
  - Node.js: `v26.13.1`
  - ADB / Fastboot: `37.0.1-15733141` (`/home/antona89/Android/Sdk/platform-tools/`)
  - QEMU ARM64: `11.1.2` (bundled under `build/pixel-watch3/qemu-root/usr/bin/qemu-system-aarch64`)
  - `mkbootimg` / `unpack_bootimg`: AOSP Python scripts under `build/pixel-watch3/mkbootimg/`
  - udev rules: `/usr/lib/udev/rules.d/51-android.rules` present (covers Google VID `18d1`).

## 2. Verification Results (Executed 2026-12-08)

| Suite | Command | Result |
|---|---|---|
| Go unit tests + race detector + vet | `cd pixel-watch3 && mise x go@1.27.5 -- go test -race -mod=readonly ./... && go vet -mod=readonly ./...` | **PASS** (0 data races, 14.1s) |
| Pixel Watch 3 Python tools | `python3 -m unittest pixel-watch3/test_python_tools.py -v` | **PASS** (3/3) |
| Full Python + Android APK + C interop suite | `python3 -m unittest discover -s tests` | **PASS** (2,462/2,462 in 290.5s) |
| SpellboundFx engine + font parity | `make fx-test` | **PASS** (36/36 + `font5x7.js` matches `kernel/fb.c`) |
| RV32 C host tests (ASan + UBSan) | `make test-host` | **PASS** (14/14 binaries) |
| Day-1 preflight | `python3 pixel-watch3/preflight.py` | **PASS** (`Overall ready: YES`, all 4 stock SHA-256s valid) |
| ARM64 QEMU full 10-service OS smoke | `python3 pixel-watch3/qemu_os_smoke.py ...` | **PASS** (PID 1, 10 services, power, display, config, bus, input, demo, poweroff) |
| ARM64 QEMU 6.12 trial boot smoke | `qemu-system-aarch64 ... -kernel .../kernel-common/.../Image` | **PASS** (`SPELLBOUND_PID1_READY / timed reboot in 45s`, `SPELLBOUND_REBOOT`, `Restarting system` at 46.6s) |
| ARM64 QEMU 5.15 MSM trial boot smoke | `qemu-system-aarch64 ... -kernel .../kernel/.../Image` | **PASS** (`SPELLBOUND_PID1_READY / timed reboot in 45s`, `SPELLBOUND_REBOOT`, `Restarting system` at 46.7s) |

## 3. Component Audit Matrix

States follow the strict vocabulary: `IMPLEMENTED`, `UNIT_TESTED`, `QEMU_TESTED`, `HARDWARE_TESTED`, `PARTIAL`, `BLOCKED`, `NOT_IMPLEMENTED`. No component has reached `HARDWARE_TESTED` yet because the physical Pixel Watch 3 has not enumerated on USB/ADB.

### 3.1 `pixel-watch3/` ARM64 Linux Userspace (15,538 LOC across Go & Python)

| Component | Files | State | Notes from Source Audit |
|---|---|---|---|
| Custom PID 1 & Bootstrap | `main.go`, `init_sys.go`, `build_initramfs.py` | `QEMU_TESTED` | Mounts `/proc`, `/sys`, `/dev`, `/dev/pts`, `/run`, `/tmp`, optional `pstore`/`configfs`; brings up `lo`; SIGCHLD zombie reaper. **Bug found:** `main.go:228-229` calls `newOSRuntime()` *before* `bootstrapPID1()` mounts `/dev` and `/sys`. |
| First-boot RAM trial path | `first_boot.go`, `main.go:212-226` | `QEMU_TESTED` | Sealed path (`spellbound.trial=45`), writes `SPELLBOUND_PID1_READY` to stdout, `/dev/kmsg`, `/dev/ttyGS0`, reboots cleanly without falling through to full init. Missing Go unit tests. |
| Service Supervisor | `supervisor.go`, `supervisor_test.go` | `QEMU_TESTED` | Goroutine + `exec.CommandContext` supervisor with backoff and reverse-order shutdown; manages 10 autostart services. |
| Unix IPC & Event Bus | `bus.go`, `bus_test.go` | `QEMU_TESTED` | 64-event ring, non-blocking subscribers, `/run/spellbound/bus.sock` (`0600`) NDJSON server. Hook map iteration order is non-deterministic. |
| Atomic Storage | `storage.go`, `storage_test.go` | `QEMU_TESTED` | Temp+fsync+rename JSON store under `/var/lib/spellbound` with `/run/spellbound/state` fallback. |
| Power & Suspend Manager | `power.go`, `power_test.go` | `QEMU_TESTED` | `active→dim→screen-off→suspended`, TTL wake locks, sysfs battery/backlight/suspend; `auto_suspend` defaults `false` and blocks when battery sysfs is absent. |
| Thermal Guard | `thermal.go`, `thermal_test.go` | `QEMU_TESTED` | Polls `/sys/class/thermal/thermal_zone*`, caps OLED brightness at skin ≥43/48°C and SoC ≥70/85°C. |
| Hardware Watchdog & Boot Health | `watchdog.go`, `watchdog_test.go` | `QEMU_TESTED` | `/dev/watchdog0` opt-in via `spellbound.watchdog=1`, `boot-state.json` safe-mode after 3 unhealthy boots, `/sys/fs/pstore` archiver. |
| Framebuffer Display | `display.go`, `display_test.go` | `QEMU_TESTED` | `/dev/fb0` (RGB565/XRGB8888) + 408×408 memory fallback, PPM export. **Bug found:** 5×7 font missing `'J'` and `'Q'`. |
| DRM/KMS Display Backend | `display_drm.go`, `clock_drm_test.go` | `PARTIAL` | Pure-Go dumb-buffer KMS + `DIRTYFB` ioctls; only ABI struct sizes unit-tested; untested on QEMU virtio-gpu or PW3 hardware; missing `runtime.KeepAlive` on ioctl pointer fields. |
| Circular Watch UI Shell | `ui_shell.go`, `ui_shell_test.go` | `QEMU_TESTED` | 4 screens (`home`, `alerts`, `road`, `settings`), Nostr/call overlays, crown/swipe/tap handling. Does not yet render native SpellboundFx animations. |
| Input (`evdev`) Router | `input.go`, `input_test.go` | `QEMU_TESTED` | Decodes 64-bit `input_event` (touch/MT, hi-res crown, buttons); tested via `input inject` in QEMU; no hotplug watcher. |
| Haptics Manager | `haptics.go`, `haptics_test.go` | `PARTIAL` | QTI sysfs vibrator + software fallback tested; **bugs found:** `evdevFFBackend` immediately destroys effect via `defer`; `HandleBusEvent` blocks EventBus with synchronous `time.Sleep`. |
| Linux IIO Sensors | `sensors.go`, `sensors_test.go` | `QEMU_TESTED` | Polls `/sys/bus/iio/devices`; **bug found:** feature bit 2 (`sensorFeatureAutoBright`) collides with Android `FEATURE_GNSS`. Unverified whether PW3 exposes native IIO vs ADSP/QMI sensor hub. |
| Clock (RTC + SNTP) | `clock.go`, `clock_drm_test.go` | `QEMU_TESTED` | `/dev/rtc0` ioctls + RFC 4330 SNTP. **Privacy conflict:** auto-dials hardcoded `pool.ntp.org:123` on `network/online`; must be isolated from production profile. |
| USB Gadget ConfigFS | `usb_gadget.go`, `usb_gadget_test.go` | `QEMU_TESTED` | ConfigFS `acm`/`ecm`/`composite` (`1d6b:0104`). Not auto-invoked at boot; `ecm` must be disabled in production profile. |
| BLE Companion Link & Bridge | `watch_link.go`, `watch_device.go`, `watch_bridge.go`, `bluez.go`, `pairing_vault.go`, `pairing_protocol.go`, `ble_gatt_hci.go` | `UNIT_TESTED` | Link v3 (P-256 ECDH + PSK, HKDF-SHA-256, AES-256-GCM) with v1/v2 kept for old peers; pairing by comparing a six-digit number (`docs/PAIRING.md`, also run Java phone ↔ Go watch and through the HCI/GATT server in tests, not yet over the air on every unit); BlueZ D-Bus GATT peripheral, scrypt+AES-256-GCM vault. `dbus-daemon`/`bluetoothd` not yet in initramfs; `companion serve` not supervised; `TIME_SYNC` ignores TZ & bypasses `ClockManager`. |
| Direct Watch Networking (Nostr/NIP-46/Wi-Fi/Outbox) | `relay.go`, `relay_pool.go`, `nostr_sync.go`, `nip46.go`, `outbox.go`, `net.go`, `notifications.go`, `road.go` | `QEMU_TESTED` | Implemented and tested, **but violates Section 11 companion-only production policy** as currently wired (`nostr-sync` and `net-mgr` autostart; `outbox.Flush` auto-fires on `network/online`). Must be isolated behind dev build flags. |
| Read-only Hardware Diagnostics | `diag.go`, `diag_test.go` | `QEMU_TESTED` | Read-only `/proc`, `/sys`, `/dev`, DT board classification, partition symlink inventory. |
| Host Tooling | `preflight.py`, `probe.py`, `watchctl.py`, `qemu_os_smoke.py` | `UNIT_TESTED` | `preflight.py` & `watchctl.py` unit-tested; `probe.py` implemented (awaiting live watch). |

### 3.2 Other Repository Subsystems

| Subsystem | Path | State | Notes |
|---|---|---|---|
| Android Companion (`dev.spellboundfit`) | `android/SpellboundFit/` | `UNIT_TESTED` | Offline APK build (`build_apk.py`), zero Play Services, zero `INTERNET` permission, Keystore AES-256-GCM pairing, `NotificationListenerService`, Roadstr/Nostr classifiers, sandboxed `fx/` WebView. Missing foreground service for BLE persistence, universal per-app notification policy UI, MediaSession controller, watch-face editor, RUNSTR/Roadstr Lite sync. |
| SpellboundFx Reference Engine | `fx/` | `UNIT_TESTED` | Pure deterministic JS simulation + float-buffer renderer + 5×7 font synced with `kernel/fb.c`. Native Go/ARM64 watch port is `NOT_IMPLEMENTED`. |
| Desktop Companion & C Simulator | `companion/` | `UNIT_TESTED` | Protocol v1 (`0x60`/`0x61`/`0x62` missing), pure-Python ChaCha20-Poly1305, `ctypes` host harness for C watch stack. |
| Experimental RV32 Kernel | `kernel/` | `QEMU_TESTED` | Preserved separately (~10,435 LOC freestanding C11/RV32); 14 host sanitizer tests pass; separate research track. |
| Bip 6 Reverse Engineering Archive | `analysis/`, `analysis_scripts/` | `IMPLEMENTED` | Preserved historical investigation (paused pending chipset unlock). |

## 4. Upstream Investigation Summary (Section 3)

| Upstream Project | License / Notes | Supported Variants | Key Findings & Reusability for SpellboundOS |
|---|---|---|---|
| `WOA-Project/PixelWatch-Guides` & `mu_seluna_platforms` (`v0`) | Open-source EDK2/Mu UEFI | Documented/tested on `luna` (45mm LTE); build published for `selene` (41mm LTE). Local copies verified: `luna-uefi.img` (SHA-256 `679b36d7...`), `selene-uefi.img` (SHA-256 `86ff9283...`). | Confirms `fastboot boot` RAM execution works on unlocked PW3 bootloader via official 4-pin charging cradle. Uses Android v4 header with `ramdisk_size=0` and **4096-byte GKI `boot_signature` field**. Optional transport control test only if variant is `luna`/`selene`. Does not modify persistent partitions when run via `fastboot boot`. |
| `valentinbreiz/GlieseOS` | Open-source (.NET/CosmosOS) | `selene` / `luna` via `mu_seluna_platforms` UEFI + Limine (`BOOTAA64.EFI`) | Proves UEFI framebuffer display initialization on PW3 without Linux vendor display drivers. **Deployment strategy rejected:** GlieseOS writes to an inactive modem partition — strictly prohibited for SpellboundOS. |
| `AsteroidOS` (`Seluna/solios`, `Porting_Guide`, `Useful_Commands`) | Open-source (GPL/LGPL/MIT) | Documents `seluna` (`selene`/`luna`) and `solios` (`helios`/`sol`) on SW5100 (`monaco`) | Confirms manual Fastboot entry gesture (power-on/reboot → touch upper-left + lower-right corners at Google G logo), `fastboot flashing get_unlock_ability` / `flashing unlock` workflow, and open-source Linux porting patterns. |
| Google Android Common Kernel (`6.12.69`, commit `8348ff4d333b`) | GPL-2.0 (kernel only; never relicensed) | Matches stock `CP3A.260905.002` `boot.img` exact commit (`6.12.69-android16-6-g8348ff4d333b-ab15646682-4k`) | Highest boot-chain compatibility with Android 17 / `CP3A.260905.002` bootloader & DTB, **but** lacks built-in Monaco vendor USB modules (`dwc3-msm.ko`, `phy-msm-snps-hs.ko`, `eud.ko`, `google-extcon-shim.ko` live in `vendor_kernel_boot` in stock). |
| Google MSM Kernel (`5.15.164`, tag `android-wear-15.0.0_r0.12`, commit `3033cf168e7e`) | GPL-2.0 (kernel only) | Snapdragon W5 / SW5100 (`monaco` / `seluna` board tree) | Includes built-in `ARCH_MONACO`, `USB_DWC3_MSM`, `MSM_HSUSB_PHY`, `QCOM_EUD`, `QPNP_SMBLITE`, enabling `USB_G_SERIAL` (`/dev/ttyGS0`) diagnostics in RAM boot without external vendor modules — but DTB/boot ABI compatibility with a 6.12 stock bootloader must be checked against the watch's actual stock kernel release. |
| Google Official Watch Images (`CP3A.260905.002`) | Proprietary firmware/stock OS (excluded from Git) | `seluna` (`luna`/`selene`) & `solios` (`helios`/`sol`), bootloader `seluna-6.08-15857178` | All 4 archives locally present and SHA-256 verified. **Must match actual watch build/version before relying on them for restore (no blind downgrade).** |
