# Calls and dictation on the watch

Two features need the watch's own audio: answering a call and talking
through the watch, and dictating a reply to a notification. This page
describes how both are built and what is still unverified. The microphone, the
speaker and the echo canceller work on the watch (2026-12-15, flashed with
v70). Dictation works (2026-12-16), and a ringing call shows the contact's
name; answering one on the watch has not been confirmed.

## The audio domain (`audio_stack.go`, `tools/stock_agm_probe.c`)

The audio domain (modem online, ADSP modules, AGM) takes about 10 s to start.
Since v72 the last autostart step, `audio warm`, does it at boot, so dictation
only waits for the microphone graph (about 1 s). The microphone stays off
until a stream opens. What the idle DSP costs in standby is not measured yet.
If the boot step fails, `watchAudio.Ensure` tries again the first time a
feature needs audio. The steps:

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
`build_initramfs.py … --stock-agm-probe build/pixel-watch3/gate-d-tools/stock-agm-probe-v69`.
The v66 helper has no `stream` mode; v67 uses the wrong microphone keys.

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
5. The phone writes the text itself, when the app's speech model is installed
   (Settings → "Scarica il modello vocale", 416 MB, once): NVIDIA's Parakeet
   TDT 0.6B v3 through whisper.cpp, on the phone, no network. The text comes
   all at once. Silent audio is not given to it, because it would make words up.

   Without the model, the phone feeds the audio to Android's `SpeechRecognizer` through a pipe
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

**Why the app carries a recognizer.** GrapheneOS has none (2026-12-15), and
Transcribro, Sayboard and WhisperIME do not take audio from another app
(`EXTRA_AUDIO_SOURCE`). A phone with neither answers `no-model`, and the watch
says to get the model in the app.

**Why Parakeet (2026-12-16).** 27 Italian sentences by 10 readers
(Multilingual LibriSpeech, old literature and some Dante, so the numbers are
high for everybody), as recorded and after a simulation of the watch's path
(quiet voice, room noise, high-pass, gain, ADPCM). Word error rate:

| Model | Size | Clean | Watch path | Watch path, quieter voice |
|---|---|---|---|---|
| Whisper small q5_1 (v70) | 190 MB | 23.2% | 25.1% | 33.6% |
| Whisper small, beam search | 190 MB | 20.4% | 24.2% | not run |
| Parakeet v3 q4_k (used) | 416 MB | 12.6% | 15.1% | 22.2% |
| Parakeet v3 q8_0 | 669 MB | 11.3% | 15.6% | 21.0% |

On the Pixel 10 a sentence of 12–16 s takes 0.9–1.1 s once the model is in memory
(it loads in 0.7 s while the wearer speaks), against 4–5 s for Whisper. The decoder must run on
one thread (`SPEECH_THREADS` in `build_apk.py`). Real speech from the watch's
microphone has not been through this comparison.

**The light model (2026-12-29, not yet tried on a phone).** TinyASR (Apache 2.0) through its own
library in Rust, 34–41 MB for a group of languages. The app offers the one for its own language and
uses it when Parakeet is not installed, and always for Chinese and Japanese, which Parakeet does not
know. Word error rate on 152 Italian clips (107 FLEURS, 45 Multilingual LibriSpeech):

| Model | Download | Clean | Watch path | Watch path, quieter voice |
|---|---|---|---|---|
| Parakeet v3 q4_k | 416 MB | 6.7% | 6.8% | 7.4% |
| TinyASR en-es-it-pt | 34 MB | 9.2% | 9.8% | 10.9% |

With Android's recognizer, dictation needs the **microphone permission**, because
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
  already on" is only a note). Solved since: see "The microphone" below.
  Console tools:
  - `audio mic-test [seconds] [mic|call]` opens a stream without a phone
    and prints the level each second;
  - `audio helper-log` prints every line of the helper.
- Step 3: `calls on` sets up Bluetooth Classic without errors, `0xFC1C`
  included.
- Steps 4 and 5: not run (the phone needs the new APK).

### The microphone: why it stayed closed, and the fix (2026-12-15)

It opened for the first time on v69 (RAM boot). Three faults, all ours, sat
one behind the other:

1. **The DSP did not know which watch it was on.** At its boot the ADSP reads
   the board identity (platform 2, product 11) from shared memory item 134. On
   the stock system `modemsmem.ko` copies it there from `/chosen/plat`, early
   in the boot. SpellboundOS loaded that module only with the modem, after the
   ADSP: the item existed but held zeros. The DSP took the watch for an
   unsupported product and never started its link to the MCU (`wac`), whose
   mailbox the TDM module needs. Hence "refused, code 1" for every TDM end
   point. Fix: `modemsmem.ko` is in `stageH6ADSPBaseModules`
   (`TestADSPBaseModulesWriteBoardIdentity`).
2. **Two clocks on one bus.** The MCU clocks the I2S bus ("I2S passthrough
   requires master clock mode", says its firmware). In the stock calibration
   the TDM port of `HANDSETMIC`, which we used, always drives its own clock;
   the one of `SPEAKER_MIC` (`0xA3000001`) takes the external clock with one
   channel. With the wrong one the stream opened but was noise at full scale.
3. **No echo reference in calls.** AGM looks the echo graph up with the
   post-processing keys of the capture side, and these must repeat the device
   key, as `usecaseKvManager.xml` does. Without it the canceller did not open.

Measured on the watch, on the cradle:

| Check | Before | After |
|---|---|---|
| `wac AdspLinkTest -n 10` (stock tool, DSP–MCU link) | 0 of 10 | 10 of 10 |
| Quiet room, `audio mic-test` | refused, then noise at -5 dBFS | about -60 dBFS once the offset settles (1–2 s) |
| 1 kHz tone from the watch's speaker, raw graph | — | amplitude at 1 kHz 0.05 → 215, 1.3 kHz unchanged |
| Same tone, call graph with echo canceller | did not open | 0.3: the echo is about 57 dB lower |
| The watch's own motor | — | visible at 150–170 Hz |
| Time to open | — | 6.5 s the first time, 0.2 s after |

Not measured: a voice at arm's length, dictation through the phone, a real
call, and what the DSP–MCU link costs in standby.

#### How to look inside next time

- **The DSP's own messages.** The ADSP sends its debug text over DIAG on QRTR
  only after the host answers its "DIAG ID" request (control packet 33, one per
  protection domain) and sends the message masks again. An earlier reader here
  did not answer, and wrongly concluded that the channel was silent.
- **The MCU's own log.** Google's `mcu_mgmtd` (ambient APEX) prints it in plain
  text. It runs under the stock runtime with binderfs, a stand-in for the
  Android service calls, and the sockets `mcu_rpc`, `mcu_event`, `mcu_cwy_rpc`.
- **Shared memory.** There is no `/dev/mem`; a kprobe event with `@address`
  arguments reads kernel memory without a module.
- **Elsewhere.** AsteroidOS lists the microphone as working on the Pixel Watch 2
  (same MCU and ADSP design) by running the stock audio services in a container
  (<https://asteroidos.org/watches/aurora/>). We found no project for the
  Pixel Watch 3.
