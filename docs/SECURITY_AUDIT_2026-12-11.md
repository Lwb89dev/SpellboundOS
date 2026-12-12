# Security, Privacy and Robustness Audit — 2026-12-11

Scope: `pixel-watch3/` (the SpellboundOS init and all services), as built into
`gate-e-v51`. Method: reading of the radio, companion, console, storage and
network paths; `go vet`; the full test suite under the race detector;
`govulncheck` (standard library and modules); a one-minute fuzz run of the new
BLE input target. Nothing was flashed. Every change below is covered by a test
in `ble_hardening_test.go`, `console_lock_test.go`, `hardening_test.go` or
`supervisor_test.go`.

Severity is about the watch as worn: *remote* means a stranger within Bluetooth
range, *physical* means someone who can plug the watch into a USB host.

## Fixed in this change

| # | Severity | Finding | Fix |
|---|---|---|---|
| 1 | High, physical | The USB diagnostic console is a root shell with no authentication and the flashed image enables it (`spellbound.m2=h1` is in the built-in kernel command line). It can print the BLE pairing key (`companion pairing-key`), change settings and reboot. The source comment claimed it was never enabled in production. | Optional passphrase lock (`console pin set`, or the first-boot question on the watch, see B), stored as Argon2id, shared lockout across connections (3 free tries, then 2 s doubling up to 10 min), relock on disconnect and after 10 min idle, fail-closed on a damaged record. **Not enabled by default** so the development loop is unchanged; see "Open" below. |
| 2 | Medium, remote | A connected BLE peer could make the watch buffer without limit: L2CAP continuation fragments were appended with no length check, and a start fragment could announce up to 64 KiB. | Reassembly refuses PDUs over MTU+4, ignores continuations with no PDU in progress or past the announced length, and refuses a first fragment longer than it announces. |
| 3 | Medium, remote | One unauthenticated device could connect and stay connected forever. The watch has a single link slot, so the real phone could not connect (denial of service by squatting). | A peer that does not authenticate within 30 s is disconnected; re-writing the CCCD to restart the clock does not postpone it. Five rejected packets from an unauthenticated peer also disconnect it. An authenticated phone is never dropped by either rule. |
| 4 | Medium, remote | A second central connecting while the phone was paired overwrote the connection state and reset the secure link. | The second connection is refused with an HCI Disconnect. |
| 5 | High (if reachable), remote | No panic isolation anywhere: a panic in any service goroutine ends the process, which is PID 1, so the watch reboots. A malformed packet that reached a bug would be a remote reboot. | `executeService` recovers panics and the restart policy handles them; the BLE read loop guards each packet; the secure-link dispatcher (called with `stateMu` held) cannot unwind past the lock. A one-minute fuzz of the BLE handlers (1.1 M executions) found nothing. |
| 6 | Medium | Go 1.27.4 had 4 reachable standard-library vulnerabilities (`net/http`, `net/http/internal/http2`, `encoding/json`; GO-2026-7038/7049/7051/7052), fixed in 1.27.5. `encoding/json` is used by `decodeWatchFace`. | Toolchain moved to Go 1.27.5; `govulncheck` reports none. |
| 7 | Low | 20 advisories in `golang.org/x/crypto` v0.44.0 and `x/sys` (none in code the watch calls). | `x/crypto` v0.61.0, `x/sys` v0.51.0, `x/term` v0.49.0; `go` directive 1.26.0. `govulncheck` reports none, reachable or not. SBOM updated. |
| 8 | Medium | The chunked-transfer reassembler held one buffer of up to 256 KiB per transfer id, and ids are 16 bits, so an authenticated peer could pin 16 GiB. | At most 4 transfers at once; the oldest is evicted. |
| 9 | Low | Companion notifications had no rate limit: a compromised or buggy phone could keep the watch vibrating and lit, and the alert deduplicator scans its map on every call. | Token bucket (burst 60, 2 per second) at the bridge; excess is dropped and counted in the log. |
| 10 | Low | The local IPC socket was created with the process umask and narrowed to 0600 afterwards, in a 0755 directory; unlimited concurrent clients. | The directory is 0700; at most 16 clients at once. |
| 11 | Low | Companion time could be set to any year after 2024 (for example 2200). | Accepted range is 2025–2100. |
| 12 | Low | The offline policy was checked by callers only; `queryRelay` and `publishRelayEvent` would dial any host if a future call path forgot the check. | Both refuse any non-loopback relay under the production profile, at the point of dialing. |

## Open — needs a decision or a coordinated change

