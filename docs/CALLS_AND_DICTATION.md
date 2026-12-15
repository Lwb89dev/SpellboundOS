# Calls and dictation on the watch

Two features need the watch's own audio: answering a call and talking
through the watch, and dictating a reply to a notification. This page
describes how both are built and what is still unverified. Nothing here has
run on the watch yet (2026-12-14). The code builds, and the tests below pass
on the PC against fakes.

## Audio on demand (`audio_stack.go`, `tools/stock_agm_probe.c`)

The audio domain (modem online, ADSP modules, AGM) costs power and about
10 s to start, so it is not part of the autostart. `watchAudio.Ensure`
brings it up the first time a feature needs it:

1. Modem and shared memory modules, pd-mapper and rmtfs.
2. `diag h6-audio`.
3. The AGM loader.
4. A warm-up probe, because the first AGM graph after boot always fails.

A ringing call starts this in the background (`Warm`), so the audio is
ready by the time the owner answers.

Audio goes through the ARM32 helper `/stock-agm-probe` in its new mode,
`stream mic|call [rate]`. The helper opens the stock graphs and exchanges
48 kHz mono 16-bit PCM with the init over pipes (stdin to the speaker,
stdout from the microphone). It says `ready rx|tx <variant>` on stderr. Only
one stream runs at a time.

| Stream | Backend | Graph, tried in order (`SPELLBOUND_*_VARIANT` picks one) |
|---|---|---|
| Microphone | `TDM-LPAIF_RXTX-TX-PRIMARY` (the MCU mic: mixer `DMIC_MCU Sample Rate`=0, `DMIC_MCU On`=1) | Voice recognition (`0xB1000011` + `0xAD000017`), raw record, VoIP TX |
| Call microphone | same | VoIP TX with Fluence ECNS and echo reference, raw record |
| Call speaker | `CODEC_DMA-LPAIF_RXTX-RX-0` | Low-latency playback with RX bypass (the tone that was heard on 2026-12-10), VoIP RX |

The keys come from the stock `vendor.img` (the `sku_monaco` audio configs).
The image build must pass the new helper:
`build_initramfs.py … --stock-agm-probe build/pixel-watch3/gate-d-tools/stock-agm-probe-v67`.
The v66 helper has no `stream` mode.

## Dictation (`voice_dictation.go`, phone: `VoiceDictation.java`)

The watch has a microphone but no speech recogniser, so the phone does the
recognition.

1. Notification, then the reply action, then **Dictate**. The microphone
   opens (about 1 s when the audio is warm).
2. The audio is reduced to 16 kHz and coded as IMA ADPCM in 20 ms blocks of
   about 4 kB/s.
3. It is streamed over the encrypted BLE link:
   - `0x80` start: session, notification, action, rate, codec, language;
   - `0x81` data: session, sequence number, sample count, then the ADPCM block;
   - `0x82` end: reason 0 means done, 1 means cancelled.
4. Listening stops at the first of these:
   - the owner taps Done;
   - 1.6 s of silence after speech;
   - 8 s with no speech at all;
   - 30 s in total.
5. The phone feeds the audio to Android's `SpeechRecognizer` through a pipe
   (`EXTRA_AUDIO_SOURCE`, Android 13 or later):
   - it tries the on-device recogniser first;
   - it falls back to the phone's default recogniser (which may use the
     network) if the on-device one lacks the language;
   - the audio is kept for that second try.
6. The words come back in `0x83` frames:
   - flag bit 0 marks the final text;
   - flag bit 1 marks an error code (`no-match`, `speech-timeout`,
     `permission`, `unavailable`, `language`, `busy`).

   The watch shows the words as they arrive. The owner can then Send the
   text (as the quick reply `0x23`) or say it Again.

On the phone, dictation needs the **microphone permission**, because
Android checks it for the recogniser even when the audio comes from a
pipe. The app's Settings has a button to grant it. The companion service
adds the `microphone` foreground type when it starts in the foreground
with the permission. Android refuses that type to a service started from
the background (at boot, or on a reconnect), so the service falls back to
`connectedDevice` alone. In that case dictation may fail until the app is
opened once.

## Calls (`bt_classic.go`, `bt_l2cap.go`, `bt_rfcomm.go`, `bt_sdp.go`, `bt_hfp.go`, `call_audio.go`, `phone_calls.go`)

Android gives apps no access to call audio. The watch therefore becomes a
Bluetooth **hands-free unit**, like a car kit. It does this over Bluetooth
Classic, on the same BCM4381 that serves BLE and at the same address. The
host is pure Go on the HCI transport the BLE server already owns:

