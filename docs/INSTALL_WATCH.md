# Installing SpellboundOS on a Pixel Watch 3

SpellboundOS replaces Wear OS on the watch. It goes on the watch as one boot
image, and works with the SpellboundFit app on an Android phone.

**The friendly version of this page, for Windows, macOS and Linux:
[lwb89dev.github.io/SpellboundOS/install.html](https://lwb89dev.github.io/SpellboundOS/install.html).**
It uses `pixel-watch3/tools/spellbound_flash.py`, which checks the watch and
then runs the commands below for you (`check`, `try`, `install`, `update`,
`restore`; `--dry-run` shows them without writing). This page keeps the
commands themselves, for Linux.

> [!WARNING]
> **This is experimental software, tested on one watch.** Installing it erases
> everything on the watch, and the only way back to Wear OS is a copy of
> **your own watch's** boot partition, made in step 3. Read the whole page before
> you start. You do this at your own risk.

## 1. Will it work on my watch?

The image uses the kernel modules and firmware already on the watch, so the
watch's Wear OS build must be the one the image was built for. It has been
tested on exactly this:

| Check | Command | Must be |
|---|---|---|
| Model | `fastboot getvar product` | `sol` (Pixel Watch 3, 45 mm, Wi-Fi) |
| Bootloader | `fastboot getvar version-bootloader` | `seluna-5.28-15165501` (Wear OS `CP2A.260603.001.S1`) |
| Unlocked | `fastboot getvar unlocked` | `yes` |

A watch with another model (41 mm, LTE) or another Wear OS build has not been
tried. A newer build has a different kernel, and its modules will not load: the
screen stays dark and nothing works. Step 2 tries the image without writing
anything, so you can find out safely, but **do not flash an image that did not
work in step 2.**

What you give up: Wear OS and everything on the watch (unlocking already erases
it; formatting for SpellboundOS erases it again), Google services on the watch,
and payments. While the bootloader is unlocked the watch shows an orange warning
at every start. **Never lock the bootloader again while SpellboundOS is on the
watch** ([why](BOOTLOADER_LOCK.md)).

## 2. What you need

- A Linux PC with Python 3 and the Android SDK
  [platform-tools](https://developer.android.com/tools/releases/platform-tools)
  (`fastboot`, and the `mke2fs` that comes with them).
- The watch's charging cradle with a USB data cable.
- Access to the watch's console port: `/dev/ttyACM0` belongs to the `uucp` group
  (Arch) or `dialout` group (Debian, Ubuntu). Add yourself to it and log in again.
- The release files: `spellboundos-pw3-<version>-boot.img`, `SHA256SUMS`, and
  the scripts `spellbound_flash.py`, `backup_boot.py` and `rebuild_part_dump.py`
  (also in `pixel-watch3/tools/`).
  Check the download:

  ```sh
  sha256sum -c SHA256SUMS
  ```

- The SpellboundFit app on the phone: [Zapstore](https://zapstore.dev/apps/dev.spellboundfit)
  or this repository's releases.

### Getting into Fastboot

Put the watch on the cradle. Hold the **crown and the side button** together
for 15–20 seconds, until the watch restarts and shows the Google `G`. Then touch
and hold the upper-left and lower-right edges of the screen until the Fastboot
screen appears. On the PC, `fastboot devices` lists the watch. More detail:
[RECOVERY_PLAYBOOK.md](RECOVERY_PLAYBOOK.md).

### Unlocking the bootloader (erases the watch)

On Wear OS, open **Settings → System → About**, tap the build number seven times,
and in **Developer options** turn on **OEM unlocking** if the watch offers it.
In Fastboot, run `fastboot flashing unlock` and confirm on the watch. This
erases all data on the watch.

## 3. Try it in RAM first (nothing is written)

Note which slot the watch starts from; you need it below:

```sh
fastboot getvar current-slot        # prints a or b; below, boot_b means boot_<your slot>
fastboot boot spellboundos-pw3-<version>-boot.img
```

`fastboot boot` runs the image from memory only. The watch shows the
SpellboundOS logo; on the cradle the PC sees a serial console at
`/dev/ttyACM0` after about 30 seconds. Because the watch is not formatted for
SpellboundOS yet, settings are not kept in this test.

If the screen stays dark, or you only see the frozen Google logo for more than
two minutes, the image does not suit this watch: hold the crown and the side
button for 15–20 seconds, and Wear OS starts again, unchanged.

### Save your own boot partition

While SpellboundOS runs from RAM, copy the watch's boot partition to the PC.
This copy is your way back to Wear OS; there is no other.

```sh
python3 pixel-watch3/tools/backup_boot.py boot_b-stock.img --partition boot_b
```

The script finds the console by itself, asks the watch for the partition's
SHA-256, copies it in 8 MiB parts (about 20 seconds in all), checks every part,
and keeps the file only when the whole copy matches the watch. Then it puts the
watch into Fastboot (`--stay` to leave it running). Keep `boot_b-stock.img` in
two places. On Windows it needs pyserial (`py -m pip install pyserial`).

## 4. Install

If the watch is not in Fastboot yet, put it there from the console (or use the buttons):

```sh
printf '\r\nreboot bootloader\r\n' > /dev/ttyACM0
```

Write the image to the boot partition of your slot:

```sh
fastboot flash boot_b spellboundos-pw3-<version>-boot.img
```

Format the data partition for SpellboundOS. SpellboundOS never formats it
itself, and keeps its settings, pairing and health data there only when it
carries the label `spellbound-data`. This erases what Wear OS left there.

```sh
size=$(fastboot getvar partition-size:userdata 2>&1 | awk '/^partition-size/ {print $2}')
blocks=$(( size / 4096 ))
echo "userdata: $size bytes, $blocks blocks"    # a few GB; stop if empty
PT=/path/to/platform-tools
MKE2FS_CONFIG=$PT/mke2fs.conf $PT/mke2fs -t ext4 -b 4096 -L spellbound-data \
    -E android_sparse -F userdata-spellbound.img $blocks
fastboot flash userdata userdata-spellbound.img
fastboot reboot
```

The sparse file is a few megabytes, whatever the partition size.

## 5. First start

The watch shows the logo, then a short guide: the language, a QR code that
leads to the SpellboundFit app, and the pairing. Open the app on the phone, tap
**Pair watch**, and check that the watch and the phone show the same six-digit
number ([PAIRING.md](PAIRING.md)). Pairing is also the first entry in the
watch's Settings.

The watch may also ask whether to protect the USB console with a passphrase.
The console is a command line for whoever has the watch and a cable; protect it
if the watch ever leaves your hands.

## Updating to a newer release

Steps 3 (RAM test) and the first command of step 4 (`fastboot flash boot_b …`)
only. Do not format `userdata` again: it holds your settings and pairing.

## Back to Wear OS

```sh
fastboot flash boot_b boot_b-stock.img       # your own copy from step 3
fastboot -w                                  # Wear OS needs a clean data partition
fastboot reboot
```

The bootloader stays unlocked. Lock it only with Wear OS fully back and
working, and know that unlocking again erases the watch.

## Checking what is on the watch

On the console, `diag part-hash boot_b` prints the SHA-256 of the whole
partition. The image is shorter than the partition, so the expected value is the
image followed by the rest of your saved copy:

```sh
python3 -c 'import hashlib,sys; i=open(sys.argv[1],"rb").read(); s=open(sys.argv[2],"rb").read(); print(hashlib.sha256(i+s[len(i):]).hexdigest())' \
    spellboundos-pw3-<version>-boot.img boot_b-stock.img
```

## When something goes wrong

- **The console does not appear after putting the watch on the cradle:** lift
  the watch and put it back.
- **The watch does not respond:** hold the crown and the side button for
  15–20 seconds; it restarts.
- **The phone does not find the watch:** pair again from the watch's Settings.

## Sources and licenses

SpellboundOS is MIT licensed ([LICENSE](../LICENSE)). The kernel is Linux
(GPL-2.0), built from the AOSP `android15-6.6` branch at commit `e6d21220be73`
(`https://android.googlesource.com/kernel/common`), with the patches in
`pixel-watch3/patches/` and `pixel-watch3/build-first-boot-6.6.sh`; the exact
configuration is the `kernel.config` file next to each release image.
The image is built with `pixel-watch3/tools/build_release_image.sh`.
Proprietary firmware and kernel modules are not part of the image: SpellboundOS
loads them read-only from the watch's own partitions.
