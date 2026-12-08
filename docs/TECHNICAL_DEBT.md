# SpellboundOS Technical Debt & Defect Register

All items below were verified directly in source files on 2026-12-08 (commit `e92943f`).

## 1. Critical / High Priority (Fix Before Physical Hardware Bring-Up Beyond Trial Boot)

1. **PID 1 Boot Initialization Ordering Bug (`pixel-watch3/main.go:228-229`)**
   - `runInit()` calls `newOSRuntime(ctx, kmsgPath)` *before* `bootstrapPID1(rt.logs)` mounts `/dev` (`devtmpfs`), `/sys` (`sysfs`), `/run`, and creates `/var/lib/spellbound`.
   - Impact: On real hardware, `newDisplayManager`, `newPowerManager`, `newHapticsManager`, `newSensorManager`, `newThermalManager`, and `newWatchdogManager` probe empty `/dev` and `/sys` directories and fall back to memory/software modes.
   - Note: Does **not** affect `runBootTrial()` (first physical RAM boot), because `runInit()` mounts `/proc`, `/sys`, and `runBootTrial()` mounts `devtmpfs` before `newOSRuntime()` is ever reached.
   - Fix: Mount essential filesystems and create runtime directories *before* constructing `osRuntime`.

2. **Protocol Feature Bit 2 Collision (`android/.../Protocol.java:46` vs `pixel-watch3/sensors.go:26`)**
   - Android defines bit 2 (`0x04`) as `FEATURE_GNSS`; Go watch userspace defines bit 2 (`0x04`) as `sensorFeatureAutoBright`.
   - Fix: Align bit assignments across `Protocol.java`, `watch_device.go`, `sensors.go`, and `companion/protocol.py` (assign a distinct bit for auto-brightness).

3. **Network-Isolation Violation in Default Production Build (`main.go`, `clock.go`, `nostr_sync.go`, `net.go`, `outbox.go`, `nip46.go`)**
   - `nostr-sync` and `net-mgr` autostart unconditionally (`main.go:312-325`); `clock-net-sync` auto-dials hardcoded `pool.ntp.org:123` (`clock.go:21`) and flushes `outbox` on `network/online` (`main.go:158-176`).
   - Fix: Introduce build profiles (`production` default-deny with zero external dialers; `devnet` build tag isolating direct Nostr/SNTP/Wi-Fi research code) + automated no-outbound-socket tests.

4. **`evdevFFBackend.Vibrate` Cancels Effect Immediately (`pixel-watch3/haptics.go:183-212`)**
   - Uploads force-feedback effect (`EVIOCSFF`), writes play event, then immediately runs `defer eviocRmFF` and `defer f.Close()`, stopping vibration before playback completes.
   - Fix: Retain effect duration wait (asynchronously) or persistent FF fd before removing effect.

5. **Synchronous Haptics Blocking EventBus (`pixel-watch3/haptics.go:285-336`, `bus.go:134-136`)**
   - `HandleBusEvent` calls `Play()` synchronously inside `EventBus.Publish()`, blocking publishers for up to ~400ms via `time.Sleep`.
   - Fix: Dispatch haptic playback onto a bounded single-worker goroutine with drop-oldest/coalescing semantics.

6. **Unverified NIP-57 Zap Amounts (`pixel-watch3/notifications.go:167-187`)**
   - `zapAmountSats` trusts `description` tag `amount` without parsing/matching the `bolt11` invoice or validating the zap receipt signer (`pubkey`) against the recipient's LNURL zapper key.
   - Fix: Implement full NIP-57 verification on the companion observer and tag unverified parsed notifications explicitly (`verification_status`).

## 2. Medium Priority (Reliability, Security & Correctness)

7. **Outbox Lost-Update & Double-Send Race (`pixel-watch3/outbox.go:223-290`)**
   - `Flush()` releases the mutex during network calls and blindly overwrites `o.entries = kept`, dropping concurrent `Enqueue()` calls and risking duplicate publish on concurrent `Flush()`.

