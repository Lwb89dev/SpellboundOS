# SpellboundOS

SpellboundOS is a standalone Linux system in development for the Google Pixel
Watch 3, with Nostr interactions shaped by Outkast and Roadstr. The ARM64
userspace runs as PID 1 from an initramfs with 10 supervised services (local
Unix IPC bus, power/backlight/suspend manager, `evdev` input router, circular
OLED watch UI shell on DRM/KMS or `/dev/fb0`, Nostr/Roadstr background sync,
Wi-Fi/`wpa_supplicant` network monitor, Linux IIO sensors, thermal guard,
watchdog/boot-health tracker and system health), plus a NIP-46 remote signer
client, offline action outbox and encrypted BLE companion bridge.

**Status (2026-12-18):** SpellboundOS runs from flash on a real Pixel Watch 3
(`boot_b` and `userdata` only; the stock Wear OS image can be restored, see the
install manifest) on a Linux 6.6 kernel with the stock Qualcomm vendor modules.
Image v80 is on the watch; the battery percentage comes from the stock
Qualcomm gauge program run under SpellboundOS. Display, touch, the crown and side button, charging,
steps, heart rate and phone notifications over BLE work on the device; the
speaker is audible and GNSS gets a fix outdoors. The phone pairs by comparing a
six-digit number on both screens (no key to copy). The watch and the phone app speak 25
languages (those of the European Union except Maltese and Irish, plus Russian,
Chinese and Japanese); the watch follows the phone's language. The watch suspends in s2idle
deep idle and wakes for notifications, alarms, the buttons, touch and the sensor
hub; the heart-rate window (45 s every 15 min, or 30 s when you tap "Measure
now") lets the SoC sleep while the hub batches the samples. All safety gates (A–E) are closed. Not done yet: a battery
life like Wear OS's (a day on v65 measured 19.5 mA on average, about 19 h; three
quarters of it is the sleep floor of about 16 mA, still unexplained), native media playback and Bluetooth audio,
dictation and calls on the watch (the microphone works and the app has its own
speech recognizer, but a dictation still ends too early and no call has been
taken yet: [details](docs/CALLS_AND_DICTATION.md)), the stock MCU heart-rate
output, and satellite counts. See the [roadmap](docs/IMPLEMENTATION_ROADMAP.md).

**Security in one paragraph.** The bootloader is unlocked and stays unlocked:
relocking with SpellboundOS on the watch is not possible today and could brick
it ([why](docs/BOOTLOADER_LOCK.md)). Wi-Fi passphrases and the NIP-46 client key
are sealed on disk with a key derived from the watch's own hardware identifiers,
so a copy of `userdata` is useless elsewhere (it does not stop someone holding
the watch itself). The Nostr `nsec` never reaches the watch. The Bluetooth
address is random and different on every watch, fixed once chosen. The USB
console is a root shell unless a passphrase is set. Details:
[threat model](docs/THREAT_MODEL.md) · [audit](docs/SECURITY_AUDIT_2026-12-11.md).

