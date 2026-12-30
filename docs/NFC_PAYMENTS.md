# Paying by NFC with a Lightning wallet

**State (2026-12-30): written and tested on the PC, never run on the watch's NFC chip.** The chip's real
answers, the reading distance and the time a payment takes are not known yet. See "First test on the watch".

## How it works

The watch plays a **Bolt Card**, the contactless card that Lightning terminals already read. It is a signing
device: it holds two keys and a counter, never money.

1. The owner's own wallet service gives out a card. The phone app takes the keys and sends them to the watch.
2. On the watch, Pay powers the NFC chip for one contact or one minute.
3. The terminal reads a link: `lnurlw://service/...?p=<number and counter, encrypted with K1>&c=<MAC under K2>`.
4. The terminal asks the service, which checks both values, its limits and that the counter is new, and pays.

The watch does not learn whether the payment went through: the screen says "Read by the terminal", never "paid".

## Which wallets

| Service | How it gives out the card | Checked here |
|---|---|---|
| [LNbits](https://github.com/lnbits/boltcards) (Bolt Cards extension) | one-time link; answers `POST {"UID"}` and `GET` with `K1`, `K2`, `LNURLW` | read in its source; not tried live |
| BTCPay Server | `boltcard://program?url=...`; `POST {"UID"}` | from the [Bolt Card deep link document](https://github.com/boltcard/boltcard/blob/main/docs/DEEPLINK.md); not tried live |
| [Bolt Card Hub](https://github.com/boltcard/hub) | its own app and server, on a Phoenix node | should give the same link; not checked |
| Nostr Wallet Connect wallets | only through a server that turns a card into NWC payments, e.g. [boltcard-nwc](https://github.com/jpgaviria2/boltcard-nwc) | not tried |

A wallet app with no service behind it cannot be used: the terminal needs an address to ask while the phone is away.

Precedents: [VirtualBoltcardApp](https://github.com/bitcoin-ring/VirtualBoltcardApp) (Android phone as a Bolt Card, MIT)
does the same with Android's card emulation. No watch that does it was found. No code was copied.

## What is on the watch

| File | Part |
|---|---|
| `bolt_card.go` | AES-CMAC, the signature of a tap, the sealed store (`payment-card.json`), the Type 4 Tag commands |
| `nfc_nci.go` | NCI 2.0: the NXP SN220 as one ISO-DEP card over `/dev/sn220` (stock `sn220_i2c.ko`) |
| `nfc_pay.go` | the payment window, the messages `0x59` set, `0x5A` query, `0x5B` info, `pay status/start/stop/remove` on the console |
| `ui_pay.go` | the Pay screen |

Rules that must stay true:

- The counter is on the disk **before** the link leaves. If it cannot be saved nothing is signed.
- One contact signs once, however often the terminal reads.
- Settings > NFC off means the chip is never powered. On means only while Pay is open. After boot it is always off.
- The keys go in over an encrypted session (v2 or later) and never come back out. The phone does not keep them.
- **Set a limit in the wallet service.** The watch asks for no code before paying: whoever holds it can pay.
- The keys are sealed like the other secrets (`secret_store.go`): a copy of the data does not open elsewhere,
  but somebody who holds the watch and boots their own image can read them (THREAT_MODEL.md). Then: block the
  card in the service.

The signature matches the published vectors of a real card
([TEST_VECTORS.md](https://github.com/boltcard/boltcard/blob/main/docs/TEST_VECTORS.md)) and RFC 4493. The
power ioctl (`0x4004E901`, 0 off, 1 on) was checked in the machine code of the stock driver.

## First test on the watch

1. RAM-boot the image, `pay status`, set up a card with a small limit, NFC on.
2. Open Pay. `sys log` must show no `nfc` warning; `power nfc status` says the driver has the pin.
3. Read the watch with a phone's NFC reader app: one link, and a new counter at every contact.
4. Pay a small invoice at a Lightning terminal.
5. Leave Pay and sleep: the standby current must be the one with NFC off.

If the start fails, the log names the step (`reset`, `init`, `map`, `config`, `routing`, `listen`). The chip may
want NXP's own start command (`2F 02`) or its antenna settings: the stock `libnfc-nxp*.conf` has them.
