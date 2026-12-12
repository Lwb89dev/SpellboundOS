# SpellboundOS Architecture

## 1. Architectural Direction

SpellboundOS is an independent, privacy-first, offline-capable wearable operating system built on Linux ARM64 for the Google Pixel Watch 3 (Qualcomm Snapdragon W5 Gen 1 / SW5100 / `monaco`).

- **No Wear OS / Android runtime / ART / Google Play Services** on the watch.
- **No watch-originated Internet traffic in production mode**: Wi-Fi, LTE, NFC, DNS, NTP/SNTP, direct Nostr WebSockets, and remote NIP-46 relay connections are disabled in the `production` profile.
- **Companion-first optional networking**: All networked features (notifications, Nostr relay observation/signing, map downloads, media/podcast transfers, optional RUNSTR import) run on the smartphone companion (`dev.spellboundfit`) under explicit user control and communicate with the watch exclusively over an authenticated encrypted BLE channel (or production USB companion transport for bulk transfers).
- **Separate research tracks preserved**:
  - `kernel/`: Experimental freestanding RV32 kernel targeting QEMU `virt`.
  - Future independent ARM64 kernel research remains decoupled from the production Linux ARM64 platform.

## 2. Layered System Architecture

```text
+-----------------------------------------------------------------------+
|  Native Watch Apps & Watch Faces (.spellface declarative format)      |
|  Clock | Alarms | Notifications | Media | Podcasts | Fitness | Roadstr|
+-----------------------------------------------------------------------+
|  Watch UI Compositor (ui_shell.go) + Native SpellboundFx Renderer     |
|  Circular OLED (408x408 / 456x456), AOD mode, burn-in mitigation      |
+-----------------------------------------------------------------------+
|  Core Supervised Services (Go ARM64 static binary, custom PID 1)      |
|  ipc-bus | power-mgr | thermal-mgr | input-mgr | ui-shell |           |
|  sensor-mgr | watchdog-mgr | companion-ble | storage | sys-health     |
+-----------------------------------------------------------------------+
|  Hardware Abstraction Layer (HAL) with Runtime Capability Detection   |
|  DRM/KMS & fbdev | evdev | haptics | power_supply | thermal |         |
|  IIO / QMI sensor hub | BlueZ HCI/GATT | GNSS | ALSA/BT audio         |
+-----------------------------------------------------------------------+
|  Linux ARM64 Kernel (4 KiB pages) + Stock Qualcomm Board Firmware     |
|  (xbl/abl/tz/hyp/rpm/adsp/modem preserved untouched on device)        |
+-----------------------------------------------------------------------+
```

## 3. Build Profiles

| Profile | Purpose | Networking | USB Gadget | Watchdog | Debug Shell |
|---|---|---|---|---|---|
| `diagnostic` | First physical RAM boot (`spellbound.trial=45`) | Disabled | `g_serial` (`/dev/ttyGS0`) | Disabled | Trial marker only |
| `development` | Subsystem bring-up on hardware | Optional (behind `devnet` build tag) | ConfigFS `acm`/`ecm` | Opt-in (`spellbound.watchdog=1`) | Interactive console + IPC |
| `qemu` | Automated host emulation (`virt`) | `-nic none` | N/A | Software fallback | Interactive console |
| `production` | Daily-driver privacy wearable | **Default-deny** (BLE companion only; zero Internet sockets) | Companion bulk transfer only (no shell, no raw block access) | Enabled after validation | Disabled |

## 4. Network Isolation & Privacy Data-Flow

### Current State vs. Target Production Policy

The current `pixel-watch3/` codebase includes direct watch-side networking (`clock.go` SNTP `pool.ntp.org:123`, `nostr_sync.go`, `relay.go`, `relay_pool.go`, `nip46.go`, `outbox.go`, `net.go` `wpa_supplicant`). In Milestone M3/M4 these modules will be isolated behind a `//go:build devnet` tag so production binaries cannot compile or execute external network dialers.

### Production Data-Flow Diagram

```text
[Watch Sensors / Local DB / Local Media / Offline Maps]
          |  (stays strictly local on watch by default)
          v
[Watch Companion Service (BlueZ GATT / USB Companion)]
          ^
          |  Authenticated Encrypted Channel (BLE / USB)
          |  (v1: HKDF-SHA256 + ChaCha20-Poly1305; v2 planned: + X25519 PFS)
          v
[SpellboundFit Android Companion (NO Play Services)]
   |--> Local Phone APIs (NotificationListener, MediaSession, SAF)
   |--> Local Interop (RUNSTR local import, Roadstr companion nav)
   +--> Optional User-Authorized Network (explicit opt-in only:
        Nostr observer/signer, offline map downloads)
```

- **Time synchronization (production):** Authenticated `TIME_SYNC` frames from companion + local `/dev/rtc0` hardware RTC; offline drift preserved when disconnected.
- **Keys & signing:** User `nsec` is never stored on the watch. Signing stays on the smartphone or user-authorized NIP-55/NIP-46 signer.

## 5. Companion Protocol Summary

- **Link versions:** the watch and the phone speak protocol `v3` (P-256 ECDH mixed with the pairing key, HKDF-SHA-256, AES-256-GCM, key-confirmation proofs; `watch_link.go`, `SecureLink.java`). `v2` (X25519, ChaCha20-Poly1305) and `v1` are still understood unless the watch runs `fipsOnly`. The pairing key is made by the watch and the phone together, see [PAIRING.md](PAIRING.md).
- **Wire protocol `v1` (the base the later versions build on):**
  - BLE GATT Service `8d53a401-52c0-4b71-9e2f-aee7cfde4800` with 2-byte LE record framing.
  - Handshake: `0x01 || phone_nonce[16]` → `0x02 || watch_nonce[16] || HMAC-SHA256(k_w2p, "WATCH-OK" || salt)` → encrypted `PING`/`PONG`.
  - AEAD: RFC 8439 ChaCha20-Poly1305 with directional HKDF-SHA-256 keys and strict monotonic 64-bit replay counters.
  - Frame format: `"SB" | ver=1 | type | seq u16 | len u16 (<=256) | payload | CRC32`.
- **`v2` protocol upgrade (M4, done; superseded by `v3`):**
  - Ephemeral X25519 key exchange bound to the authenticated pairing identity for forward secrecy.
  - Capability & version negotiation, chunked bulk transfer with resume/cancel/checksums, and structured channels (`DEVICE_STATUS`, `TIME_SYNC`, `DEVICE_CONFIG`, `NOTIFICATIONS`, `NOTIFICATION_ACTIONS`, `CALL_STATE`, `MEDIA_STATE`, `MEDIA_COMMAND`, `NOSTR_EVENT`, `NOSTR_ACTION`, `WORKOUT_SYNC`, `HEALTH_SYNC`, `NAVIGATION`, `MAP_TRANSFER`, `FILE_TRANSFER`, `WATCHFACE_TRANSFER`, `UPDATE_TRANSFER`).
