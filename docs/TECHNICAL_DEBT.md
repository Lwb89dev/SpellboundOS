# SpellboundOS Technical Debt & Defect Register

All items below were verified directly in source files on 2026-12-08 (commit `e92943f`).

## 1. Critical / High Priority (Fix Before Physical Hardware Bring-Up Beyond Trial Boot)

1. ~~**PID 1 Boot Initialization Ordering Bug (`pixel-watch3/main.go:228-229`)**~~ — **FIXED (M2, `b00a421`)**: `bootstrapPID1` now runs before `newOSRuntimeWithLogs`.

2. ~~**Protocol Feature Bit 2 Collision (`android/.../Protocol.java:46` vs `pixel-watch3/sensors.go:26`)**~~ — **FIXED (M3)**: `sensorFeatureGNSS = 1<<2` matches `Protocol.FEATURE_GNSS = 4`; `sensorFeatureAutoBright = 1<<3` matches `Protocol.FEATURE_AUTO_BRIGHTNESS = 8`.

3. ~~**Network-Isolation Violation in Default Production Build (`main.go`, `clock.go`, `nostr_sync.go`, `net.go`, `outbox.go`, `nip46.go`)**~~ — **FIXED (M3)**: `production-offline` (`!devnet`) compile-time default-deny `PrivacyPolicy` blocks all watch-originated SNTP, Wi-Fi, Nostr relay, and outbox network attempts; `-tags devnet` + `SPELLBOUND_DEVNET=1` required for diagnostic networking.

4. ~~**`evdevFFBackend.Vibrate` Cancels Effect Immediately (`pixel-watch3/haptics.go:183-212`)**~~ — **FIXED (M2, `b00a421`)**: sleeps `durationMS` before removing effect.

5. ~~**Synchronous Haptics Blocking EventBus (`pixel-watch3/haptics.go:285-336`, `bus.go:134-136`)**~~ — **FIXED (M2, `b00a421`)**: dispatched onto a bounded async goroutine channel.

6. ~~**Unverified NIP-57 Zap Amounts (`pixel-watch3/notifications.go:167-187`)**~~ — **FIXED (M5)**: added strict BOLT #11 amount decoder (`parseBolt11AmountMsat`), NIP-57 zap receipt verification (`verifyZapReceipt` validating event ID/Schnorr signature, BOLT11 vs `description` kind `9734` amount & recipient match, and optional LNURL zapper key), integer `amount_msat`, and explicit `verification_status` (`verified_protocol`, `trusted_client`, `parsed_notification`, `unverified`, `unknown`) across both watch and Android companion.

## 2. Medium Priority (Reliability, Security & Correctness)

7. ~~**Outbox Lost-Update & Double-Send Race (`pixel-watch3/outbox.go:223-290`)**~~ — **FIXED (M3)**: guarded with `flushing` flag (`ErrOutboxFlushInProgress`) and ID-based merge preserving concurrently enqueued entries.

8. ~~**Non-Deterministic EventBus Hook Ordering (`pixel-watch3/bus.go:118-121`)**~~ — **FIXED (M2, `b00a421`)**: ordered via `hookOrder []string`.

9. ~~**Protocol Forward Secrecy Gap (`watch_link.go`, `SecureLink.java`, `companion/secure_link.py`)**~~ — **FIXED (M4)**: added Protocol `v2` (`0x11`/`0x12`) authenticated ephemeral X25519 DH + PSK handshake (`X25519.java` ↔ Go `crypto/ecdh.X25519()`), verified live in `TestAndroidWatchProtocolV2X25519AndChunks` alongside chunked transfer framing (`0x70`/`0x71`). Legacy `v1` retained for RV32 UART compatibility.

10. ~~**DRM `unsafe.Pointer` Lifetime Hazard (`pixel-watch3/display_drm.go`)**~~ — **FIXED (M2, `b00a421`)**: guarded with `runtime.KeepAlive(...)` and aligned 32-bit stores (`writeAligned32`).

11. ~~**Missing Font Glyphs `'J'` and `'Q'` (`pixel-watch3/display.go`)**~~ — **FIXED (M2, `b00a421`)**.

12. ~~**`TIME_SYNC` Bypasses `ClockManager` & Ignores Timezone (`pixel-watch3/watch_device.go`)**~~ — **FIXED (M3)**: routes `uint64 unixSec` + `int16 tzOffsetMin` through `ClockManager.ApplyCompanionTime`.

13. **Watch Credential Storage & Memory Budget**
    - `nip46.json` and `wifi.json` store secrets in plaintext `0600` JSON (only `pairing_vault.go` encrypts).
    - `pairing_vault.go:29` uses scrypt `N=131072` (128 MiB RAM during unlock), which is heavy for a wearable RAM budget; consider tuning or Argon2id/scrypt parameters appropriate for watch RAM.

