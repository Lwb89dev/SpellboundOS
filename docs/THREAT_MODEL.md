# SpellboundOS Threat Model & Security Audit (Milestone M12)

## 1. Security Boundaries & Hardware Honesty

- **Watch Production Profile (`!devnet`):** Default-deny network isolation — zero Wi-Fi/LTE/DNS/SNTP/WebSocket/HTTP sockets originate from the watch. All communication occurs exclusively over authenticated encrypted BLE (Protocol v2) or explicit USB companion transport.
- **Unlocked Bootloader Limitation (Explicit):** During RAM-boot and custom OS operation on Google Pixel Watch 3, the stock bootloader remains **unlocked**. An attacker with physical USB access in Fastboot mode can boot arbitrary RAM images. SpellboundOS does **not** claim verified-boot hardware lock parity with a vendor-signed locked bootloader, and **never** relocks the bootloader with custom images.
- **Private Keys:** User Nostr `nsec` keys are **never** stored on the watch. Signing remains delegated to the companion (Android Keystore) or external NIP-55/NIP-46 signer. The watch does hold two bearer secrets in plaintext on `userdata` (mode 0600): the BLE pairing key (`ble/psk`) and, when a bunker is paired, the NIP-46 client secret (`nip46.json`). See `SECURITY_AUDIT_2026-12-11.md` (finding C).
- **USB console:** the flashed image starts a root shell on the USB serial gadget (`spellbound.m2=` is baked into the kernel command line). It is open unless a passphrase is set with `console pin set`.

## 2. Threat Matrix (18 Classes — Section 31)

| # | Threat Class | Attack Vector | Implemented Mitigation |
|---|---|---|---|
| 1 | Malicious BLE peers | Spoofed peripheral/central or MITM | Protocol v2 ephemeral X25519 + PSK-authenticated HMAC + ChaCha20-Poly1305 AEAD (`watch_link.go`, `SecureLink.java`, `ble_gatt_hci.go`). |
| 2 | Replay attacks | Re-sending captured encrypted frames | Strict monotonic 64-bit directional AEAD nonces (`watch_link.go`, `SecureLink.java`). |
| 3 | Unauthorized pairing | Silent background pairing | Explicit user-confirmed pairing + Keystore encrypted PSK (`PairingStore.java`) + scrypt vault (`pairing_vault.go`). |
| 4 | Malicious notifications | Crafted lengths, control chars, DoS | Bounded UTF-8 string caps, strict frame CRC32 + `MAX_PAYLOAD=256`, exception-isolated `WatchNotificationListener`, fuzz-tested decoders (`FuzzDecodeCompanionFrames`). |
| 5 | Untrusted Nostr events | Forged signatures or spoofed tags | NIP-01 `CheckID()` + `VerifySignature()` required before relay acceptance (`relay.go`, `notifications.go`). |
| 6 | Fake Lightning zaps | Inflated `description` amount or forged notification text | `verifyZapReceipt` requires BOLT11 match (`parseBolt11AmountMsat`), recipient `p` match, optional zapper key; notifications explicitly tagged `parsed_notification`, never verified (`NostrEventModel.java`). |
| 7 | Integer overflows | Huge ETA/distance/sats/chunk sizes | Saturating clamps in `RoadstrParser`, `NostrClientRegistry`, `parseBolt11AmountMsat`, `watch_chunks.go`, verified by unit + fuzz tests. |
| 8 | Oversized media metadata | Malformed ID3/WAV/FLAC headers | Bounded 4 KiB header reads, explicit slice bounds checks (`media.go`). |
| 9 | Malicious image / map files | Path traversal, huge payloads, quota exhaustion | Strict `filepath.Clean` + traversal rejection, per-file size caps, SHA-256 verification, `StorageQuotaManager` reserved free space. |
| 10 | Malicious watch faces | Executable code, huge JSON, renderer crash | Declarative JSON-only `.spellface` v1 (max 8 KiB, max 24 layers, `DisallowUnknownFields`), staged dry-run render, panic recovery + automatic rollback (`watch_face.go`, `FuzzDecodeWatchFace`). |
| 11 | Interrupted updates | Half-written images, downgrade, wrong board | Ed25519 manifest signature, board/bootloader/anti-rollback/battery checks, SHA-256 verification, atomic staging & cleanup on failure (`updater.go`, `FuzzVerifyUpdateManifest`). |
| 12 | Corrupted local storage | Power loss mid-write | Atomic temp-file + `fsync` + `rename` writes (`atomicWriteFile`), fallback RAM state dir, corruption-tolerant reload. |
| 13 | Stolen watch | Local filesystem inspection | No `nsec` on watch; no streaming credentials on watch. **Not mitigated:** with the bootloader unlocked and plain-ext4 `userdata`, the pairing key, NIP-46 client secret, cached notifications and health data are readable by anyone holding the watch (`SECURITY_AUDIT_2026-12-11.md` C). The scrypt vault in `pairing_vault.go` protects only archives made with `companion provision`, not the key the running watch uses. |
| 14 | Stolen smartphone | Plaintext key extraction | Pairing PSK, local `nsec`, and bunker client secrets encrypted via Android Keystore (`PairingStore.java`, `NostrIdentity.java`). |
| 15 | Notification privacy | Shoulder surfing / sensitive OTPs | Android redaction preserved; per-app `NotificationFilterStore`; `fx_hide_zap_amount` privacy mode. |
| 16 | Health data confidentiality | Unwanted cloud sync / leakage | 100% local watch storage; user-controlled `health delete-all` / `workout delete all`; RUNSTR export defaults to `local_import_only: true`. |
| 17 | Unauthorized media commands | Fabricated controls or hidden payments | Strict capability-mask enforcement (`MediaManager.SendRemoteCommand`); zero watch payment authorization for Fountain V4V. |
| 18 | Supply-chain compromise | Unpinned deps / proprietary SDKs | `-mod=readonly` pinned Go modules (`go.sum`), zero Google Play Services / Firebase, reproducible offline CycloneDX SBOM (`docs/SBOM.json`). |
| 19 | Untrusted USB host / public charger | Plugging the watch into a host that enumerates the serial gadget | Optional console passphrase (Argon2id, shared lockout, relock on disconnect and idle) in `console_lock.go`, offered once on the watch screen at first boot (`ui_setup.go`). Off unless chosen. |
| 20 | BLE resource exhaustion | Oversized or fragmented L2CAP PDUs, connection squatting, repeated failed handshakes, a second central | Bounded reassembly, 30 s authentication deadline, 5-failure disconnect, second connection refused (`ble_gatt_hci.go`). |
| 21 | Remote crash of PID 1 | A malformed packet reaching a panic | Panics recovered per service and per BLE packet (`supervisor.go`, `ble_gatt_hci.go`); BLE input fuzz target. |
| 22 | Notification flood from a compromised phone | Hundreds of notifications per second | Token bucket at the bridge (`watch_bridge.go`). |
| 23 | Wearer tracking over BLE | Per-watch random Bluetooth address (`ble_address.go`) removes the class-wide fingerprint. **Open:** the address is stable per watch and the UUID and name are advertised; rotation needs a companion change | See `SECURITY_AUDIT_2026-12-11.md` A. |