| # | Severity | Finding | Why it is not changed here |
|---|---|---|---|
| A | Medium for privacy, remote | **Every unit advertised the same Bluetooth address** (`02:53:42:57:03:01`, hard-coded in `ble_bcm_uart.go`), with a fixed 128-bit service UUID and the name "SB Watch". Anyone with a BLE scanner could recognise a SpellboundOS watch, and two watches would collide. | **Partly fixed (follow-up, same day):** each watch now draws its own random locally administered address once and keeps it in `ble/addr` next to the pairing key (`ble_address.go`; `companion ble-address [--rotate]`). A class-wide fingerprint is gone. **Follow-up, 2026-12-12:** the companion finds the watch by service UUID and no longer depends on the saved address (`WatchLocator`), so a rotation would not break the link; it is still not built. **Still open:** the address is fixed per watch, so one wearer can still be followed; the UUID and name are still advertised. Rotating the address needs the Android companion to reconnect by scanning for the service UUID instead of `getRemoteDevice(savedAddress)`, plus a hardware test. The phone must be paired again once after this change (Associa orologio → Cerca via Bluetooth → incolla la chiave). |
| B | Medium, physical | The console lock of fix 1 is opt-in. Until a passphrase is set the console is open to any USB host. | **Follow-up, same day:** the watch asks once, on its own screen, at first boot of a new image with a persistent `userdata` (`ui_setup.go`). The watch has no keyboard, so PROTECT makes a random 12-character passphrase (for example `K7QH-3MXD-W9PA`, about 55 bits, no look-alike characters), shows it for up to 3 minutes with the screen kept lit, and stores only its Argon2id hash after two deliberate taps on "I WROTE IT DOWN". SKIP leaves the console open; the side button postpones; `console setup` asks again. Still optional, so the development loop is not forced to change. |
| C | Accepted, physical | The bootloader is unlocked and userdata is plain ext4. Anyone holding the watch can `fastboot boot` their own image and read everything: the BLE pairing key (`ble/psk`), the NIP-46 client secret (`nip46.json`), cached notifications (`notifications.json`, 64 entries) and health data. **Follow-up, 2026-12-12:** `nip46.json` and `wifi.json` are now sealed (AES-256-GCM, Argon2id key from the SoC serial, the eMMC CID and a salt in `secrets/salt`), so a copy of userdata no longer gives them up; the physical watch still does, because a custom image on the same watch derives the same key. `ble/psk`, notifications and health data are still plain. The console lock does not change this. | Inherent to running a custom OS on this hardware (see `THREAT_MODEL.md` §1). Mitigation would be an encrypted userdata keyed from a user secret; a larger project. The console lock still protects against the more likely case of an untrusted USB host or charger. |
| D | Medium | The pairing key is a bearer secret: it is printed by `companion pairing-key` and lives unencrypted in `ble/psk`. Rotating it (`companion pairing-key --rotate`) needs a reboot and re-pairing. | Operational; rotate if the watch is lost. **Follow-up, 2026-12-12:** the key no longer has to be read from the console or typed: pairing by comparing a six-digit number makes it on both devices (`PAIRING.md`). The console command and the manual entry in the app remain for the old way. |
| E | Low | `UART` console on `/dev/console` (PID 1 stdin) is not behind the lock. | Needs hardware access to the debug pads, same class as C. |
| F | Low | The stale item `storage.go` "allows non-loopback `ws://` via `config set relay`" from the technical-debt register is still open; the new dial-time check blocks it in production. | Left in the register. |

## Not found

- No command injection: the only `exec` is the supervisor's, which takes a
  fixed argv from the service table.
- Watch-face and chunk decoders are bounded and strict; the face installer
  renders a dry run before activating.
- The Ed25519 update path refuses everything while no release key is
  configured (`newUpdateManager(..., nil)`), so no update can be applied today.
- Media installs reject absolute paths and `..`; files are written 0600.
- Log lines do not contain notification text, keys or addresses; autostart
  command output is discarded, so the pairing key does not reach `sys log` or
  kmsg.

## How to repeat

```sh
cd pixel-watch3
mise x go@1.27.5 -- go vet ./...
mise x go@1.27.5 -- go test -race -count=1 ./...
mise x go@1.27.5 -- go test -run '^$' -fuzz FuzzBLEServerInput -fuzztime 60s .
GOOS=linux GOARCH=arm64 govulncheck ./...   # go install golang.org/x/vuln/cmd/govulncheck@latest
```

## Addendum, 2026-12-12: sealed credentials, relock, auto sleep

- **Credentials at rest (new).** `secret_store.go` seals `nip46.json` and `wifi.json`. Format `"SBSV" | version | mode | nonce | AES-256-GCM`, with the file name, version and mode as additional data (a blob cannot be renamed or downgraded). Key: Argon2id (t=3, m=16 MiB) over the SoC serial number, the eMMC CID/serial and the 32-byte salt; where no identifier can be read (QEMU, host tests) a salt-only mode is used and the file is upgraded to the hardware-bound mode the first time it loads on real hardware. A file that fails to open is never overwritten. Older plain files are converted on load. Tests: `secret_store_test.go`.
- **Honest limit.** Protects copies of `userdata`, not the watch in the hand of someone who can boot a custom image on it (unlocked bootloader, root console unless locked). Closing that gap is the custom-AVB-key lock in `BOOTLOADER_LOCK.md`, which is not available today.
- **Relock question.** Answered in `BOOTLOADER_LOCK.md`: no supported path, not to be tried with SpellboundOS installed.
- **Auto sleep.** Not a confidentiality issue, but a day on the wrist without it cost about half the battery, so it is guarded (confirmation, one-hour expiry, reset at boot). `autosleep_guard_test.go`.
- **Still open from this audit:** `ble/psk` is plain; notifications cache and health data are plain; the address does not rotate.