14. **BLE Companion Service & Android Lifecycle Gaps**
    - **Android Foreground Service FIXED (M4):** `CompanionForegroundService` (`connectedDevice`) now owns `BleWatchClient` with exponential backoff reconnect, auto `TIME_SYNC`, and per-app `NotificationFilterStore`.
    - **Watch-side remaining (Stage H4):** Pixel Watch 3 uses Broadcom BT (`goog,nitrous` + QUPv3 SE5 UART + `.hcd` firmware in `/vendor/firmware`); packaging/bringing up watch BLE HCI + GATT peripheral (`bluez` or direct Go HCI/ATT GATT) on physical hardware is the next Stage H4 step.

15. ~~**Non-Interactive QEMU Smoke Hang in `Makefile:82`**~~ — **FIXED (M3)**: added `-monitor none < /dev/null` to `pixel-watch3-first-boot-smoke`.

16. **Minor Issues**
    - `storage.go:391` allows non-loopback `ws://` via `config set relay`.
    - `clock.go:153-168` does not validate SNTP Originate Timestamp.
    - `nostr_sync.go` ignores `RelayPool` (`cfg.RelayURLs`) and `relay_pool.go` computes `BackoffUntil` without checking it before dialing.
    - `input.go:428,454-457` lacks evdev hotplug watching and can leak goroutines on device disconnect.
    - `companion/protocol.py` lacks `0x60`/`0x61`/`0x62` device status frames.
    - `companion/` (Python) speaks only link v1 and has no BLE client or pairing; the pairing by number exists only in the watch and the Android app (2026-12-12).
    - Pairing by number: one phone at a time (a new pairing replaces the key); while the app pairs it stops its own service connection, but anything else that restarts that service in the same minutes would take the watch's single BLE connection (not seen, not guarded); the app's dialog has no test of its own beyond the Java protocol peer.
    - `build/pixel-watch3/first-boot/artifacts.sha256` is stale (records 18:29 hashes before the 23:22 rebuild of `trial-boot*.img`).

    - **Pairing key in plain text (2026-12-12):** `ble/psk`, the notification cache (`notifications.json`) and health data (the step total and, from v65, `fitness/history.bin`, the history the phone fetches) are plain files; only `nip46.json` and `wifi.json` are sealed (`secret_store.go`). The same `openSecret` / `writeSecretFile` could seal `ble/psk`, but it is read very early and by `companion pairing-key`, so it needs its own change and test.
    - **Sealing is device-bound, not user-bound (2026-12-12):** the key comes from hardware identifiers, so someone with the watch and an unlocked bootloader can derive it. A key tied to something the owner enters (the console passphrase, or a PIN on the glass) would close that, at the price of unlocking after every boot.
    - **Bluetooth address never rotates (2026-12-12):** the companion now finds the watch by UUID, so rotating `ble/addr` on a schedule would no longer break the link; it is not implemented, and the UUID and name remain advertised.
    - **Bootloader stays unlocked (2026-12-12):** see `BOOTLOADER_LOCK.md` (custom AVB key support on the watch is unknown).
    - **Sleep floor of about 16 mA (2026-12-14):** a night on a desk (asleep 99.2%) cost 16.3 mA on v65, three quarters of the drain (19.5 mA over a day; Wear OS is rated about 17.5 mA). `vlow` is 0 and the suspend snapshot of regulators and clocks shows nothing that explains it alone (eMMC, the hub's IO rail, the crown's optical sensor, `wifi_vdd` held by the SDIO host). `power bench` is the tool to split it between the hub's sensors and the rest; not run yet.
    - **Heart-rate windows mostly wasted (2026-12-14):** 57 of 61 windows of a day were rejected (arm motion without steps, a weak signal). Windows should start only after a still stretch, or stop early when the signal is hopeless; the estimator has no motion compensation. The interval is 15 min since v66.
    - **Percentage stand-in reads high (2026-12-14):** while `hvdcp_opti` is stale the shown percentage is a voltage estimate from a generic table, up to 27 points above the kernel's (76% at 3863 mV against 53%); it needs a table for this cell, or a rule that keeps the last kernel value and extrapolates.
    - **Five Go tests fail since v65 (2026-12-14):** `TestAndroidWatchControl`, `…ProtocolV2X25519AndChunks`, `…ProtocolV3FIPSP256AESGCM`, `…PairsByComparingNumbers`, `…PairingRejectsABrokenCommitment` compile the Java phone peer with plain `javac`, and `SpellboundFitSelfTest` now needs `health/HealthStore.java`, which imports the Android SDK. The harness needs `android.jar` on the class path (or the self-test's health part needs its own entry point).
    - **`power log` after the one-hour auto-sleep expiry:** the switch-back is logged as a `notice` in the ring log, not yet in the battery log; the day-test review should read both.

## 3. Documentation Discrepancies Found

- `android/SpellboundFit/README.md:45-46` claims Linux UI notification/nav rendering is not wired yet (actually wired via `watch_bridge.go` + `ui_shell.go`).
- `pixel-watch3/README.md:79-80` lists 4 services instead of the 10 registered in `main.go:283-368`.
- `pixel-watch3/haptics.go:237` comment says `"non-blocking playback"` while executing synchronously.
- `pixel-watch3/README.md:36` cites `0525:a4a7` (`g_serial` in trial kernel) whereas `usb_gadget.go:19-20` uses `1d6b:0104` (ConfigFS composite).
