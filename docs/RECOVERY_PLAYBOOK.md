# Pixel Watch 3 Recovery Playbook

> [!CAUTION]
> **Anti-Brick Rule:** Never run `fastboot flash`, `fastboot -w`, `fastboot erase`, `fastboot flashing unlock`, or `flash-all.sh` without explicit Gate approval and confirmed firmware/variant compatibility.

## 1. Human-Readable Emergency Recovery Cheat Sheet (Offline)

Keep this reference available even if the watch cannot boot Wear OS.

### A. Force Reboot / Enter Fastboot Mode (Hardware Gesture — No OS Required)
1. Place the watch on the **official 4-pin Pixel Watch 3 USB-C charging cradle** connected to the Linux host (battery ≥ 80% recommended).
2. Hold **both the Crown and the Side Button** simultaneously for ~15–20 seconds until the watch forces a reboot and displays the **Google `G` logo**.
3. The instant the **`G` logo** appears, **simultaneously tap and hold the upper-left and lower-right edges** of the circular display (keep holding/pressing crown if required by the bootloader revision) until the **Fastboot Mode** screen appears.
4. Confirm on host:
   ```bash
   fastboot devices -l
   ```

### B. Enter Stock Recovery Mode (from Fastboot)
1. On the Fastboot screen, use the **Side Button** to cycle menu options until **Recovery mode** is highlighted.
2. Press the **Crown** to select **Recovery mode**.
3. When the Android robot with **"No command"** appears: **hold the Crown**, then **swipe up** on the screen (and release) to reveal the Android Recovery menu.
4. Navigation inside Stock Recovery: swipe up/down or rotate/press side button to move; press **Crown** (or tap/swipe right depending on build) to select.

### C. Return to Normal Wear OS
- From **Fastboot Mode**: cycle to **Start**, press **Crown** (or run `fastboot -s "$SERIAL" reboot`).
- From **Stock Recovery**: select **Reboot system now**.
- After a **temporary RAM boot** (`fastboot boot`): the watch automatically reboots into stock Wear OS after 45 seconds (trial mode), or after a manual force reboot (hold Crown + Side Button ~20s).

### D. Recovery ADB Sideload Mode (Non-Destructive OTA Re-Apply / Rescue)
1. Enter **Stock Recovery** (Section B).
2. Select **Apply update from ADB**.
3. Verify on host: `adb devices -l` shows `<SERIAL> sideload`.
4. **Only after verifying exact family (`seluna` vs `solios`) and rollback compatibility (same or newer build/timestamp):**
   ```bash
   adb -s "$SERIAL" sideload /path/to/verified-matching-ota.zip
   ```

## 2. Pre-Operation Checklist (Required Before Any Gate C/D/E Action)

- [ ] Watch battery charged to **≥ 80%**.
- [ ] Official 4-pin USB-C data/charging cradle seated firmly on a reliable direct USB port (avoid unpowered hubs).
- [ ] Host workstation on AC power with automatic suspend disabled.
- [ ] Exact watch serial verified and bound via `-s "$SERIAL"` on every command.
- [ ] Exact physical board identified (`helios`, `sol`, `selene`, or `luna`) — not inferred from commercial name or photos.
- [ ] Stock Wear OS build ID, security patch, kernel release, and bootloader version recorded in `docs/DEVICE_PROFILE.md`.
- [ ] Manual Fastboot → Stock Recovery → Wear OS boot loop physically verified (**Gate B**).
- [ ] Matching stock restore package verified by SHA-256 and confirmed **not a downgrade** relative to installed build/bootloader.

## 3. Locally Verified Stock Packages (`CP3A.260905.002`)

Location: `build/pixel-watch3/first-boot/stock/` (excluded from Git via `.gitignore`).  
All 4 archives passed SHA-256 verification against `pixel-watch3/stock-cp3a.260905.002.sha256` on 2026-12-08.

| Archive | Type | Family / Boards | Bootloader / Patch | SHA-256 Status |
|---|---|---|---|---|
| `seluna-cp3a.260905.002-factory-f290bb74.zip` | Factory image | `seluna` (`selene`, `luna` — LTE) | `seluna-6.08-15857178` / `2026-08-05` | **VALID** |
| `seluna-ota-cp3a.260905.002-583cbf85.zip` | Full OTA (A/B) | `seluna` (`selene`, `luna` — LTE) | `CP3A.260905.002` (`15989242`) / `2026-08-05` | **VALID** |
| `solios-cp3a.260905.002-factory-a05af390.zip` | Factory image | `solios` (`helios`, `sol` — Wi-Fi) | `seluna-6.08-15857178` / `2026-08-05` | **VALID** |
| `solios-ota-cp3a.260905.002-24104714.zip` | Full OTA (A/B) | `solios` (`helios`, `sol` — Wi-Fi) | `CP3A.260905.002` (`15989242`) / `2026-08-05` | **VALID** |

### Important Distinctions
- **Full OTA zip:** Signed A/B `payload.bin` applicable via Stock Recovery `adb sideload` (even with a locked bootloader, provided timestamp/build is same or newer). Does not wipe userdata by itself.
- **Factory image zip:** Contains `bootloader-*.img`, `radio-*.img`, and `image-*.zip` for Fastboot restore (requires unlocked bootloader; `flash-all.sh` runs `fastboot -w update` which wipes userdata).
- **Not a full device backup:** Neither factory nor OTA images contain device-unique calibration, factory identity, persist, EFS/modemst, or sensor calibration partitions. Never erase or overwrite those partitions.

## 4. Compatibility Status Against Connected Device (`sol` / `solios`)

- **Connected watch variant:** **`sol`** (45 mm Wi-Fi/BT, SKU `GGE4J`, family **`solios`**)
- **Installed stock firmware:** **`CP2A.260603.001.S1`** (`incremental=15396605`, Android 17, Security Patch **`2026-06-05`**, Bootloader **`seluna-5.28-15165501`**, active slot **`b`**, `slot-unbootable:a=yes`).
- **Matching local stock packages (SHA-256 verified):**
  - Full OTA: `solios-ota-cp3a.260905.002-24104714.zip` (`CP3A.260905.002`, `incremental=15989242`, Security Patch **`2026-08-05`**)
  - Factory image: `solios-cp3a.260905.002-factory-a05af390.zip` (Bootloader **`seluna-6.08-15857178`**, Baseband `g5100-00388-260724-W-15940437`)
- **Rollback compatibility:** **FORWARD-COMPATIBLE (NOT A DOWNGRADE)** — `CP3A.260905.002` (`2026-08-05` / `15989242` / `seluna-6.08`) is strictly newer than installed `CP2A.260603.001.S1` (`2026-06-05` / `15396605` / `seluna-5.28`) for the exact `solios` (`sol`) family.
- **Do NOT use `seluna-*` archives** on this watch (`seluna` is LTE `selene`/`luna`; this watch is `solios` / `sol`).
- **Manual recovery verification (Gate B):** Watch is currently verified in Fastboot (`18d1:4ee0`, `is-userspace: no`); pending owner confirmation of entering Stock Recovery (`Recovery mode` → `No command` → Crown + swipe up) and returning to normal Wear OS (`Reboot system now`).
