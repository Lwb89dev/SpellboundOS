# Pairing the phone with the watch

The 64-hex-character key used to be read from the USB console and pasted into the
app. The watch and the phone now make that key together, and the owner only
compares a six-digit number. Nothing is typed or copied.

## For the owner

1. Watch: **Settings → Pair phone → Start pairing** (a window of two minutes).
2. Phone: SpellboundFit → **Associa orologio**, then tap the watch in the list
   (the app searches by itself).
3. Both screens show the same six digits. If they match, tap **Corrisponde** on
   the phone and **Same** on the watch. If they do not, tap **Different**: nothing is kept.

The key made this way replaces the old one on the watch, so a phone paired
before has to pair again. The watch can also open the window from the USB console
(`companion pair`, then `companion pair status` shows the number; `accept` and
`reject` stand in for the touch screen). The older way, pasting a key printed by
`companion pairing-key`, still works: *Chiave manuale* in the app.

## Protocol

`pixel-watch3/pairing_protocol.go` (watch) and
`android/.../protocol/PairingHandshake.java` (phone), tested against each other.
Packets use the same length-prefixed records as the link; their first byte
(`0x31`–`0x37`) is not a hello, so they are only read while the link is not yet
authenticated.

ECDH P-256 with commit-and-reveal, as Bluetooth LE Secure Connections numeric
comparison does it:

```
0x31 REQ     phone → watch  PKa (65-byte uncompressed point)
0x32 COMMIT  watch → phone  PKb (65) | Cb = SHA-256("SB-PAIR-COMMIT-v1" | PKb | PKa | Nb)
0x33 NONCE   phone → watch  Na (16)
0x34 REVEAL  watch → phone  Nb (16)       the phone checks Cb
             both: transcript = PKa | PKb | Na | Nb
                   number     = SHA-256("SB-PAIR-SAS-v1" | transcript)[0:4] mod 10^6
                   psk | kPhone | kWatch = HKDF-SHA256(ECDH secret, salt = Na | Nb,
                                           info = "SB-PAIR-KEYS-v1" | PKa | PKb, 96 bytes)
0x35 CONFIRM phone → watch  HMAC(kPhone, "SB-PAIR-PHONE-v1" | transcript)   once the owner agreed
0x36 DONE    watch → phone  HMAC(kWatch, "SB-PAIR-WATCH-v1" | transcript)   once the owner agreed too
0x37 ABORT   either way     reason: 1 closed, 2 rejected, 3 invalid, 4 timeout, 5 busy, 6 too many tries
```

`psk` is the 32-byte key the v3 link already mixes into its handshake
(`psk | ECDH` as HKDF input), so the link after pairing is unchanged.

## What it protects against

- **Someone nearby while the window is open.** They can start an exchange but
  cannot make the watch keep a key: that needs the owner's tap, after comparing the
  number. A device between the real phone and the watch runs two exchanges, so the
  numbers differ (one chance in a million per try; the window allows three).
  Because the watch commits to its nonce before it sees the phone's, neither side
  can steer the number.
- **A forwarded proof.** CONFIRM and DONE are bound to the whole transcript with
  keys only the two ends derive.
- **A key kept by mistake.** The watch writes `ble/psk` (atomic, fsync) only after
  the owner agreed *and* the phone's proof checked; DONE leaves the watch only after
  the write succeeded. A failed write ends the pairing with an ABORT.
- **Probing.** Malformed requests count as tries; after three the window closes.
  Outside a window every pairing packet is answered with ABORT *closed*. The
  window is opened only from the watch's screen or the USB console, never over BLE.

## What it does not protect against

- An owner who taps *Same* without comparing. The number is the only check.
- Anyone with the watch in hand: `ble/psk` is still plain on userdata
  (`SECURITY_AUDIT_2026-12-11.md` C and D, accepted).

## Where things are

| | |
| --- | --- |
| Watch protocol, window, tries, key swap | `pairing_protocol.go` (`pairingHub`, `pairSession`) |
| Running link takes the new key | `ble_gatt_hci.go` (`attachPairing`, `setPSK`; the unauthenticated-peer timer waits while a window is open) |
| Key file | `data_mount.go` (`storeBLEPSK`) |
| Screen | `ui_pair.go`, route `settings/pair`; the number comes up by itself when a phone arrives |
| Console | `companion pair [open\|status\|cancel\|accept\|reject]` (`pairing_vault.go`) |
| Phone | `PairingHandshake.java`, `BleWatchClient.forPairing`, `MainActivity.showPairing` |
| Tests | `pairing_protocol_test.go` (independent phone model, man in the middle, order, tries, storage failure), `pairing_gatt_test.go` (through the HCI/GATT server), `watch_link_test.go` (Java phone ↔ Go watch, broken commitment), `ui_pair_test.go` |