- **Setup:**
  - Class of Device "wearable, wrist watch";
  - Secure Simple Pairing and Secure Connections;
  - the CVSD voice setting `0x0060`;
  - Broadcom VSC `0xFC1C` to carry SCO over HCI instead of PCM.
- **When it answers:**
  - page scan only while a phone is paired;
  - inquiry scan only during the 3-minute pairing window.

  When the phone drops, the watch redials it after 5 s, then every 30 s,
  doubling to every 10 min.
- **Pairing:** numeric comparison. The watch shows "Does the phone show
  123 456?" and the owner confirms on both. The link key is sealed on disk
  (`bt/phone`, `secret_store.go`). Strangers are refused, both their
  connections and their pairing.
- **Profiles:**
  - L2CAP: basic mode;
  - an SDP server with a Hands-Free 1.7 record on RFCOMM 3, and an SDP client
    that finds the phone's Audio Gateway;
  - RFCOMM with credit flow control;
  - an HFP client: features CLI, remote volume and enhanced call status, CVSD
    only.

  The service-level connection runs `BRSF`, `CIND=?`, `CIND?`, `CMER`, then
  `CLIP` and `CMEE`. Call state comes from `+CIEV`. The number comes from
  `+CLIP`, or from `+CLCC` for a call that never rang on the watch.
- **Where the voice goes:**
  - A call answered **on the watch** (ATA) takes the voice to the watch. The
    phone opens the SCO link; if it has not done so after 3 s, the watch
    asks for it.
  - A call answered **on the phone** stays on the phone: the watch closes the
    SCO link that Android opens to the active hands-free device.
  - The ongoing-call screen can move the voice either way at any time.
- **The voice path:**
  1. SCO arrives as 8 kHz 16-bit packets over HCI.
  2. It is resampled ×6 and sent to the speaker stream.
  3. The microphone is resampled ÷6, and each received packet is answered
     with one of the same length (zeros when muted).
  4. The queue is capped at 120 ms to keep the delay short.

  The phone's volume (`+VGS`) sets the gain.

### Screens

- The incoming-call screen comes from Bluetooth alone: no app notification
  is needed, and the watch buzzes in the same rhythm. With hands-free up,
  Answer and Decline act through Bluetooth, so the voice comes to the
  watch. Without it they run the dialer's notification actions, as before.
- The ongoing-call screen shows the caller, the time, and where the voice
  is. It has buttons for volume −/+, mute, watch/phone, and hang up.
- Settings → Notifications → **Calls**:
  - an "On the watch" switch (`phone_calls` in the config; off by default);
  - the phone's state (Pair, Pairing…, Ready, Connecting, Not connected),
    which opens the pairing window when tapped;
  - Forget phone.
- The app's Settings has **Pair for calls**:
  1. It sends `0x84`, and the watch opens its pairing window.
  2. It drops the LE link, because Android would otherwise bond over LE to
     the same address.
  3. It finds the watch by inquiry and bonds over Classic.
  4. It reconnects the LE link.
- Console:
  - `calls status | on | off | pair | forget | answer | hangup`;
  - `calls audio watch|phone`.

## Tests (PC, against fakes)

- **Bluetooth stack:**
  - `bt_stack_test.go`:
    - the RFCOMM FCS against the spec vector (SABM `03 3F 01 1C`);
    - L2CAP and RFCOMM end to end between two stacks, with 27-byte ACL
      fragments, a 300-byte write, a refused channel, an unknown PSM and
      reassembly bounds;
    - SDP: finding an Audio Gateway through continuation states, the watch's
      own record, and junk requests;
    - HFP against a scripted phone: the service-level connection, ring,
      answer, active, hang-up, `+CLCC`, command timeout.
  - `bt_classic_test.go`, against a fake controller and a fake phone:
    - dial the bonded phone;
    - key, authentication, encryption;
    - SDP, then RFCOMM, then HFP up;
    - a call rings, is answered on the watch and becomes active;
    - the SCO link is accepted, the voice opens, and each packet is
      answered;
    - the call ends and the SCO link closes.

    Also: strangers refused; pairing by number, with the key sealed on disk
    and then forgotten.
- **Calls and audio:**
  - `phone_calls_test.go`: where the voice goes; mute and volume; nothing
    leaks into the next call.
  - `audio_dsp_test.go`: ADPCM round trip, plus a vector pinned on both
    sides (Go and `SpellboundFitSelfTest.java`); the anti-alias filter of
    the ÷3 decimator; the level of the ×6 interpolator.