8. **Non-Deterministic EventBus Hook Ordering (`pixel-watch3/bus.go:118-121`)**
   - `EventBus.hooks` uses a Go `map`, causing `ui-shell-router` and `notification-router` to execute in random order. Use an ordered slice.

9. **Protocol Forward Secrecy Gap (`watch_link.go`, `SecureLink.java`, `companion/secure_link.py`)**
   - `SpellboundFit-v1-session` derives session keys solely from a static 32-byte PSK + cleartext nonces (no ephemeral X25519 DH). Plan versioned `v2` protocol upgrade with authenticated ephemeral key exchange.

10. **DRM `unsafe.Pointer` Lifetime Hazard (`pixel-watch3/display_drm.go:188-196, 217-223, 320-326`)**
    - Converts slice/local pointers to `uint64` fields in ioctl structs without `runtime.KeepAlive(...)`.

11. **Missing Font Glyphs `'J'` and `'Q'` (`pixel-watch3/display.go:159-200`)**
    - Watch bitmap font omits `'J'` and `'Q'`, rendering blank spaces; also diverges from `kernel/fb.c` / `fx/font5x7.js` (which have complete 0x20..0x7E ASCII).

12. **`TIME_SYNC` Bypasses `ClockManager` & Ignores Timezone (`pixel-watch3/watch_device.go:67-72, 143-148`)**
    - Calls `syscall.Settimeofday` directly, skipping `/dev/rtc0` sync and timezone offset handling.

13. **Watch Credential Storage & Memory Budget**
    - `nip46.json` and `wifi.json` store secrets in plaintext `0600` JSON (only `pairing_vault.go` encrypts).
    - `pairing_vault.go:29` uses scrypt `N=131072` (128 MiB RAM during unlock), which is heavy for a wearable RAM budget; consider tuning or Argon2id/scrypt parameters appropriate for watch RAM.

14. **BLE Companion Service & Android Lifecycle Gaps**
    - `bluez.go` is not registered as a supervised service and `build_initramfs.py` does not package `dbus-daemon`/`bluetoothd`.
    - `android/SpellboundFit` owns `BleWatchClient` inside `MainActivity` instead of a foreground `Service`, causing background disconnects.

15. **Non-Interactive QEMU Smoke Hang in `Makefile:82`**
    - `make pixel-watch3-first-boot-smoke` runs `qemu-system-aarch64 -nographic` without `-monitor none < /dev/null`, causing QEMU to stall on stdin in non-TTY subshells/CI.

16. **Minor Issues**
    - `storage.go:391` allows non-loopback `ws://` via `config set relay`.
    - `clock.go:153-168` does not validate SNTP Originate Timestamp.
    - `nostr_sync.go` ignores `RelayPool` (`cfg.RelayURLs`) and `relay_pool.go` computes `BackoffUntil` without checking it before dialing.
    - `input.go:428,454-457` lacks evdev hotplug watching and can leak goroutines on device disconnect.
    - `companion/protocol.py` lacks `0x60`/`0x61`/`0x62` device status frames.
    - `build/pixel-watch3/first-boot/artifacts.sha256` is stale (records 18:29 hashes before the 23:22 rebuild of `trial-boot*.img`).

## 3. Documentation Discrepancies Found

- `android/SpellboundFit/README.md:45-46` claims Linux UI notification/nav rendering is not wired yet (actually wired via `watch_bridge.go` + `ui_shell.go`).
- `pixel-watch3/README.md:79-80` lists 4 services instead of the 10 registered in `main.go:283-368`.
- `pixel-watch3/haptics.go:237` comment says `"non-blocking playback"` while executing synchronously.
- `pixel-watch3/README.md:36` cites `0525:a4a7` (`g_serial` in trial kernel) whereas `usb_gadget.go:19-20` uses `1d6b:0104` (ConfigFS composite).
