# Updates over Bluetooth

**State (2026-12-30): written and tested on the PC with a simulated partition, never run on a watch.**

Once a day the phone app asks GitHub for the project's releases. If there is a newer `watch-vNN` it opens a
pop-up (a notification if the app is closed). On the owner's tap it downloads the image, packs it, sends it to
the watch over Bluetooth, and the watch checks it, writes it and restarts.

## Before the first one: the key (the owner, once)

The watch installs only images signed with the owner's Ed25519 key. **Done on 2026-12-30:** the public key is in
`update_key.pub`, the private one is kept outside the repository. It was made with:

```sh
cd pixel-watch3
go run ./cmd/update-sign keygen <private key file>
```

It adds the public key to `pixel-watch3/update_key.pub`, which is built into the image, and refuses to replace a key. Keep a copy
of the private file: without it no watch that has this key takes another update over Bluetooth (USB still works).

## Every release

```sh
pixel-watch3/tools/build_image.sh --release v90
cd pixel-watch3
go run ./cmd/update-sign sign <private key file> v90 \
    ../build/pixel-watch3/release/v90/spellboundos-pw3-v90-boot.img \
    ../build/pixel-watch3/release/v90/update.json
go run ./cmd/update-sign verify update_key.pub <the image> <update.json>
```

RAM-test the image first, as always. Publish it as `watch-v90` with `update.json` next to the image. A release
without `update.json` is still announced, with the way to the USB guide.

**The first image with this code has to go on over USB.** v89 and older do not know these messages; the app
sees that and says so.

## What the watch does

`updater.go`. It trusts the signature, not the phone or the page.

1. The offer (`0x74`): signature, board, bootloader, a higher version number, battery at 30% or charging, room.
2. The pieces (`0x75`, 200 bytes): kept on `userdata`. After a lost link or a restart it goes on from there.
3. Apply (`0x77`): digest of the packed file, unpacking, digest and size of the image.
4. It copies the present system to `update-staging/previous.img` and looks for the running kernel's version line in
   it. If it is not there (started from USB, or another slot) nothing is written.
5. It writes `boot_a` or `boot_b`, whichever it runs from, header last, and reads all of it back from the chip.
   After two failures it puts the previous system back and says so.
6. It restarts. A power-off asked for in the meantime waits for the end of the write.

No other partition can be opened for writing.

**What is not covered:** an image that is written well but does not start. The other slot of this watch has no
system to fall back to, so the way back is USB (INSTALL_WATCH.md). That is why an image is signed only after a
RAM test. A battery that dies in the few seconds of the write also ends in Fastboot, not in half a system.

## Time

Measured: v87 is 43 MB, 25.5 MB packed. The speed over the air is **not measured**. The phone asks for a fast link and
the 2M radio mode while it sends, and goes back to the normal one after. Expect minutes.

## Messages

| Code | Direction | Content |
|---|---|---|
| `0x72` query, `0x77` apply, `0x78` cancel | phone to watch | empty; answered with info |
| `0x73` info | watch to phone | state, reason, flags, running version, offered version, bytes there, bytes in all, name |
| `0x74` begin | phone to watch | signed description, size and digest of the packed file |
| `0x75` data | phone to watch | u32 offset, u8 1 if an answer is wanted, bytes |
| `0x76` ack | watch to phone | u32 next byte, u8 0 if the transfer is over |

They need a session of protocol v2 or later. The phone's side is `update/` in the app; `SendWindow` is tested against a
watch that loses up to 40% of the messages.
