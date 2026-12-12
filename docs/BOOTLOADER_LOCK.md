# Relocking the bootloader after installing SpellboundOS

**Short answer (2026-12-12): not today, and never as an experiment.** There is
no supported way to lock the Pixel Watch 3 bootloader while SpellboundOS is on
it. This page says why, what would have to be true first, and what protects the
watch in the meantime. It is a plan, not an instruction: nothing here has been
run on a watch. [R5 in the risk register](FLASH_RISK_REGISTER.md) stays in force.

## Why a lock does not work with the current images

SpellboundOS replaces `boot_b` with its own kernel and initramfs
(`gate-e-vNN-boot.img`). That image is not signed by Google and its vbmeta chain
is the stock one, so:

- With the bootloader **unlocked**, the stock bootloader boots it and shows the
  orange "unlocked" warning. This is today's state.
- With the bootloader **locked**, Android Verified Boot (AVB) checks `boot_b`
  against `vbmeta_b`, which is signed with Google's key. The check fails, and a
  locked device refuses to boot an image that does not verify. The watch would
  stop at the bootloader or loop. `fastboot boot` of an unsigned image is also
  refused on a locked device, so the RAM-boot test loop is gone too.
- `fastboot flashing lock` **wipes `userdata`**. The pairing key, the Wi-Fi and
  NIP-46 credentials and the workout history would be erased.
- Getting back is the real danger. Unlocking again needs `flashing unlock`, which
  is allowed only while *OEM unlocking* is enabled, and that switch lives in the
  Wear OS settings, which SpellboundOS replaced. The flag is stored in the
  device's persistent state and is not cleared by locking, but **that has not
  been verified on this watch**. A locked watch that cannot be unlocked and
  cannot boot is a brick.

So the rule stands: the bootloader is relocked only on a watch that has been
restored to **stock** images (see [the recovery playbook](RECOVERY_PLAYBOOK.md)),
never with SpellboundOS on it.

## What a proper relock would need

All of these must be shown on a spare watch first:

1. **A custom AVB key.** Pixel phones accept one through the `avb_custom_key`
   partition, so a locked device can verify an image signed by its owner. The
   Pixel Watch 3 partition map in this repository
   ([PARTITION_MAP.md](PARTITION_MAP.md)) does not list that partition, so it is
   unknown whether the watch's bootloader supports it. This is the first thing to
   find out, by reading the partition table of the watch and, if present, trying
   it while still unlocked.
2. **Signed images.** `boot_b`, `vendor_kernel_boot_b`, `dtbo_b` and the vbmeta
   chain would all be re-signed with the owner's key, and the build script would
   have to do that on every release.
3. **A key the owner keeps offline.** Whoever has the signing key can make the
   watch boot anything, so it has to be stored like the pairing key of a vault,
   not in the repository.
4. **A tested way back.** Unlock ability confirmed to survive a lock, a
   recovery image that still verifies on a locked watch, and a written
   procedure in the recovery playbook, tried on the spare watch.
5. **A decision about the RAM-boot loop.** On a locked watch `fastboot boot` of a
   development image stops working, so releases would be tested on a second,
   unlocked watch.

Until 1 is answered the work cannot start, and it needs a watch the owner is
willing to lose.

## What protects the watch while the bootloader stays unlocked

The honest limit is the same as in the [threat model](THREAT_MODEL.md): someone
holding the unlocked watch can boot their own image over USB and read
`userdata`. An unlocked bootloader also means the screen shows a warning at boot.
What is done about it:

- **Credentials are sealed on disk.** The Wi-Fi passphrases (`wifi.json`) and the
  NIP-46 client key (`nip46.json`) are AES-256-GCM files whose key is derived
  (Argon2id) from the watch's own hardware identifiers and a random salt in
  `userdata`. Copying the files, or an image of `userdata`, to another machine
  does not open them. It does **not** stop someone who boots a custom image *on
  the same watch*, because that image can read the same identifiers; only a
  locked bootloader with a custom key would, which is the work above. Details in
  [SECURITY_AUDIT_2026-12-11.md](SECURITY_AUDIT_2026-12-11.md).
- **The pairing key** (`ble/psk`) is still a plain `0600` file for now; see the
  open items in [TECHNICAL_DEBT.md](TECHNICAL_DEBT.md).
- **The USB console** can be locked with a passphrase (`console pin set`).
- **The Bluetooth address** is random and different per watch (see
  [THREAT_MODEL.md](THREAT_MODEL.md), class 23).
- **`nsec` never reaches the watch.** Signing stays on the phone (NIP-46 / NIP-55),
  so a lost watch never costs the Nostr identity.