[First boot on the Pixel Watch 3](pixel-watch3/README.md#prima-prova-sul-watch) ·
**[Install on your watch](docs/INSTALL_WATCH.md)** ·
[Install record and restore](docs/PERSISTENT_INSTALL_MANIFEST.md) ·
[Hardware support](docs/HARDWARE_SUPPORT_MATRIX.md) ·
[Bootloader lock](docs/BOOTLOADER_LOCK.md) · [Pairing](docs/PAIRING.md) ·
[Android companion](android/SpellboundFit/README.md) ·
[Watch apps](docs/WATCH_APPS.md) · [Project goals](GOAL.md) ·
[Work log](PROGRESS.md)

```sh
make pixel-watch3-test pixel-watch3-host pixel-watch3-initramfs
build/pixel-watch3/spellbound demo
python3 -m unittest pixel-watch3/test_python_tools.py -v
python3 pixel-watch3/preflight.py
```

## Where things are

| Path | What |
| --- | --- |
| `pixel-watch3/` | SpellboundOS for the Pixel Watch 3: the Go PID 1 userspace, kernel configs and the build and flash scripts |
| `android/SpellboundFit/` | The Android companion (pairing, notifications, Roadstr, watch-face Studio) |
| `sdk/` | What a watch app can call (`spellbound.h`), the build script and two example apps |
| `skills/spellbound-watch-app/` | Instructions for a coding agent that builds a watch app; no Google dependencies |
| `docs/index.html`, `docs/site/` | The project's web page |
| `docs/` | Roadmap, install and recovery, security (threat model, audit, bootloader lock), protocol and UI documents |
| `build/` | Generated images and logs (not in Git) |
| `analysis/`, `kernel/`, `firmware/`, `companion/` | The Amazfit Bip 6 work (on hold) |
| `PROGRESS.md` | The dated work log, newest at the bottom |

## Amazfit Bip 6 investigation on hold

The Bip 6 work is paused pending a viable chipset unlock. The signed boot
analysis, RV32 prototype and SpellboundFit Android companion document that
target. [Reverse engineering status](analysis/RE_STATUS.md) ·
[Boot chain findings](analysis/ROOT_OF_TRUST_AND_BOOTLOADER_KEY.md)

## Bip 6 OTA acquisition and initial analysis

For REA/Ghidra analysis, the boot chain and the hardware inventory, see
[analysis/ANALYSIS.md](analysis/ANALYSIS.md).

The RV32 prototype under `kernel/` targets **QEMU virt** and communicates through
its emulated UART. With Clang, LLD, llvm-objcopy and system QEMU available,
`make test` checks boot, serial I/O, scheduling and preemption, the timer, heap boundaries and
trap diagnostics. See [the kernel guide](kernel/README.md) for build options.

The Python analysis suite needs `cryptography` for channel, notification and
signature tests. Run it with `python3 -m unittest discover -s tests` from the
repository root.

Device identified through Gadgetbridge on November 14, 2026: Amazfit Bip 6,
firmware 4.6.0.3, hardware 0.135.23.0, deviceSource 10158337, product ID 155 and
product version 257. No writes were made to the watch.

## OTA catalog

`python3 ota_check.py` queries the public Amazfit endpoint for this variant,
using Zepp 10.9.0-play (151983), from versions 4.6.0.3 and 0, in regions
IT, US, PL, CN and RU. It requires Internet access. The parameters follow the
[Zelp](https://github.com/otaj/zelp/blob/master/lib/services/firmware_client.dart)
client; the [ZeppOS-DevicesList](https://github.com/melianmiko/ZeppOS-DevicesList/blob/main/zepp_devices.json)
catalog maps deviceSource 10158337 to productionId 240. The server responded with
productionSource 257. The two fields must not be assumed interchangeable without
further verification. In the recorded responses, no region offered an update
from 4.6.0.3; from 0, all offered 4.6.0.3 with `diffUpgradeFlag: false`. This does
not establish that the package is a complete flash dump or a recovery procedure.

Official package: [Amazfit download](https://huami-firmware-cdn.huami.com/10158337/fw_4.6.0.3_202609241131_c67028810ecb4084b4adc9f110f6c52d_watch%40mhs003_ota_sign.zip).
Local copy: `firmware/bip6-4.6.0.3.zip` (excluded from Git). Size: 118618487
bytes; MD5 `6bd12c8430b97faaba434127fbee7d37` matches the API response;
SHA-256 `ee06079610eaf9b4ffbe35c7a6ddc604ee2aba00c3a66d85101ed2a6556d6df4`.
CRC checks pass for all 12885 ZIP entries.

## Initial static observations

- `packageDiscription.json` lists platform `mhs003`, firmware 4.6.0.3,
  bootloader 2.0.6 and a bootloader update command. `META/fw_info` also lists
  recovery 2.3.1.
- `update-script` contains `mkfs("SYSTEM")` and extraction of `META/` and
  `filehash` onto the system filesystem. Do not run it on the device.
- The package contains `firmware_sign.bin`, `bootloader_sign.bin`,
  `recovery_sign.bin`, sensor hub firmware, resources, apps and activity models.
  Their names suggested signatures; the algorithm, actual enforcement and
  ability to boot modified code had not been established at this initial stage.
  See the linked reports for subsequent signature verification.
- `filehash` lists 12882 SHA-256 values: 12881 match; **META/res_info does not
  match** (expected `76b3f5426ff0b6a4843e430c4612de7f945504364fefbcd0d9101cf2d12f9107`,
  actual `56a3ea9f6d1242714e66665d97316ce1b01bdb9c0c9c85711870f9ca0a0898ee`).
  The expected value matches the hash of `META/build_info`. The cause and effect
  on the OTA process are unknown; matching the API checksum establishes neither
  cryptographic authenticity nor the manifest's internal validity.

## Initial next steps

Study headers, signatures, recovery/boot code, app formats and relationships
between the manifest and resources offline; look for mhs003 debug and recovery
documentation. Identify the components responsible for sensors, collection and
transmission before designing changes. No modified privacy image or verified
recovery method is available: removing resources does not establish that
tracking is disabled, and changing the OTA can make it unbootable. See
[PROGRESS.md](PROGRESS.md) for work completed after this initial assessment.