- **Dictation:** `voice_dictation_test.go`, with a fake microphone:
  - the frame layout;
  - the end after silence;
  - partial and final text;
  - stale sessions ignored;
  - the phone finishing first;
  - errors, cancel, no microphone, no phone.

## Not verified, and the risks

- **The microphone graphs.** Neither has ever been opened on the watch:
  - the voice-recognition graph and the VoIP graphs may not be in this
    watch's ACDB (the helper falls back to raw record);
  - the MCU mic needs `mcu_mic_codec.ko`, which is loaded by `diag h6-audio`.
- **Echo.** Without the DSP echo canceller (the VoIP TX graph, if it fails
  to open), the caller will hear themselves through the speaker. The
  fallback is to mute the mic, or use the watch's speaker at a lower volume.
- **SCO over HCI.** It depends on `0xFC1C` being accepted by the BCM4381
  firmware: setup logs a warning if not. If the routing stays on PCM, no
  voice packets reach the host. The next step would then be the stock
  `MI2S-LPAIF_AUD-*-SECONDARY` path at 16 kHz.
- **Android.** Several behaviours are unverified:
  - bonding over Classic while the app normally uses LE at the same address;
  - which device Android makes active for calls;
  - whether it keeps routing calls to the watch when the watch closes SCO;
  - whether `SpeechRecognizer` accepts `EXTRA_AUDIO_SOURCE` on the owner's
    phone.
- **Power.** Page scan (every 1.28 s, 11.25 ms) adds an unknown share to the
  ~16 mA floor. The redial while the phone is away pages for ~5 s each
  time. Calls are therefore off by default.

## First session on the cradle

1. Build v67 with the new helper and RAM-boot it.
2. `audio` checks: `diag stock-runtime agm` twice (warm-up), then dictation
   from the notification screen with the phone app open. `sys log` shows
   which graph opened (`ready tx <variant>`).
3. `calls on`, then `calls status`: setup without warnings (VSC `0xFC1C`).
4. Pair from the app and confirm on both screens, then `calls status`:
   hands-free up.
5. Call the phone, answer on the watch, and listen. Check the echo and the
   level. Then move the voice to the phone and back.

### Result of the first session (2026-12-15, v67)

- Step 1: done; v67 is flashed to `boot_b`.
- Step 2: the microphone does **not** open. All three capture graphs fail
  at graph open (AGM -131, the DSP answers "failed"), with the backend at
  48 kHz and at 16 kHz. The graph keys are in the ACDB, so they are not the
  cause. The MCU is not either: the kernel's `mcu_mic_codec` asks it for the
  microphone itself, without errors ("No pending rec request but mic is
  already on" is only a note). See "Why the microphone does not open" below.
  Console tools:
  - `audio mic-test [seconds] [mic|call]` opens a stream without a phone
    and prints the level each second;
  - `audio helper-log` prints every line of the helper.
- Step 3: `calls on` sets up Bluetooth Classic without errors, `0xFC1C`
  included.
- Steps 4 and 5: not run (the phone needs the new APK).

### Why the microphone does not open (2026-12-15)

Measured with `diag gpr <opcode> <payload>`, which sends one raw command to
the DSP's graph manager, and graphs of a single module:

| Module opened alone | DSP answer |
|---|---|
| logger, splitter, converter, shared-memory write end point, I2S source | opened |
| **TDM source** (`0x700100F`) | refused, code 1 |
| **TDM sink** (`0x700100E`) | refused, code 1 |

So the rest of the capture graph, its keys, the sample rate and the kernel
mixer are not the cause: the DSP refuses every TDM end point. The speaker
does not use TDM, which is why it plays.

In the stock DSP firmware, the TDM module returns code 1 when its helper
thread does not start, and that thread needs a mailbox the DSP's sensor
domain creates at boot for its link with the MCU. The mailbox being absent
fits the measurement but has not been observed directly. Why it would be
absent is **unknown**. `diag h5-sensors --stream`, which uses the same link,
was followed by a reboot of the watch.

Tried without effect: running the stock `sscrpcd sensorspd` with a copy of the
sensor registry, and reading the DSP's own messages over DIAG on QRTR (the
control channel answers, the data channel stays silent). Both were removed.

Open ideas: an ADSP minidump, the MCU's own log (`/dev/nanohub_debug_log`),
and restarting the ADSP after the MCU is up.
