# SpellboundOS progress

This log records completed work, evidence, and limitations. Dates refer to the
local work session. See [GOAL.md](GOAL.md) for the intended outcome and
[analysis/ANALYSIS.md](analysis/ANALYSIS.md) for detailed earlier findings.

Latest recorded state: see the most recent dated entry below and its `Next work` section.

## 2026-11-14 — acquisition and initial investigation

1. Identified the connected watch through Gadgetbridge as an Amazfit Bip 6,
   firmware 4.6.0.3, hardware 0.135.23.0. Queried the public OTA catalog and
   downloaded the official 4.6.0.3 archive. This is an OTA package, not a
   verified complete flash backup. Its SHA-256 is
   `ee06079610eaf9b4ffbe35c7a6ddc604ee2aba00c3a66d85101ed2a6556d6df4`.
2. Inventoried the archive, checked ZIP CRCs and compared its file-hash manifest.
   One mismatch was observed for `META/res_info`; its effect is unknown.
3. Scanned selected binaries and recorded candidate hardware strings. These
   names alone do not prove which parts are physically fitted or functional.
4. Investigated the bootloader offline with Ghidra under an explicitly
   hypothetical memory mapping. Observed a firmware verification path and
   independently checked ECDSA secp256k1 signatures for the firmware, recovery,
   and factory-test images. A boot bypass, unlock and recovery path remain
   unproven. No firmware was written to the watch.
5. Created an independently authored RV32 QEMU virt UART/echo prototype. It is
   not specific to the watch and does not implement Bluetooth or a complete OS.

## 2026-11-15 — project direction and reproducible signature analysis

1. Recorded the standalone OS and Android companion goal in [GOAL.md](GOAL.md).
   Preserved the existing MIT license and initial commit from the SpellboundOS
   GitHub repository. Initialized a local repository in the project directory;
   the unrelated Git repository in the parent directory was left untouched.
2. Verified offline that the OTA bootloader and sensor-hub image also validate
   with the public key found in the bootloader, using the same SHA-256 and
   secp256k1 `r || s` scheme as the three images above. This is a mathematical
   check against a key extracted from the same package, not independent
   authentication of the package, proof of runtime enforcement or a bypass.
3. Added `analysis_scripts/verify_ota_signatures.py` and the reproducible output
   [analysis/ota-signatures.json](analysis/ota-signatures.json). It reads the
   archive locally, reports hashes, verifies all five signatures, and checks
   that a modified payload is rejected. Generated-key tests cover valid,
   modified, wrong-key and short inputs. Install `cryptography` in a Python
   environment, then run:

   ```sh
   python analysis_scripts/verify_ota_signatures.py firmware/bip6-4.6.0.3.zip
   python -m unittest discover -s tests -p 'test_*.py' -v
   ```

4. Re-ran the generated-key signature tests and reproduced the JSON output.
   `make test` could not run the QEMU boot test because
   `qemu-system-riscv32` is not installed in the current environment.
5. Inspected the local Roadstr repository at commit
   `1a354ae11c928c625826396e91e8b5c75342def5`. Its Android foreground service
   builds navigation notifications using an instruction and distance. This is a
   potential integration surface, not an established API or an implemented
   SpellboundFit integration. A structured, versioned interface is still needed.

## 2026-11-15 — targeted peripheral-loader decompilation

1. Revisited the prior REA inventory and imported the OTA main firmware into
   Ghidra with a candidate RISC-V mapping. Stopped broad automatic analysis
   after excessive unmapped references, then manually seeded six candidate
   functions and decompiled them without whole-image analysis.
2. Traced the sensor-hub file path, chunked loading and `LCPU` header values,
   followed the candidate validation path to a matching embedded public key,
   and identified a candidate RTL8763 package loading path. The results, exact
   offsets, reproduction command and limitations are in
   [analysis/PERIPHERAL_LOADING.md](analysis/PERIPHERAL_LOADING.md).
   Undecoded custom instructions and unresolved calls prevent a complete driver
   or boot sequence. No device writes or runtime observation were performed.

## 2026-11-15 — integrity and peripheral interface investigation

1. Followed the sensor-hub image validation path to a digest initializer with
   the SHA-256 initial state and to an unresolved public-key operation; the
   separate offline ECDSA check remains the independent signature evidence.
2. Mapped candidate LSM6DSO reset, identification, callback and SPI-like
   transfer paths in the sensor-hub image, and followed the main image's
   RTL8763 send/receive paths into indirect transport callbacks. Findings,
   addresses, assumptions and reproduction instructions are recorded in
   [analysis/DRIVER_INTERFACES.md](analysis/DRIVER_INTERFACES.md). No device
   behavior, physical pinout or reusable working driver is claimed.
3. Added small, tested tools to inspect the observed image headers and find
   candidate RISC-V PC-relative references, plus reproducible JSON evidence.
   All six Python tests passed; JSON was reproduced from the OTA and binaries,
   and the documented Ghidra sensor command succeeded in a fresh project.
   Ghidra still cannot fully decode custom instructions. No hardware was written.

## 2026-11-15 — RTL8763 package prefix

1. Inspected the radio firmware member directly. Recorded its hash, four-byte
   prefix, 0x48-byte initial area, and 15 consecutive candidate 12-byte
   records starting at offset 0x48. These are literal observations; record
   meanings are still unverified. The detailed report and machine-readable
   inventory are [analysis/RADIO_PACKAGE.md](analysis/RADIO_PACKAGE.md) and
   [analysis/radio-package.json](analysis/radio-package.json).
2. Added `analysis_scripts/inspect_radio_package.py` with a synthetic-prefix
   test. All eight Python tests pass in the project analysis environment.
   The existing main-firmware decompilation shows an initial 0x48-byte read
   and a 0x200000 size bound, but custom instructions still obscure the parser.

## 2026-11-15 — AndeStar profile, radio transfer and signed archive

1. Re-imported selected functions with Ghidra's AndeStar v5 profile. Previously
   missing branch and bitfield semantics now produce coherent control flow.
   Recorded comparisons in [analysis/INSTRUCTION_PROFILE.md](analysis/INSTRUCTION_PROFILE.md).
2. Followed the radio package caller and table reader: recovered the bitmap
   count, 12-byte record reads, address and length fields, per-image 512-byte
   prefix skips and block-transfer paths. Carved 15 candidate images locally.
3. Corrected a checksum routine's inferred function signature and matched all
   256 lookup-table entries to reflected polynomial 0xA001. Added a separate
   bitwise checksum model and known-value/streaming tests.
4. Verified the OTA archive's own trailing ECDSA signature against the embedded
   public key, including rejection after a changed archive byte. Documented
   the HMZPSIGN trailer and its recovery-code reference in
   [analysis/OTA_ARCHIVE_SIGNATURE.md](analysis/OTA_ARCHIVE_SIGNATURE.md).
5. Inventoried all top-level OTA members by extension and hashed each binary,
   JavaScript member and nested archive. Added reproducible scripts for bulk
   analysis and local function exports. The archive includes resources,
   bytecode-like app containers, GNSS/radio images and other unclassified data;
   the native exports do not cover all of these.
6. All eleven Python tests pass. The new radio range inventory and archive
   signature checks were regenerated from local original bytes.

## 2026-11-15 — extended native corpus and board-facing paths

1. Completed the AndeStar batch for bootloader, recovery, sensor hub, factory
   firmware, main firmware and ramdump. The main image's first 300-second pass
   timed out; a continuation on the saved project completed with a larger budget.
2. Mapped and analyzed the radio package separately as candidate ARM Thumb code.
   Across these seven targets, 54,804 inferred functions were recognized and
   54,794 emitted pseudocode; ten did not complete. Warnings, unknown calls and
   inferred types remain, so this is not full behavioral coverage. The detailed
   metrics are in [analysis/decompilation-summary.json](analysis/decompilation-summary.json).
3. Followed touch and serial initialization in the larger corpus, finding the
   touch probe's expected 0xE622 identity and a radio serial configuration with
   value 115200. The LSM6DSO expected identity resolves to 0x6C. Findings are in
   [analysis/TOUCH_AND_SERIAL.md](analysis/TOUCH_AND_SERIAL.md).
4. Saved all vendor-derived exports locally under firmware/decompiled/ and all
   Ghidra databases under firmware/. Only tools, reports and metadata are public.
   The investigation scope and remaining formats are tracked in
   [analysis/DECOMPILATION_STATUS.md](analysis/DECOMPILATION_STATUS.md).

## 2026-11-15 — GNSS, touch, app containers, display and radio candidates

1. Inspected the `fw_gps.bin` GNSS container without execution: recorded its
   `AG3352B_V3.1.0` version string, the `55 aa aa 55` marker and five
   little-endian section lengths that, plus the 0x100 header, account for the
   whole file. Mapped the first region as candidate ARM Thumb at `0x04200000`,
   following its startup zero/copy helpers under a bounded, first-region-only
   import. Compared the two 49,152-byte touch payloads: they differ at only
   eight bytes and both carry `22 e6 e6 22` at 0x40, consistent with the main
   firmware's expected `0xE622` touch identity. Findings and reproduction are in
   [analysis/GNSS_AND_TOUCH_BLOBS.md](analysis/GNSS_AND_TOUCH_BLOBS.md) with
   machine-readable output in
   [analysis/gnss-inspection.json](analysis/gnss-inspection.json).
2. Parsed the `Application.bin` GAPP container and the packaged JavaScript as a
   QuickJS-v1-like format without executing it: atom tables and a bounded
   initial-function parser succeed across all 30 members, which share identical
   metadata (flags `0x0600`, stack size 5, 91-byte initial bytecode) and split
   28/2 by bytecode hash. See
   [analysis/APP_FORMATS.md](analysis/APP_FORMATS.md) and
   [analysis/app-format-summary.json](analysis/app-format-summary.json).
3. Followed candidate display and ambient-light paths in the main image:
   a three-byte display read (`0xda`/`0xdb`/`0xdc`), a `display0` driver
   registration, a `dev_stk31e60` light probe rejecting a register `0x3e` value
   other than `0xe0`, and a bulk-vs-targeted comparison showing a mis-inferred
   non-returning logger truncates control flow in the broad export. Recorded in
   [analysis/DISPLAY_AND_LIGHT.md](analysis/DISPLAY_AND_LIGHT.md).
4. Mapped the 15 carved radio images as candidate ARM Thumb at their loader
   record addresses and recovered startup-like copy/zero functions at two
   plausible Thumb starts. See
   [analysis/RADIO_NATIVE.md](analysis/RADIO_NATIVE.md).
5. Added independent, tested inspectors (`app_formats.py`, `gnss_inspect.py`)
   and reproduction helpers for the Ghidra passes. The GNSS and app-format JSON
   regenerate byte-for-byte from the original archive, the decompilation summary
   reproduces from local exports, and all Python tests pass except the
   signature suite, which needs `cryptography` installed. No device was written
   or queried; all vendor-derived exports stay under ignored `firmware/`.

## 2026-11-15 — JS runtime native ABI and BLE application protocol

1. Analyzed the shipped ZeppOS runtime `META/js_apps/framework.js`
   (`device-runtime-core v4.2.0-release.1`, API level 4.2) statically, without
   executing it. Mapped the native module boundary the runtime calls into —
   `hmApp`, `hmUI`, `hmFS`, `hmSetting`, `hmSensor`, `hmBle`, `hmMedia` — with
   every observed method, plus the `device:os.*` permission namespaces and the
   typed `hmFS.SysPro*` property store.
2. Recovered the BLE contract relevant to an Android companion: a 37-method
   GATT master-role surface (`mst*`), connection and transfer channels, and the
   framed message protocol above `ble.send` — a 16-byte little-endian header
   (`flag`, `version`, `type`, `port1`, `port2`, `appId`, `extra`) with a
   3584-byte payload cap, plus the invoke/close predicates and the
   pending→transferring→transferred/canceled file-transfer state machine.
3. Added `analysis_scripts/js_runtime_api.py` (a deterministic, non-executing
   inspector) with synthetic-fixture tests, the report
   [analysis/JS_RUNTIME_API.md](analysis/JS_RUNTIME_API.md) and reproducible
   output [analysis/js-runtime-api.json](analysis/js-runtime-api.json). The JSON
   regenerates byte-for-byte from the archive and all 23 Python tests pass
   (`cryptography` installed for the signature suite). This is the shipped API
   and its wire framing, not the native implementations behind each method.

## 2026-11-15 — GATT identifiers and the notification contract

1. Scanned the main firmware member for 128-bit GATT UUID strings and
   classified all 27: 14 Zepp/Huami custom (base `…-0009af100700`, including the
   `0x1530/1531/1532` firmware-update group), the four Apple ANCS and four Apple
   AMS UUIDs, the classic Serial Port Profile, and four unclassified custom
   UUIDs. The same set also appears in the factory-test image.
2. Established the device-side notification contract: against iOS the watch is
   an ANCS/AMS consumer (with an ANCS context carrying app_id/title/sub_title/
   message/date and positive/negative action labels, a subscribe state machine,
   stored peer address and a quick-reply asset); against the Zepp Android app it
   uses the Huami custom channel that carries the JS runtime's framed messages.
3. Added `analysis_scripts/ble_identifiers.py` with synthetic-input tests, the
   report [analysis/BLE_IDENTIFIERS.md](analysis/BLE_IDENTIFIERS.md) and
   reproducible [analysis/ble-identifiers.json](analysis/ble-identifiers.json).
   JSON regenerates deterministically; all 27 Python tests pass. This is a
   literal string inventory, not proof that a service is advertised or active,
   and the custom UUIDs and native handlers remain unresolved.

## 2026-11-15 — SoC subsystem architecture from symbol families

1. Inventoried embedded C symbol strings in the main firmware to sketch the
   subsystem structure. Found an rpmsg-lite inter-processor RPC layer (`zrpc`
   links and channels with checksummed packets and send/wait-reply), confirming
   a multi-core SoC whose sensor-hub and radio images are separate processors.
2. Mapped an audio DSP IPC command set (play/record/HFP/volume) and a 104-symbol
   `bx_core` dual-mode Bluetooth host: GAP (LE + classic inquiry/sniff), a GATT
   server (`register_service`/`send_notification`) serving the Huami services,
   and a GATT client the JS `ble.mst*` calls map onto. Classic profiles HFP,
   A2DP, AVRCP and RFCOMM/SPP are present, so the watch does call audio and media
   control over classic Bluetooth alongside the BLE data channel.
3. Added `analysis_scripts/firmware_symbols.py` with synthetic-input tests, the
   report [analysis/SYSTEM_ARCHITECTURE.md](analysis/SYSTEM_ARCHITECTURE.md) and
   reproducible [analysis/firmware-symbols.json](analysis/firmware-symbols.json).
   JSON regenerates deterministically; all 30 Python tests pass. These are
   log/assert symbol strings, not a call graph or an architecture spec.

## 2026-11-15 — candidate hardware profile and health capability surface

1. Inventoried `dev_<part>` driver names in the main image and resolved six
   candidate peripheral chips: Zinitix ZTW622 touch, Chipone ICNA3311 AMOLED
   driver, Sensortek STK31e60 light, Airoha AG3335 GNSS, and candidate Awinic
   AW32012 and CellWise CW6305 power parts. Four are corroborated by independent
   findings (0xE622 touch, the display read, the light probe, the GNSS
   container). The SoC tokens `AX861` (application processor) and
   `mhs003` (sensor hub) appear, consistent with an in-house multi-core Andes
   RISC-V design.
2. Counted a fixed health-metric vocabulary: heart rate/PPG, SpO2, HRV, stress,
   sleep, steps/distance/calories, PAI, VO2max, workout, plus weaker AFib, body
   temperature and ECG signals. This is the data surface a standalone OS must
   produce and the companion syncs.
3. Added `analysis_scripts/hardware_profile.py` with synthetic-input tests, the
   report [analysis/HARDWARE_PROFILE.md](analysis/HARDWARE_PROFILE.md) and
   reproducible [analysis/hardware-profile.json](analysis/hardware-profile.json).
   JSON regenerates deterministically; all 34 Python tests pass. Chip roles are
   candidate attributions from driver names, not a confirmed bill of materials.

## 2026-11-15 — app-loading contract and lifecycle model

1. Read the ten readable `META/js_watchfaces/*/*.js` bundles (unlike the minified
   runtime) and recovered the host contract a standalone OS must provide to load
   a ZeppOS app: the native-injected globals `__$$hmAppManager$$__`,
   `__$$app$$__` and `__$$module$$__`, the `DeviceRuntimeCore` entry points the
   apps construct (`App`, `WatchFace`, `WidgetFactory`, `HmDomApi`, `HmLogger`),
   and the lifecycle hooks `onInit`/`onCreate`/`onReady`/`onShow`/`onHide`/
   `onDestory`/`onError`/`onPageNotFound`/`onUnhandledRejection`.
2. Did not publish a runtime export count: the minified `framework.js` reuses the
   exports identifier as an ordinary parameter, so a reliable static export list
   cannot be scanned out. Only entry points the apps actually use are reported.
3. Added `analysis_scripts/app_model.py` with synthetic-fragment tests, the
   report [analysis/APP_MODEL.md](analysis/APP_MODEL.md) and reproducible
   [analysis/app-model.json](analysis/app-model.json). JSON regenerates
   deterministically; all 37 Python tests pass.

## 2026-11-15 — embedded engine identified as QuickJS 2020-07-05

1. Extracted the builtin atom blob (208 atoms, `JS_ATOM_END` 209) from the main
   firmware and compared it, together with the compiled `opcode_info[]` table,
   against nine official QuickJS releases. Only 2020-07-05 (non-bignum, default
   `CONFIG_ATOMICS`/`SHORT_OPCODES`) matches both: identical atoms and the full
   260-entry descriptor table byte-for-byte at member offset `0xb7e008`.
2. Confirmed independently from the 30 packaged app binaries: the debug
   filename atom reference implies the same `JS_ATOM_END` of 209, and the
   top-level function name is builtin atom 80, `<eval>`.
3. This explains the earlier 2020-01-19 reader crash (its opcode numbering
   diverges from the 55th descriptor) and means app bytecode can be read with
   the published 2020-07-05 format. Added `analysis_scripts/quickjs_fingerprint.py`
   (pure Python, nothing compiled or executed) with synthetic tests, the report
   [analysis/QUICKJS_ENGINE.md](analysis/QUICKJS_ENGINE.md) and
   [analysis/quickjs-fingerprint.json](analysis/quickjs-fingerprint.json).

## 2026-11-15 — complete app bytecode disassembly and the app sandbox

1. Wrote an independent Python reader and disassembler for the QuickJS
   2020-07-05 bytecode format. It takes builtin atoms and opcode sizes/formats
   from the firmware's own tables, and uses upstream opcode names only after
   the header's table is found byte-for-byte in the firmware.
2. All 30 app members (6 apps) parse completely with no unread bytes: 886
   functions and 75,570 instructions, all passing structural validation
   (exact tiling, branch targets on boundaries, in-range indices). The
   2020-01-19 and 2021-03-27 descriptor tables fail on all 30 as a negative
   control.
3. Recovered the runtime's `ProxySandbox` from `framework.js`: the 16-key app
   scope object, global aliases, hidden native names, the `Symbol.unscopables`
   allow-list (with `Promise` deliberately excluded), the always-true `has`
   trap and a global lockdown routine. Classified all 72 free variables the
   bytecode reads against it, and listed the 16 `@zos/` module specifiers the
   apps load. Their resolver is in neither `framework.js` nor the main image.
4. Added `analysis_scripts/qjs_bytecode.py` and a sandbox extractor in
   `app_model.py`, with synthetic tests, the report
   [analysis/APP_BYTECODE.md](analysis/APP_BYTECODE.md), an updated
   [analysis/APP_MODEL.md](analysis/APP_MODEL.md), and
   [analysis/app-bytecode-summary.json](analysis/app-bytecode-summary.json).
   Full listings stay under ignored `firmware/`. All 49 Python tests pass.
   A later pass added the 14 watchface bytecode members: 44/44 parse with no
   unread bytes (1,072 functions, 87,074 instructions).
   Running the upstream C reader on the vendor bytecode was not permitted in
   this session, so there is no C-side cross-check.

## 2026-11-15 — `@zos/*` API table and native bindings

1. Traced the `__$$R$$__` loader in `framework.js`: it walks an API object built
   from one declarative configuration of 25 modules. Each method entry gives
   its native binding (`{func:["hmApp","newAlarm"], …}`) or a JavaScript
   function, a permission code gated through `hmApp.queryPermission`, and the
   API version.
2. Extracted the table with a conservative JS-literal reader (nothing
   evaluated): 109 methods, 71 bound directly to 70 native targets (`hmApp` 35,
   `hmSetting` 25, `hmFS` 5, `timer` 3, `hmBle` 1, `hmUI` 1), 38 JavaScript
   wrappers, and seven modules reflected at runtime from six native objects
   (`hmUI`, `hmBle`, `hmMedia`, `hmCrypto`, `hmVAD`, `hmSysApi`). Recovered the
   29 sensor classes and the 24-code permission model, including one
   `data:user.hd.*` code per health data type.
3. Added `analysis_scripts/zos_api_table.py` with synthetic tests, the report
   [analysis/ZOS_API.md](analysis/ZOS_API.md) and
   [analysis/zos-api-table.json](analysis/zos-api-table.json). All 54 Python
   tests pass. The method lists of the reflected objects come from native
   registration code in the main image, which is the next target.

## 2026-11-15 — native JS binding tables

1. Found the QuickJS `JSCFunctionListEntry` tables in the main image: 86 runs
   (2,126 entries) that split into 168 tables, with 704 function entries on
   508 distinct C functions, 131 accessors and 1,204 integer constants. 437 of
   those functions already have a local decompiled export.
2. Read the embedded 752-byte bootstrap that imports 12 native C modules and
   assigns each to a global (`timer`, `hmApp`, `hmSetting`, `hmUI`, `hmSensor`,
   `hmFS`, `hmBle`, `hmMedia`, `hmSysApi`, `hmVAD`, `hmUtil`, `hmCrypto`), and
   took exact table lengths from the existing Ghidra exports. One function
   receives exactly 12 tables, one per module.
3. Cross-checked against `framework.js`: every native method it names exists in
   these tables except `hmApp.addSysPageListener`/`removeSysPageListener`. The
   method lists of the runtime-reflected modules are now known (`hmUI` 32,
   `hmBle` 50, `hmVAD` 13, `hmSysApi` 11, `hmCrypto` 3, `hmMedia` 2).
4. Added `analysis_scripts/js_cfunction_tables.py` with synthetic tests, the
   report [analysis/NATIVE_BINDINGS.md](analysis/NATIVE_BINDINGS.md) and
   [analysis/js-cfunction-tables.json](analysis/js-cfunction-tables.json). All
   60 Python tests pass. The pairing of each global name with its create
   function was observed by hand in `jssdk_runtime_init`, which the bulk export
   truncates after a call wrongly marked non-returning; it still needs a
   committed reproduction.

## 2026-11-15 — reproducible native module registration

1. Continued the last native-binding investigation by replacing the manual
   name-to-constructor observation with an independent inspector of the original
   OTA bytes. Recovered one contiguous 12-call registration sequence in
   `jssdk_runtime_init`, matched exactly to the embedded module bootstrap.
2. Reconstructed the initializer callback, export-table address and exact entry
   count from each constructor's bounded argument-setup sequences. All 12
   tables (242 entries), their contents and constructor callers match the prior
   Ghidra-derived inventory. This works without the previous temporary Ghidra
   installation or any local decompiled exports.
3. Added `analysis_scripts/js_module_registration.py`, ten synthetic-fixture
   tests, [analysis/JS_MODULE_REGISTRATION.md](analysis/JS_MODULE_REGISTRATION.md)
   and reproducible
   [analysis/js-module-registration.json](analysis/js-module-registration.json).
   All 70 Python tests pass with the existing signature dependencies loaded
   from the local package cache. The new inspector is standard-library-only.
   The report regenerates byte-for-byte; LLVM disassembly was inspected as a
   separate check of the registration chain and helper call sites.
4. The inspector validates bounded instruction patterns and table data, not
   whole-function reachability or runtime behavior. Helper roles and the image
   mapping remain inferred. No watch access or firmware execution was needed.

## 2026-11-15 — sensor class ownership and capability boundaries

1. Followed the `hmSensor` module constructor and initializer into the sensor
   dispatcher and common class registrar. Joined 28 explicit registration
   calls and sensor-ID assignments in local C exports with original 40-byte
   binary descriptors. Recovered 159 class-specific property entries, their
   nested constants, constructors and candidate cleanup callbacks, plus the
   seven shared sensor prototype entries.
2. Compared these registrations with the public sensor ID namespace: 36
   symbols represent 35 IDs (one spelling alias), of which seven lack a
   registration in the inspected dispatcher. A registered `glucose` class
   exposes record-management methods; it does not establish glucose-sensing
   hardware. No runtime capability or physical sensor is inferred from these
   API registrations alone.
3. Added `analysis_scripts/sensor_classes.py`, eight synthetic tests,
   [analysis/SENSOR_CLASSES.md](analysis/SENSOR_CLASSES.md) and reproducible
   [analysis/sensor-classes.json](analysis/sensor-classes.json), including hashes
   of consumed local C source texts. All 78 Python tests pass with the existing
   signature dependencies available, and the JSON regenerates byte-for-byte.
4. The BLE initializer directly installs the known 50-entry export table.
   Targeted LLVM disassembly of the missing sensor availability export shows
   a registry lookup plus an optional callback at state offset `0x40`; six
   registration functions explicitly assign such callbacks. Availability is
   therefore not necessarily a hardware probe. False non-returning logger
   calls still truncate the sensor factory and glucose-record wrappers.
   No firmware was executed and no device was accessed.

## 2026-11-15 — availability policy, compiler ABI and health backends

1. Inspected all six availability callbacks with local exports and bounded
   LLVM disassembly. Recovered app/service and authority gates, app-type
   exclusions and optional capability-table checks. The glucose callback is
   literally an unconditional true return. These policies are not a physical
   sensor inventory. Details are in
   [analysis/HEALTH_BACKENDS.md](analysis/HEALTH_BACKENDS.md).
2. Traced heart-rate and SpO2 getters into cached values and service wrappers,
   including the SpO2 event callback's accepted value range and cache updates.
   Logger truncation still blocks complete record/algorithm recovery.
3. Identified four alternate-return-register save/restore stub pairs. A bounded
   independent instruction interpreter verifies stack balance, saved-register
   restoration and argument/result preservation. The scan finds 3,961
   candidate save sites, 3,956 restore sites, and 2,064 corpus exports mentioning
   the helpers. These are candidate references, not a count of proven bugs.
   Concrete wrappers have incorrectly inferred void returns or arguments.
4. Added `analysis_scripts/riscv_save_restore.py`, six synthetic tests,
   [analysis/COMPILER_ABI.md](analysis/COMPILER_ABI.md) and reproducible
   [analysis/riscv-save-restore.json](analysis/riscv-save-restore.json). The
   interpreter models only the observed register-save instructions, not
   application code or hardware. The broad Ghidra corpus has not been repaired.

## 2026-11-15 — optical driver and startup RAM reconstruction

1. Found `dev_max8617x` in the sensor-hub member and traced its probe: expected
   register `0xff` value `0x46`, SPI-device lookup, power resources and IRQ setup.
   This identifies a driver family, not an exact fitted silicon suffix.
2. Reconstructed the sensor startup's two copy regions and one zero region.
   Initial board configuration names `sens_spi0_dev0`, `PPG_1V8`, `PPG_VLED`,
   logical IRQ GPIO 39 and a reset field of `0xffff`. The motion bus separately
   names `sens_spi1_dev0`. Probe fields include 8,000,000 and `0x801`;
   electrical modes, timing units and physical pins remain unverified.
3. Recovered six 48-byte optical-operation records and their shared/differing
   callbacks. Followed three-byte read/write register framing and a hibernate
   path. Added `analysis_scripts/sensorhub_memory.py`, synthetic memory tests,
   [analysis/PPG_AND_SENSOR_MEMORY.md](analysis/PPG_AND_SENSOR_MEMORY.md) and
   [analysis/sensorhub-memory.json](analysis/sensorhub-memory.json).

## 2026-11-15 — main RAM code and startup-aware analysis ELFs

1. Reconstructed four main-image copy records and two zero regions. One copy
   has a non-word-sized declaration and is rounded by the actual startup loop;
   another record is empty. Added regression coverage for both cases.
2. Established that code at `0x80c00000` and `0x80d32e00` is copied from bytes
   already in the OTA. Many previously unmapped `SUB_ram_80d...` references are
   therefore recoverable without an external ROM dump. The capability table
   starts zeroed and is not a static declaration of enabled hardware.
3. Added `analysis_scripts/main_memory.py` and `export_startup_elf.py`, a
   [mapping report](analysis/MAIN_MEMORY.md), reproducible
   [analysis/main-memory.json](analysis/main-memory.json) and local main/sensor
   ELF containers with startup destinations mapped. LLVM accepts the ELFs and
   disassembles a previously unmapped allocator-wrapper path at its runtime
   address. They are analysis artifacts under ignored `firmware/`, not
   installable images or recovered MPU configurations.
4. All 92 Python tests pass with the existing signature dependencies available.
   New JSON reports reproduce from the original OTA and local C corpus.
   No watch access, firmware installation or application-code execution was
   performed. See [analysis/RE_STATUS.md](analysis/RE_STATUS.md) for the current
   scope and unresolved completion criteria.

## 2026-11-15 — Ghidra restored and targeted ABI repair verified

1. Reacquired official Ghidra 12.1.2, checked its published SHA-256 before
   extraction, and kept installation/preferences/cache under `/tmp`. Imported
   the startup-aware main ELF into a fresh private project.
2. Added `DecompileWithAbi.java`: byte-hash-guarded program-local p-code fixups
   for all four verified save/restore pairs, restore-tail flow overrides and a
   returning logger. Imported firmware bytes are not patched. Twelve explicit
   targets decompile successfully; the broad corpus remains unchanged.
3. Recovered lost SpO2 arguments/output pointers, HR service inputs and the
   HR today-array loop. The formerly truncated glucose add-record body now
   shows an app-supplied numeric value converted to a float, passed through a
   record-service write, followed by cleanup and a change-event path.
4. Added [analysis/NATIVE_REPAIR.md](analysis/NATIVE_REPAIR.md),
   `summarize_native_repair.py` and
   [analysis/native-repair-summary.json](analysis/native-repair-summary.json).
   Across ten comparable old exports, nine false non-returning warnings and
   five fictitious save-result assignments disappear in this targeted pass.
   These diagnostics do not prove full correctness: inferred return types,
   unseeded callees and injection/unreachable-block warnings still need review.

## 2026-11-15 — optical FIFO and sensor IPC payloads

1. Committed the previous native-runtime, memory and sensor findings as
   `60f2983`. Original firmware and vendor-derived exports remain ignored.
2. Followed the optical IRQ through event kind 1, sensor-hub ID 6, the worker
   queue's command 5, and local/remote ownership routing. The local callback
   reaches the MAX8617X FIFO reader; the remote path emits sensor opcode `0x10`.
3. Recovered FIFO status/count guards, whole-frame reads, `08 80` SPI prefix,
   big-endian tagged sample words, signed low-20-bit values and the 1000-word
   software ring. Preserved the driver's exact weak frame-start test rather
   than inventing additional validation. The read path does not check the SPI
   transfer result before decoding; the host model assumes valid response bytes.
4. Inventoried eight ordered register tables (563 writes). Public evidence
   contains addresses/counts/hashes; full values stay under ignored firmware/.
   Recovered matching serializer/parser layouts for process opcode `0x10` and
   control opcodes 4/6/7, distinct from local queue structures and outer zrpc.
5. Added `ppg_fifo.py`, `sensor_ipc.py`, 13 synthetic tests,
   [analysis/PPG_FIFO_AND_IPC.md](analysis/PPG_FIFO_AND_IPC.md),
   [analysis/ppg-fifo.json](analysis/ppg-fifo.json) and
   [analysis/sensor-ipc.json](analysis/sensor-ipc.json). A fresh startup-aware
   Ghidra sensor pass corroborates the selected paths. All 105 Python tests
   pass with signature dependencies, and both reports regenerate exactly.
   No device access or writes were performed.

## 2026-11-15 — boot/recovery metadata and corrected reset boundary

1. Added structural parsing of the signed metadata: bootloader/recovery/ZIP
   use 48-byte metadata, while main/factory/hub use 64 bytes. The first size
   field matches each object's metadata offset; the second field has
   variant-specific differences and is not universally an image length.
   The archive's second field differs from summed ZIP sizes by 647 bytes;
   its exact scope remains unresolved. Existing ECDSA checks remain separate.
2. Extended the analysis ELF exporter to boot and recovery, reconstructing
   their two copy regions and one zero region, including rounded word copies.
   A fresh boot pass corroborates raw-recovery metadata/header validation and
   its enabled signature branch; no runtime enforcement or unlock is claimed.
3. Raw instructions prove reset helper `0x80c007b0` cannot normally return.
   Added `SeedBootFlow.java` with a terminal-loop byte guard. Corrected exports
   separate the reset wrapper from image handoff `0x80c0084a`, removing an
   apparent boot route created by false fallthrough.
4. Traced keyboard detection, boot environment updates and recovery UI paths.
   These are not a proven non-destructive debug path. Added
   [analysis/BOOT_RECOVERY_AND_METADATA.md](analysis/BOOT_RECOVERY_AND_METADATA.md),
   `signed_metadata.py`, reproducible [analysis/signed-metadata.json](analysis/signed-metadata.json)
   and five synthetic tests. All 110 Python tests pass with signature
   dependencies; no device access, boot-state changes or installation occurred.

## 2026-11-15 — native GATT registrations and transport ownership

1. Committed FIFO/IPC and boot/recovery work as `1d45591`, then continued with
   a separate ABI/logger-corrected native Bluetooth export set. The base GATT
   builder attempts eight services and 31 characteristic specs along its
   all-success branch; the prior broad export lost the last two services at a
   falsely non-returning log call.
2. Added an independent bounded inspector of explicit builder assignments,
   resolving UUID registry pointers from the original bytes. It preserves raw
   properties, permission/length fields and conditional descriptors. Qualified
   strings `2a4d11`/`2a4d21` normalize to wire UUID `2a4d`; raw instructions and
   AndeStar p-code confirm the conversion, while preserving both identifiers.
3. Traced native channel bindings for custom `0016`/`0017`, and established
   that custom `0022` is used by an RFCOMM BT_PORT registration. Corrected the
   earlier string-inventory report's overbroad GATT/phone-contract claims.
   The lower channel packet layer, JS framing, sensor IPC and authentication
   must still be connected and verified rather than assumed interchangeable.
4. Added `gatt_service_builder.py`, `InspectInstructions.java`, five synthetic
   tests, [analysis/GATT_REGISTRATION.md](analysis/GATT_REGISTRATION.md) and
   reproducible [analysis/gatt-service-builder.json](analysis/gatt-service-builder.json).
   All 115 Python tests pass with signature dependencies. The corrected Ghidra
   pass completed six targets; no Bluetooth or device interaction was performed.

## 2026-11-15 — native channel framing and crypto delegate

1. Continued from commit `776b393` with corrected native exports of packet
   parsing, serialization, TX/RX management and the authentication initializer.
   Recovered types 1–4, 5/11-byte data headers, fragmentation, ACK flags,
   sequence wrap and path-specific UUID routing. Preserved the confirmed
   six-byte-write/two-byte-read type-2 asymmetry and module u16-to-u8 conversion.
2. Connected authentication initialization to the 28-byte channel crypto
   delegate and its six key/counter/cipher callbacks. Traced session-byte XOR
   of all 16 key bytes, payload/counter/CRC framing, independent block calls,
   padding length and unsigned forward counter window. Pairing, key derivation,
   padding contents and vendor cipher interoperability remain open.
3. Verified every entry of the native CRC-32 table against polynomial
   `0xedb88320`, inspected custom indexing p-code and raw tail jumps, and fixed
   the inferred void return with a guarded analysis-only signature script.
   The corrected CRC pseudocode retains its accumulator update and return.
4. Added independently authored offline codec, bounded plaintext fragmentation/
   reassembly and pre-encryption-envelope helpers, 14 synthetic tests,
   [analysis/NATIVE_CHANNEL.md](analysis/NATIVE_CHANNEL.md), and reproducible
   [analysis/native-channel.json](analysis/native-channel.json). All 129 Python
   tests pass with signature dependencies. No Bluetooth/device interaction or
   device-secret extraction was performed.

## 2026-11-15 — authentication module, request layouts and key material

1. Documented the authentication component carried as native channel module
   `0x82` (controller `0x7035cb58`, dispatcher `0x7035be3e`). Recovered its
   request opcodes 0–11 with their fixed layouts, the little-endian API-level
   word whose low byte is the effective level, and the opcode-4 authorize mode.
2. Read the five public curve-parameter words from RAM and compared each with
   the sect163r2 parameters taken from the installed OpenSSL's explicit curve
   encoding; all five match. Modelled the observed post-processing after scalar
   multiplication: session key = persistent key XOR shared-point bytes 8..24,
   RX/TX counters from bytes 0..8, `Y` unused; and the
   `SHA-256(address || point)` cloud-binding digest.
3. Modelled the 144-byte persistent key store (eight 18-byte records: validity,
   app ID, 16-byte key) with first-free selection and later-duplicate
   invalidation, plus the eight auth-provider callbacks at `0x70f60f70`.
4. Completed the earlier in-progress `auth_session` work by adding the missing
   report [analysis/AUTH_SESSION.md](analysis/AUTH_SESSION.md) and wiring it into
   the status indexes. Confirmed `analysis/auth-session.json` regenerates from
   the archive and the reviewed exports, and that its ten tests pass. The full
   suite now passes 139 Python tests. No pairing, device-secret extraction or
   crypto execution was performed.

## 2026-11-15 — GAPP compiled UI tree decoded

1. Decoded the node tree inside Application.bin's LAYR, SCEN and ANIM sections,
   extending the earlier top-level RIFF/GAPP walk. Each node is a 4-byte tag, a
   u32 size and a body; a flat scan with size-containment validation recovers
   25,342 nodes nesting to depth 5, and the LAYR/SCEN forests pass an integrity
   check (siblings disjoint, children within parent).
2. Recovered the built-in UI model: 1,058 layers, 460 named screens (SCEN with
   INST instances), 34 animations with STEP keyframes, eight drawable primitive
   types (text/image/fill/circle/rectangle/canvas/gradient/poly), 102 event
   types (gre.press/touch/release/motion/gesture/keypress, scroll_change), and
   an ARGS property system with `${scope:path}` data bindings against app,
   layer, control and cell state.
3. Added `analysis_scripts/gapp_ui.py` with synthetic-GAPP tests (including a
   poisoned-string rejection), the report [analysis/GAPP_UI.md](analysis/GAPP_UI.md)
   and reproducible [analysis/gapp-ui.json](analysis/gapp-ui.json). JSON
   regenerates deterministically. The RATE/DAMR sections and exact header-field
   semantics remain open. Nothing was rendered.

## 2026-11-15 — GAPP container fully decoded, earlier counts corrected

1. Found and fixed two validation errors in the first GAPP tree decode: node
   bodies are padded to even length with a counted zero byte, so a last child
   ends one byte before its parent; and every LIST section ends with an 8-byte
   `LEND` marker that the last root abuts. The corrected parse recovers 37,261
   nodes (previously reported as 25,342), and all 14,295 `ARGS` candidates
   satisfy an exact key/value consumption check.
2. Decoded the remaining sections. APP header: format word, 390×450 and three
   counts that equal the decoded 461 screens, 1,049 layers and 35 animations
   exactly. RATE: five cubic-Bézier easing curves. DAMR: a 7,922-entry typed data
   model (key, value, change event) that consumes its section exactly and
   provides initial values for 275 of the 344 `${app:…}` paths. STEP: six-field
   keyframes whose easings all resolve. INST: all 1,437 instances name a layer.
3. Rewrote [analysis/GAPP_UI.md](analysis/GAPP_UI.md) with a correction note,
   regenerated [analysis/gapp-ui.json](analysis/gapp-ui.json) and extended the
   synthetic tests to eleven. The RIFF size at offset 4 remains unexplained;
   arithmetically it omits the ANIM and RATE chunks plus 2. Some header words
   remain uninterpreted. Nothing was rendered.

## 2026-11-15 — sports-peripheral client and the last custom BLE UUIDs

1. Classified the four custom 128-bit UUIDs left open in BLE_IDENTIFIERS.md by
   their use in the firmware. `7e78aa18`/`7e78aa19` are the Stryd sensor
   service and cadence-sensor measurement characteristic handled by the
   `bx_sport_peripheral` GATT client, alongside Running Speed and Cadence,
   Cycling Power, battery and Device Information. `cc353442`/`c551c36a` occupy
   the service and characteristic slots of the factory-test image's UUID table
   and are unreferenced strings in the main image (no data pointer, no
   `auipc`/`lui` address construction, no export reference).
2. Walked both images' UUID pointer tables (66 and 48 entries), reproduced the
   reviewed service and characteristic classifiers, and modelled the two
   20-byte Stryd measurement layouts (types `0x32`/`0x36`) read by handler
   `0x7039f5c2`; field meanings remain generic.
3. Added `analysis_scripts/sport_peripheral.py` with synthetic tests, the report
   [analysis/SPORT_PERIPHERAL.md](analysis/SPORT_PERIPHERAL.md),
   [analysis/sport-peripheral.json](analysis/sport-peripheral.json), and
   firmware-derived roles in `ble_identifiers.py` (regenerated
   [analysis/ble-identifiers.json](analysis/ble-identifiers.json); no UUID
   remains "custom"). No device was contacted.

## 2026-11-15 — package manifest mismatch explained

1. Verified the `filehash` manifest: 12,881 of 12,882 entries match, none is
   missing, and only `filehash`, `packageDiscription.json` and `update-script`
   are unlisted. Explained the one mismatch recorded since the first inventory:
   `META/res_info` is the build stamp (identical to `build_info`), the version,
   and the SHA-256 of `filehash` itself, which the package description also
   gives as `resourceHash`. The manifest lists the digest of the stamp alone, so
   `res_info` was completed after the manifest was written; the mismatch is by
   construction.
2. Verified `fw_info` sizes and CRC-32 for the firmware, bootloader and recovery
   images, and recorded the platform, bsdiff policy and update-script commands.
3. Corrected HARDWARE_PROFILE.md: the package declares platform `mhs003`, so
   `mhs003` names the platform rather than the sensor-hub processor as stated in
   the earlier entry above.
4. Added `analysis_scripts/package_manifest.py` with synthetic-package tests
   (including tamper detection), the report
   [analysis/PACKAGE_MANIFEST.md](analysis/PACKAGE_MANIFEST.md) and
   [analysis/package-manifest.json](analysis/package-manifest.json). Nothing
   was installed.

## 2026-11-15 — finish Claude's QuickJS cross-check

1. Resumed at commit `6c162f8` with Claude's uncommitted cross-check script and
   JSON. Reused the locally available official QuickJS 2020-07-05 source only
   after rechecking its release tarball SHA-256.
2. Added an independently authored, bounded C reader harness and rebuilt it.
   All 44 bytecode members parse; all nine compared header fields agree for
   1,072 functions. Both readers produce fingerprint
   `2ee208e798e155d899f37f75b6ad8ccc5a8b5513281b8b294db7b155c66da88d`.
   Python additionally verifies complete consumption; the upstream C API does
   not expose its cursor, so C acceptance alone is not an EOF check.
3. Hardened result validation for missing/extra members, malformed records and
   broken function indices, added four tests and
   [analysis/QJS_CROSSCHECK.md](analysis/QJS_CROSSCHECK.md). The report reproduces
   exactly. All 165 Python tests pass with signature dependencies; packaged
   bytecode was parsed and never evaluated.

## 2026-11-15 — first live phone/Gadgetbridge/Bip 6 session

1. Used the user's USB-connected SM-S921B (Android 17/SDK 37), with Gadgetbridge
   2026.11.1. The app initially showed the already-associated Bip 6 disconnected;
   reconnected it through the existing card and observed authentication and
   initialization complete. ADB is access to the phone, not watch shell/flash.
2. Collected 19 logged characteristic UUID/property specs, all matching the
   static builder, MTU 247 and an announcement of 62 Zepp OS application
   services. These layers/counts are separate; the 12 unlogged static specs
   must not be called absent from the actual watch.
3. Temporarily enabled app file logging, captured one normal reconnect, then
   restored logging off and deleted the generated phone log/UI file after
   copying. The association remains connected. Raw captures, including a
   session key printed by Gadgetbridge, stay under ignored firmware/ with
   directory/file modes 0700/0600; only allowlisted metadata is committed.
4. Verified 114 native packets and 103 complete transfers, including 69
   encrypted transfers with AES-128 ECB, all-byte session-key XOR, exact sizes
   and CRC-32. All 67 subsequent encrypted counters are exact successors.
   Confirmed module `0x82`, API 2/mode 2, the session-key challenge proof and
   successful authorization reply. First counters, ECDH generation, persistent
   key provisioning and fresh pairing remain outside this check.
5. Clarified client/server receive directions with two new corrected native
   exports. Added `gadgetbridge_session.py`, `verify_gadgetbridge_channel.py`,
   eight synthetic tests, [analysis/LIVE_GADGETBRIDGE.md](analysis/LIVE_GADGETBRIDGE.md),
   [analysis/gadgetbridge-session.json](analysis/gadgetbridge-session.json) and
   [analysis/gadgetbridge-channel-verification.json](analysis/gadgetbridge-channel-verification.json).
   All 173 Python tests pass; both live reports regenerate exactly. Normal
   Gadgetbridge initialization sent protocol/configuration writes; no firmware,
   recovery, boot or flash-backup operation was attempted.

## 2026-11-15 — all 62 announced modules and selected application payloads

1. Reassembled the module-0 announcement from the private native capture,
   matched it to the decoded log and 62 Gadgetbridge classifications, and
   recovered its exact opcode-4/count/u16-ID/encryption-byte layout. The native
   opcode-3 dispatcher independently corroborates the serializer.
2. Re-exported 46 original registrar callers with ABI/logger corrections. Raw
   call candidates found 14 additional caller paths absent from the old C
   reference search. A separate dynamic registrar supplies world clocks.
   The resulting 61 initializer exports contain 63 candidate descriptors;
   all 62 announced modules match, with no encryption-policy mismatch. One
   assistant branch describes unannounced module `0x10`.
3. Guarded original LI+SH bytes resolve three misleading CSR-symbol/pointer
   expressions as u16 scalar prefixes. The inspector preserves unknown bytes
   and separately labels three source-hash-guarded, reviewed assistant branches.
4. Followed notification (`0x1e`), phone (`0x0b`) and maps (`0x46`) dispatchers.
   Added host-only models for notification opcode 3, phone pairing/settings
   and map-download task opcode 5. Phone pairing and map download must not be
   mistaken for demonstrated call controls or turn-by-turn navigation.
5. Added `application_services.py`, `application_payloads.py`, 16 synthetic
   tests, [analysis/APPLICATION_SERVICES.md](analysis/APPLICATION_SERVICES.md)
   and reproducible module/payload JSON reports. All 189 Python tests pass with
   signature dependencies. Reused the existing private capture; no phone/watch
   interaction, pairing, notification delivery or download was performed.

## 2026-11-15 — notification reverse messages and controlled live test

1. Followed the corrected notification dump helper and identified app ID,
   title, message, app name, category-3 phone number, reply availability and
   flag offsets. Reconstructed the eight-slot Android notification API table,
   separately from the adjacent iOS interface, and followed text-reply, image
   request and control-action serializers. Call UI hangup/ignore use actions
   1/2; only action 3 includes the notification ID. No call or SMS was executed.
2. Used Gadgetbridge's notification diagnostic once with a synthetic title/body.
   The five native transfers include three encrypted notification-service
   messages. The 158-byte opcode-3 payload exactly matches the expected app ID,
   title, body and app name, with no trailing bytes. The watch requests its app
   logo at format 5/128×128; the client completes the icon transfer and replies
   with status 1. Notification rendering and watch interactions were not observed.
3. Reused the continuing connection's session key in memory from the earlier
   private capture. The empty new file log was not treated as evidence; the
   controlled Logcat window supplies the packets. Restored logging off and the
   original diagnostic title, removed temporary phone files and verified the
   watch remains connected. Raw captures stay ignored, with modes 0700/0600.
4. Read two clean Roadstr source files at commit `1a354ae`: instruction maps to
   Android title and distance to body, channel `roadstr_navigation`, ID 42 and
   a 3000 ms distance-update throttle. This is a candidate input surface, not
   an implemented Roadstr/watch integration or proof of an active installed build.
5. Added `notification_protocol.py`, a verified-transfer observer, eight tests,
   [analysis/NOTIFICATION_ACTIONS_AND_ROADSTR.md](analysis/NOTIFICATION_ACTIONS_AND_ROADSTR.md)
   and reproducible [analysis/notification-protocol.json](analysis/notification-protocol.json).
   All 197 Python tests pass with signature/cipher dependencies. The earlier
   native capture report remains byte-identical; public results exclude keys,
   counter values, notification IDs and message contents.

## 2026-11-15 — native notification queue, store and screen request

1. Regenerated selected paths with startup-aware mappings, save/restore fixups
   and returning logger. Initializer `0x7020df76` registers the concrete Android
   message and call listeners. Followed the legacy message consumer's owned
   36-byte asynchronous payload to the add/modify/remove worker and UID lookup.
2. Mapped the 112-byte ordinary records, 400-slot capacity, first-twenty
   per-app eviction rule, clock-rollback clearing and conditional expiration.
   Checked comparison arguments, priority/tie ordering and insertion in raw
   instructions. The internal 400 slots differ from the wire-advertised 100.
   Storage discriminator `+0x12` is distinct from normalized category/type
   `+0x24`; its value-2 branch still has unresolved tail-call/stack analysis.
3. Followed the three-slot subscriber registry and its adapter, then the
   standard alert gates, `NotifyResMgr`, event queue and final request for
   `NotificationNotifyScreen`. Documented concrete exclusions and override
   points without claiming a resource grant, observed rendering or a complete
   rich/sticky notification implementation.
4. Added `notification_pipeline.py`, seven synthetic tests, reproducible
   [analysis/notification-pipeline.json](analysis/notification-pipeline.json)
   and [analysis/NOTIFICATION_PIPELINE.md](analysis/NOTIFICATION_PIPELINE.md).
   All 204 Python tests pass with signature/cipher dependencies. Public output
   contains metadata and evidence hashes only. This pass was entirely offline;
   no phone/watch interaction or firmware write was performed.

## 2026-11-16 — sensor zrpc packet framing and CRC

1. Connected sensor send wrapper `0x80f94c0a` to zrpc sender `0x80f9de06`
   and compared its header construction with main sender `0x704ea184`.
   Local node IDs are 2 and 1 respectively; recovered the separate 16-byte
   data header, 8-byte ACK and 8-byte link envelope. Destination/link selection
   and active device routing remain unverified.
2. Matched all 256 generated reflected-`0xa001` CRC table entries on both
   processors and checked the main CRC loop/header stores in LLVM instructions.
   Recorded fragment descriptor fields, 14-bit chunk sequences, session ACK
   lookup and rpmsg allocation/send/release wrapper targets.
3. Added a bounded independent packet codec, eight synthetic tests and
   [analysis/ZRPC_PACKETS.md](analysis/ZRPC_PACKETS.md) with reproducible
   [analysis/zrpc-packets.json](analysis/zrpc-packets.json). All 212 Python
   tests pass with signature/cipher dependencies. The codec does not emulate
   native fragmentation/retries or run a shared-memory/rpmsg transport.
4. Preserved unresolved AndeStar bit branches explicitly: broad pseudocode
   contains impossible mask comparisons and LLVM leaves those instructions
   undecoded. The temporary Ghidra installation was absent; no corrected fresh
   export is claimed. This pass was offline and performed no device access.

## 2026-11-16 — AndeStar bit-branch defect and rpmsg pools

1. Compared the pinned Ghidra 12.1.2 definition with Renode's independent
   implementation. Ghidra's `bbs` predicate compares the masked result with 1,
   losing taken branches at bit indices above zero. Added a bounded independent
   decoder for RV32 bit/constant branches, with explicit instruction addresses.
   No patched Ghidra export or full corpus audit is claimed.
2. Recovered selected CRC, ACK and fragment branches. Packed-state bit 1 means
   more fragments. Raw sender instructions leave a potential exact-multiple
   termination defect; caller constraints and device behavior remain unknown.
3. Matched three rpmsg pool records on main and sensor hub, calculated their
   sizes and non-overlapping extents below sensor initialized RAM. Physical
   memory/cache behavior, active endpoints and vrings remain open.
4. Added `zrpc_control_flow.py`, five tests, reproducible
   [analysis/zrpc-control-flow.json](analysis/zrpc-control-flow.json) and
   [analysis/ZRPC_BRANCHES_AND_MEMORY.md](analysis/ZRPC_BRANCHES_AND_MEMORY.md).
   All 217 Python tests pass with signature/cipher dependencies. External source
   snapshots remain ignored; no device access or firmware writes occurred.

## 2026-11-16 — consecutive corrected-native, rpmsg and fragment blocks

1. Reacquired official Ghidra 12.1.2 with its published archive hash. Added
   `repair_ghidra_bbs.py`, applied its guarded/idempotent predicate correction
   in the temporary installation and rebuilt Sleigh. A fresh startup-aware
   main project produced 36 targets with ABI/logger fixes in three passes.
   New exports confirm the CRC/more-fragments branches; original groups remain
   intact and a full corpus/sensor regeneration is not claimed.
2. Recovered six queue layouts across the three pools, inverse master/remote
   TX/RX roles, conditional endpoint 0/1 selection, lower 16-byte header and
   descriptor-token ownership. Callback return 1 retains a receive buffer;
   other returns release it. Channel bit 2 selects priority queue 2. Reviewed
   ordering hooks do not establish complete data-cache/coherency behavior.
3. Added `rpmsg_layout.py` and `zrpc_fragments.py`: bounded packet/layout and
   stock chunk-production models, plus a stricter host reassembler. Synthetic
   nonmultiple chunks complete; the stock exact-multiple case stays pending.
   Corrected native ACK RX signals a matching session without inspecting its
   status byte in that branch; receipt alone does not prove app processing.
4. Added eight tests and reproducible
   [analysis/rpmsg-layout.json](analysis/rpmsg-layout.json), documented in
   [analysis/RPMSG_NATIVE_AND_FRAGMENTS.md](analysis/RPMSG_NATIVE_AND_FRAGMENTS.md).
   All 225 Python tests pass with signature/cipher dependencies. The BBS repair
   was also checked for exact-source acceptance, idempotence and rejection of
   altered input. Device-derived code/tool evidence remains ignored. No device
   access, firmware writing or phone configuration change occurred.

## 2026-11-16 — interrupt, volatile MMIO and synchronization blocks

1. Followed queue ID plus one through notify, IRQ 16, token-minus-one lookup
   and callback dispatch. Recovered role-dependent send/receive register pairs,
   echo acknowledgement and the role-0 exception sentinel. Fresh sensor
   exports corroborate the main register/token/wake paths and role-predicate
   instruction bytes. No live interrupt or register was accessed.
2. Found missing/transformed I/O effects caused by nonvolatile MMIO metadata.
   Added guarded `MarkIpcMmio.java`, restored transient wake configuration and
   exception acknowledgement, and preserved old baseline exports. Main passes
   emitted 24 baseline and 26 volatile targets; a fresh sensor pass emitted ten
   targets with the new logger-only exporter. Retained the verified corrected
   Ghidra installation/archive under ignored `firmware/tools/` for later work.
3. Modeled bounded token routes, external IRQ-bank arithmetic, nested IRQ
   reference counts, queue notification suppression and timer rollover. Raw
   bytes confirm three `fence.i` hooks; full data-cache/coherency and physical
   timer units remain unresolved. Timeout can occur after a register write,
   so it does not prove that no notification was published.
4. Added nine tests and reproducible
   [analysis/ipc-doorbell.json](analysis/ipc-doorbell.json), fingerprinting 38
   selected exports, plus [analysis/IPC_DOORBELL_AND_MMIO.md](analysis/IPC_DOORBELL_AND_MMIO.md).
   All 234 Python tests pass with signature/cipher dependencies. Device code,
   databases and tool files remain ignored; no firmware/phone changes occurred.

## 2026-11-16 — wide clock, cache primitives and transfer-contract blocks

1. Added guarded `SeedClockCache.java` to mark CSR/clock registers volatile,
   restore selected 64-bit return/argument pairs and use the compiler's default
   convention. Recovered stable high/low/high counter readers and nominal CPU
   frequency/divider formulas. The timer's wide arithmetic helper still has
   unsupported encodings, so physical timeout units are not claimed closed.
2. Recovered cache commands 0/1/2/6 with independent labels from the pinned
   Zephyr v4.2.0 Andes driver. Confirmed the signed range-address guard skips
   all three shared-memory pool bases, preserved separate startup enable writes,
   and followed selected transfer setup/completion callers. Software skipping
   does not establish physical cacheability, aliases or coherency.
3. Added `clock_cache.py`, nine host tests and reproducible
   [analysis/clock-cache.json](analysis/clock-cache.json), fingerprinting 20
   selected exports. Detailed findings and limits are in
   [analysis/CLOCK_AND_CACHE_CONTRACTS.md](analysis/CLOCK_AND_CACHE_CONTRACTS.md).
   All 243 Python tests pass with signature/cipher dependencies. Vendor-derived
   exports and the reference source remain ignored; no device access or
   firmware, clock, cache or phone configuration change occurred.

## 2026-11-16 — DSP semantics, native arithmetic execution and timeout scale

1. Identified all five previously undecoded sites in the wide timer helper:
   four Andes opcode-0x7f `pkbb16` instructions and one `maddr32`. Added a
   guarded, idempotent local RV32 SLEIGH extension preserving the earlier BBS
   fix, recompiled it and regenerated the helper/reader/selected IPC caller
   into a separate ignored export directory. Opcode references and exact
   tool/source/image hashes are recorded; broader DSP support remains open.
2. Executed the actual helper as corrected SLEIGH p-code against Java's unsigned
   division oracle: 52,294 nonzero-divisor cases and 200 complete synthetic
   reader calls pass, totaling 2,213,837 instruction steps, at most 80 per call.
   Every DSP site executes. Unvisited instructions/conditional edges are
   reported; this is bounded host validation, not exhaustive or silicon proof.
3. Established `floor(raw_unsigned_64/1000)` for the selected reader. The IPC
   limit of 1000 uses separately converted snapshots, so the first numeric
   threshold occurs after 999,001–1,000,000 raw ticks without raw rollover.
   Added phase-aware models and nine tests, including all 1000 initial phases,
   source-repair guards and wrap boundaries. Physical timer frequency, live
   poll duration and shared-memory coherency remain open. No device changes.
4. Added [analysis/TIMER_ARITHMETIC.md](analysis/TIMER_ARITHMETIC.md) and
   reproducible [analysis/timer-arithmetic.json](analysis/timer-arithmetic.json).
   All 252 Python tests pass with signature/cipher dependencies; the public
   report reproduces byte-for-byte. Firmware, vendor-derived exports, tool
   sources and Ghidra databases remain ignored.

## 2026-11-16 — periodic timer, suspension and optical SPI blocks

1. Followed main and sensor periodic setup/interrupt paths. Recovered distinct
   raw intervals (1000 versus 33), compare-store ordering, saved next-deadline
   advancement, initial callback-table entry 7 and unconditional re-enabling
   of `mie` bit 7. Guarded metadata seeding preserves CSR effects and explicit
   debug/IRQ/scheduler boundaries. Native host execution passes 13 setup and
   26 interrupt-prefix cases per processor, before scheduler/registration calls.
   Also followed native trap dispatch: 16-byte callback records, pointer at +0
   and argument at +4; three native dispatch cases pass per processor.
2. Recovered identical main/sensor low/high/low/high readers at a second
   counter bank (`0x910012f8`/`0x910012fc`), restored its volatile window and
   wide signatures, and passed three native retry/read-order/result cases per
   processor. Followed 32768/1000 suspension conversions and preserved their
   integer-width behavior. Selected resume paths write the raw timer itself;
   continuity across power states and physical oscillator frequency remain
   unverified. Report: [analysis/RTOS_TIMER_AND_SUSPEND.md](analysis/RTOS_TIMER_AND_SUSPEND.md),
   with reproducible [analysis/rtos-timer.json](analysis/rtos-timer.json).
3. Followed optical `sens_spi0_dev0` through controller/chip-select records,
   bus operation adapters and polling HAL. Recovered forced width field 8,
   `flags & 6` collapse to control bits 0/3, source/divider/gating formulas,
   four-/five-argument forwarding and layered error conversion. Strict SPI
   timeout checking occurs after data movement; it can follow the final byte.
   Distinguished the probe's cycle busy wait from the RTOS retry delay.
   Eleven native configuration cases and 12 forwarding/return cases pass;
   HAL return values are supplied synthetically, with no live bus execution.
   Report: [analysis/OPTICAL_SPI_AND_TIMING.md](analysis/OPTICAL_SPI_AND_TIMING.md),
   with reproducible [analysis/optical-spi.json](analysis/optical-spi.json).
4. Added 20 meaningful host tests: all 272 Python tests pass with cipher/
   signature dependencies. Across these blocks, 113 new native cases pass.
   Public reports fingerprint 39 corrected exports and private validation
   reports; vendor-derived code, images, databases and tools remain ignored.
   No watch/phone configuration or firmware change occurred.

## 2026-11-16 — SPI ownership, references and integrated register transactions

1. Followed public transmit/full-duplex calls through bus take/release and
   device operations. Confirmed discarded mutex/release outcomes, immediate
   release after selected failures, and deferred release in the generic DMA
   success branch. The complete initial optical bus table has four null
   trailing slots, including every recovered DMA operation/registration slot;
   the reviewed optical binding supplies polling, not a DMA implementation.
   Native completion cases confirm current-flag lookup, release-before-user
   callback, and repeated callback effects without a latch in that body.
2. Followed actual chip-select adapters to separate full-word GPIO stores at
   bank offsets `+0x14`/`+0x10`, mask `0x200`. Recovered the 16-bit resource
   reference field and callback conditions, including increment wrap and
   repeated disable-at-zero behavior. Forty-eight native invocations pass
   across transfer, completion, chip-select and reference paths; mutex,
   operation, critical-section and resource/user outcomes are synthetic.
3. Executed the actual register wrappers, bus/CS adapters and polling HAL
   together with synthetic peripheral status/data and timestamps. Thirteen
   native cases verify exact TX bytes, RX/timestamp counts, result/output,
   event order and ABI preservation. A final-byte timeout leaves the caller's
   output unchanged even after all RX bytes are read. An absent operation or
   unconfigured DMA slot can return zero without a transfer and copy the local
   dummy byte. The tests neither measure a chip ID nor execute a physical bus.
4. Added 15 host tests: all 287 Python tests pass with signature/cipher
   dependencies. Across these blocks, 61 new native invocations pass.
   [analysis/SPI_OWNERSHIP_AND_COMPLETION.md](analysis/SPI_OWNERSHIP_AND_COMPLETION.md)
   and [analysis/SPI_REGISTER_NATIVE_EXECUTION.md](analysis/SPI_REGISTER_NATIVE_EXECUTION.md)
   describe the contracts and limits. Reproducible
   [analysis/spi-ownership.json](analysis/spi-ownership.json) fingerprints 17
   selected exports, complete initial tables, instruction ranges and private
   validation reports. Vendor-derived code/images/tools/databases remain
   ignored; no phone/watch configuration or firmware change occurred.

## 2026-11-16 — native FIFO faults, recovery notification and sample primitives

1. Restored the FIFO reader's kernel-tick return path and the identity helper
   at `0x80f80aa0`. The entry-to-entry guard uses unsigned 32-bit kernel ticks,
   not the SPI HAL's scaled memory counter. Recovered status-error fallback,
   pre-rounding capacity checks, frame-total/auxiliary updates and cache wrap.
   Supplied burst failures can still cache retained bytes or mixed partial
   words, because native decoding discards the transfer's result.
2. Executed actual recovery, metadata reset and register-recovery instructions.
   Confirmed the active-byte gate, fields/buffers not reset, prefix data retained
   on frame errors, and reuse of the prior register byte after a supplied
   recovery read failure. With one synthetic listener registered, the native
   kind-2/sensor-6 event reaches control request `(6,0x81,0,0)`; execution stops
   before allocation, worker queues, ownership routing and IPC.
3. Executed selected cache-pop and signed-sample primitives, including empty
   results, read-index wrap, auxiliary flag handling, signed 20-bit boundaries
   and tag diagnostics that still return a sample. The complete consumer,
   calibration and final health-measurement pipeline remain open.
4. Forty-five native cases pass against an independently authored state/buffer
   model: 28 FIFO, six recovery, one reset, four pop and six sample cases.
   They check complete staging/ring hashes, metadata, call actions, relevant
   returns/flags and ABI preservation. The run has 19,258 bounded steps,
   including intercepted calls. SPI/context/tick inputs are synthetic; no
   physical fault incidence, timing, chip identity or recovery success is claimed.
5. Added 18 host tests: all 305 Python tests pass with cipher/signature
   dependencies. [analysis/PPG_FIFO_LIFECYCLE.md](analysis/PPG_FIFO_LIFECYCLE.md)
   and reproducible [analysis/ppg-fifo-lifecycle.json](analysis/ppg-fifo-lifecycle.json)
   record 16 export fingerprints, exact native ranges, synthetic vectors and
   checked execution results. Vendor images/code/tools/databases remain ignored.
   No phone/watch configuration or firmware change occurred.

## 2026-11-16 — coordinated sensor flush and native optical sample packets

1. Followed command `0x81` into the native sensor backend. Fusion flags select
   coordinated callbacks in order 1, then 6 when group A is active, then 3
   when group B is active. The real optical callback tail-calls recovery
   with notification disabled; the selected path emits no recursive event.
   Full canary-backed fusion memory checks preserve the actual 16-bit versus
   32-bit reset widths, wide timestamp writes and missing-handle/callback
   behavior. The worker/transport gap from the previous request remains open.
2. Executed native sample-packet allocation and pointer reconstruction after
   copying to a new synthetic address. Recovered the 24-byte header,
   40-byte descriptors, payload placement, initial reference value and
   shared timestamp. Checked allocation failure, size wrapping and the
   distinction between full-width allocation arguments and truncated header
   fields. This native object is not a portable wire packet; reference/free
   and asynchronous ownership are not yet covered.
3. Executed mode-1 consumer with prefilled ring, frame width 2 and supplied
   lock/allocator/clock outcomes: optional second stream, signed samples,
   RV32 offset arithmetic, per-rate frame limit, descriptor metadata and
   timestamp borrow. Both words are popped per frame even with one output
   stream; rate-10/20-frame input consumes 12 frames and leaves 16 words.
   Empty/disabled/lock/allocation failures and ring wrap are covered.
4. All 557 native cases pass (517 flush, 23 packet, 17 consumer), totaling
   132,769 bounded steps including synthetic call interception; every case
   checks stack/callee-saved registers and final state/buffer hashes. Added
   21 host tests; all 326 Python tests pass. Reproduction, eleven fresh export
   fingerprints and the complete checked case results are recorded in
   [analysis/SENSOR_FLUSH_AND_PACKETS.md](analysis/SENSOR_FLUSH_AND_PACKETS.md)
   and [analysis/sensor-packets.json](analysis/sensor-packets.json).
   Vendor code/images/tools remain ignored. No device configuration or
   firmware change occurred; other modes, calibration, delivery and physical
   validation remain open.

## 2026-11-16 — packet lifetime, listener/cache delivery and optical modes 2/3

1. Executed null-safe packet retain/release, wrapping reference arithmetic and
   the last-release pointer clear through the pool-4 free-call boundary.
   Executed the selected critical wrappers, current-task nesting and MIE CSR
   operations with supplied context/scheduler state. These helpers balance
   depth rather than restore a saved MIE bit; no concurrent/hardware exclusion
   or complete allocator behavior is claimed.
2. Executed delivery with supplied read/fusion/cache results: original versus
   fusion-result selection, empty-result suppression, normal/private listener
   matching and cleanup of both packets. Dispatch does not implicitly retain
   for callbacks; synthetic retaining listeners call the actual native helper
   and release those references after owner cleanup.
3. Executed cache's all-selected/none-selected paths and native one-node queue
   put/get. The queued eight-byte record owns a packet reference. Successful
   get transfers it to the receiver; a short buffer invokes cleanup inside the
   queue instead. Enqueue failures balance the added reference. Checked cache
   pressure thresholds; actual pressure flush, filtering and IPC are not run.
4. Executed 29 mode-2/3 consumer cases with three words per frame, optional
   third output stream, distinct channel/global adjustments, marked-pop flags,
   sample thresholds and all-out-of-range counter/reset requests. Values are
   native sample integers, not validated health measurements. Postprocess reset
   and OS/peripheral services remain supplied boundaries.
5. All 178 new native cases pass (97 references, 40 listener delivery, 12 cache,
   29 consumer), totaling 42,835 bounded steps including intercepted calls.
   All 557 prior packet/flush/consumer cases replay identically after extending
   the shared harness. Added 28 tests; all 354 Python tests pass. Nineteen fresh
   exports, full checked results and reproduction are recorded in
   [analysis/SENSOR_DELIVERY_AND_MODES.md](analysis/SENSOR_DELIVERY_AND_MODES.md),
   [analysis/sensor-delivery.json](analysis/sensor-delivery.json) and
   [analysis/ppg-three-word.json](analysis/ppg-three-word.json). Vendor material
   remains ignored. No phone/watch settings or firmware were changed.

## 2026-11-16 — cache filtering, packed-buffer flush and opcode-21 send

1. Executed partial 64-bit type filtering through clone allocation, metadata/
   payload copy, native queue put and flush. Selected descriptor copies stop
   before their pointer slots; new pointers remain independent and the last
   word stays zero. Allocation/enqueue failure cases check source/clone cleanup.
2. Executed cache buffer allocation, shallow validity, pointer reconstruction
   and reference/free boundaries. Return 1 from reconstruction does not mean
   every record was valid or rebased: supplied zero/overrun record prefixes
   stop traversal with the outer validity result preserved. Added a stricter
   host parser that treats sender pointers as opaque.
3. Executed native multi-packet queue flush, length-prefix encoding, packet
   release, embedded-pointer rebasing and buffer dispatch. Exact 4000-byte
   capacity and multi-buffer cases pass. A synthetic oversized head remains
   queued while two empty buffers are dispatched without a free call; supplied
   failure on the next allocation terminates the bounded case. No live hang
   or reachability through the full producer is established.
4. Followed actual cache listener/event handler into native opcode `0x15`
   serialization and the send callback: one byte opcode, four-byte packed
   length and complete packed records. Buffer retention across supplied event
   scheduling and cleanup is checked, including send error. Actual event
   scheduler and transport remain boundaries; receiver/rpmsg operation is not
   executed. Copied native pointer fields remain sender-buffer addresses.
5. All 29 native cases pass (11 filter, eight buffer, ten flush), with 25,611
   bounded steps including intercepted calls and preserved stack/registers.
   Added 17 host tests; all 371 Python tests pass. Twenty-five fresh export
   hashes, complete checked results and reproduction are recorded in
   [analysis/CACHE_FILTER_FLUSH_AND_IPC.md](analysis/CACHE_FILTER_FLUSH_AND_IPC.md)
   and [analysis/cache-pipeline.json](analysis/cache-pipeline.json). Vendor
   material remains ignored; no phone/watch configuration or firmware changed.

## 2026-11-16 — main/sensor cache receiver and consumer ownership

1. Executed native decoder/parser counterparts on both cores: borrowed slices,
   little-endian u32, distinct initial/error states and sticky errors that do
   not suppress later fitting reads. Opcode 21 accepts trailing bytes but
   rejects zero/oversized declared payloads. One input hash exactly matches
   the preceding native sender's captured `flush_one` wire.
2. Executed both receive callbacks and opcode-21 handlers through copy into
   a new buffer, native pointer reconstruction, configured consumer bridge
   and listener dispatch. Missing-handler/allocation/error paths are checked.
   Main uses pool 5, sensor pool 4. Borrowed input stays unchanged; its transport
   release is not executed. Main default callback setup is recorded statically.
3. Checked parent-buffer lifetime through actual native reference arithmetic
   and synthetic capturing/retaining listeners. Before-owner/after-owner and
   deferred-release snapshots show retained buffers surviving handler return;
   last release clears magic before the free-service boundary. Critical/OS
   boundaries and registration remain supplied, not live concurrency evidence.
4. Executed bounded zero/overrun/partly valid record cases that still reach
   dispatch. A synthetic inner count of two in a one-descriptor-sized record
   makes both cores write a pointer 28 bytes into a 128-byte guard beyond the
   allocation. Valid cases preserve that guard. No live reachability, allocator
   corruption or device crash is claimed; application callbacks only capture
   opaque bytes and do not dereference malformed pointers.
5. All 66 native cases pass (33 per core: eight decoder, eleven parser,
   fourteen receive), totaling 16,439 bounded steps including intercepted
   calls. Added 21 host tests; all 392 Python tests pass. Thirty-six fresh
   exports, code/fixture/result hashes and reproduction are recorded in
   [analysis/CACHE_RECEIVER_AND_OWNERSHIP.md](analysis/CACHE_RECEIVER_AND_OWNERSHIP.md)
   and [analysis/cache-receiver.json](analysis/cache-receiver.json). Vendor
   material remains ignored. No phone/watch settings or firmware changed.

## 2026-11-16 — engine cache registration, retained events and HR result policy

1. Executed actual main cache callback registration/removal: duplicate and null
   callbacks, absent removal, allocation failure, reinsertion, dispatch order
   and circular-list invariants. Full node hashes check self-links before free.
2. Registered the actual engine cache listener and executed the existing native
   receiver through its default bridge into event creation/retention. Executed
   the real event handler and destructor under supplied scheduling, checking
   reference/magic/buffer/guard state and registration/event allocation failures.
   The initializer-to-registration worker association is static; allocation,
   OS/event post/scheduling and event-object disposal remain boundaries.
3. Executed native packed-record iteration and engine fanout, including exact
   state 2, nonzero enabled/cache flags, 64-bit masks, skipped slot 30 and the
   0..38 iteration bound. The cached branch does not match the packet private
   field. Engine records/masks/states are supplied; no live activation is proved.
4. Followed the actual engine-7 callback through descriptor handling, algorithm
   0x100d enable/record/mask dispatch and HR global updates. Only mathematical
   backend outputs are supplied. Checked ready/error interaction, acceptance
   bounds (quality > 3, pulse 30..220), manual/periodic status/logs, control
   marker and independent 16-bit count/sum wrap. Full 188-byte HR state hashes
   are checked. Non-type-1 descriptors, no auxiliary/wear/reset work; actual
   backend math, motion/minute paths and hardware measurements remain open.
5. All 40 native cases pass (seven registry, 33 receive/event/engine/HR),
   totaling 54,087 bounded steps including intercepted calls. Added 23 host
   tests; all 415 Python tests pass. Twenty-one fresh exports, checked results,
   hashes and reproduction are recorded in
   [analysis/ENGINE_CACHE_AND_HR_POLICY.md](analysis/ENGINE_CACHE_AND_HR_POLICY.md)
   and [analysis/engine-cache.json](analysis/engine-cache.json). Vendor material
   remains ignored; no device access or phone/watch/firmware changes performed.

## 2026-11-16 — actual HR algorithm registration, lifetime and configuration

1. Identified the actual 48-byte algorithm-0x100d record and executed its real
   registration wrapper. Its initial mask is 0x82012 (2/0x10/0x2000/0x80000),
   distinct from the prior broad synthetic mask. Checked raw/operations
   registration, original-pointer identity, duplicates, ID limits, missing
   process callback, default lifecycle callbacks and full table/record hashes.
2. Executed native enable/disable reference ownership: two users share init,
   failed init retains the incremented reference and retries, HR init errors
   normalize to Boolean while generic callback errors retain their value,
   and last disable calls exit regardless of its return. Explicit synthetic
   states check zero refs and 16-bit wrap; no live balancing/concurrency claim.
3. Executed dispatch through the actual HR adapter with the actual record/mask,
   including high-word mask mutation, disabled/mismatched/null cases and
   error-with-ready behavior. Executed the real uninitialized-processing guard;
   mathematical initialization, normal processing and teardown remain supplied.
4. Executed real HR configuration copying, including the 56-byte clear,
   separate source-byte-6 destination, three ten-byte arrays, optional extension
   arguments and exact return-1 branch. Control runs while disabled; the actual
   adapter discards the copier's return. Full 160-byte state hashes and source
   immutability are checked, including repeated control and extension 0/1/7.
5. All 48 native cases pass (14 registration/lookup, eight lifetime, 16 dispatch/
   mask, ten control), totaling 7,672 bounded steps including intercepted calls.
   Stack, saved integer registers and four used saved FP registers are checked.
   Added 23 host checks; all 438 Python tests pass. Twenty-one fresh exports,
   observations, hashes and reproduction are recorded in
   [analysis/ALGORITHM_MANAGER_AND_HR_ADAPTER.md](analysis/ALGORITHM_MANAGER_AND_HR_ADAPTER.md)
   and [analysis/algorithm-manager.json](analysis/algorithm-manager.json).
   Vendor material stays ignored; no device access or firmware/settings changes.

## 2026-11-17 — HR outer workspace, restart and borrowed extension views

1. Executed actual HR outer initialization: 78 successful requests totaling
   89,556 bytes, root/66-child/eleven-scratch pointer layout, rate/mode fields,
   initialized flag and primary-root allocation failure. Numerical setup remains
   a supplied boundary; secondary allocation failures stay open.
2. Executed native outer cleanup through all 78 free boundaries and pointer
   clearing. Repeated init/exit are no-ops. A restart uses different addresses
   and frees both generations' 156 allocations exactly once. Internal cleanup
   and allocator implementation remain supplied; allocation guards are checked.
3. Executed actual initialized unsupported-type processing: preparatory state
   words and eleven scratch arrays clear, return is zero, output is untouched.
   Supported signal normalization and numerical processing remain unexecuted.
4. Executed the actual configuration extension: copies its header and installs
   24 borrowed views before checking both sizes against 0x1a1d0. Invalid sizes
   return zero after modifying metadata; a rejected rebind replaces old views.
   Complete source backing is supplied; no pointed-to data/consumer use tested.
5. All 21 native cases pass (eight workspace, five process, eight extension),
   totaling 16,586 bounded steps including intercepted calls. Stack and twelve
   saved integer/FP registers are checked. Added 14 host checks; all 452 Python
   tests pass. Six fresh export hashes, full observations and reproduction are in
   [analysis/HR_WORKSPACE_AND_EXTENSION.md](analysis/HR_WORKSPACE_AND_EXTENSION.md)
   and [analysis/hr-workspace.json](analysis/hr-workspace.json). Vendor material
   stays ignored. No device access, phone/watch settings or firmware changes.

## 2026-11-17 — native HR setup, component allocations and nested cleanup

1. Executed actual setup's 27 rate-scaled buffer clears, field resets and
   delegation. Standalone padded fixtures cover software rates 0..100 at ten
   selected values; full outer cases retain its fixed rate 25. Integer division
   placement, unchanged tails and guards are checked; no physical rate claim.
2. Executed inner initialization, coefficient/float defaults, three component
   allocation paths, existing-buffer reset and extra-workspace initialization.
   Initializer 0x708a4818 remains supplied; return 7 is ignored by its parent.
   Extra 8188-byte allocation failure logs but outer init still returns zero
   and sets initialized. Other failures and subsequent measurements stay open.
3. Executed actual nested cleanup on fifteen masks over eleven pointer slots.
   First four slots retain their freed addresses, later slots clear; four free
   calls are unconditional even for null pointers. Native ordering and complete
   root/global/allocation state are checked under a supplied free service.
4. Executed outer init/exit with the deeper selected paths: 89 requests totaling
   101,108 bytes and 89 distinct releases; restart balances 178 requests across
   different addresses. This extends the earlier 78-request result, whose
   whole setup/cleanup functions were supplied boundaries.
5. All 37 native cases pass (11 setup, six inner init, 15 cleanup, five outer),
   totaling 27,696 bounded steps including intercepted calls. Added 19 host
   checks; all 471 Python tests pass. Fourteen fresh exports, code/constant
   hashes, full observations and reproduction are in
   [analysis/HR_SETUP_AND_NESTED_CLEANUP.md](analysis/HR_SETUP_AND_NESTED_CLEANUP.md)
   and [analysis/hr-setup.json](analysis/hr-setup.json). Vendor material stays
   ignored; no device/settings access or firmware changes performed.

## 2026-11-17 — native boot recovery validation and signed coverage

1. Recovered and executed both boot CRC forms and independently generated the
   256-entry table. Recovery header compares raw CRC-32, polynomial 0xedb88320,
   seed 0xffffffff, over its first 68 bytes without final complement.
2. Executed selected metadata policy: hardware nibble comparison/unknown value,
   magic/product checks, HMZPSIGN-specific variant requirement and diagnostic-only
   missing OTA property. This fixed 48-byte path does not inspect metadata/body
   size fields; it does not implement the host inspector's variable-size format.
3. Executed image validation and signature-read/hash orchestration through the
   actual key/curve bridge. Checked 4096-byte boundaries, metadata-inclusive
   signed coverage, final-64-byte signature exclusion, buffer cleanup and
   progress. SHA hardware services and ECDSA arithmetic remain supplied. Short
   body/signature read results still reach the verifier; no bypass is claimed.
4. Executed partition selection by input selector, header magic/CRC, image checks,
   version comparison/output and error cleanup. Actual wrapper 0x80c0e9c2 forces
   verification on. Recovery selection/preparation/counter writes/handoff and
   live entry/backup/restoration/standalone boot remain unexecuted/unproved.
5. All 62 native cases pass (seven CRC, 13 metadata, 13 signature, ten image,
   19 partition/wrapper), totaling 24,438 bounded steps including supplied calls.
   Added 24 host checks; all 495 Python tests pass. Ten fresh exports, code/table/
   key hashes, observations and reproduction are in
   [analysis/RECOVERY_VALIDATOR_NATIVE.md](analysis/RECOVERY_VALIDATOR_NATIVE.md)
   and [analysis/recovery-validator.json](analysis/recovery-validator.json).
   Vendor material stays ignored; no device access or firmware/settings writes.

## 2026-11-17 — recovery selection, counter writes and stopped handoff

1. Executed raw header getter/setter, native CRC refresh, all three names and
   open/short-read/short-write cases. Writes affect only synthetic in-memory
   files; complete header/image hashes and descriptor state are checked.
2. Executed OTA priority and normal selection using signed32(bootup-complete)
   < 10. Zero-delta ties use the signed +4 order field and prefer recovery0 on
   equality; other delta ties prefer recovery1. Raw getter status is ignored
   by selection; bounded failure cases expose dependence on supplied backing.
3. Executed preparation/completion and connected counter transitions. Normal
   preparation increments boot-up; OTA preparation writes a zero header plus
   CRC. Mapping-only requests still reach writes. Short preparation reads leave
   the supplied descriptor open; counter reread/write errors can coexist with
   return 1. Completion acknowledges valid normal headers and attempts OTA clear.
4. Executed actual launch and handoff to a stopped PC, including console flag
   handling, emulated mstatus bit-3 clear, supplied BSP teardown and caller-frame
   checks. One independently encoded JAL x0,+0x22c is matched to the OTA entry
   and executed once, stopping before startup at 0x80d0022c. No image body runs.
5. All 64 native cases pass (ten header, 25 selection, 21 prepare/finish/sequence,
   eight handoff/launch), totaling 27,713 bounded steps including supplied calls.
   Added 27 host checks; all 522 Python tests pass. Ten fresh exports, boot/recovery
   hashes, observations and reproduction are in
   [analysis/RECOVERY_SELECTION_AND_HANDOFF.md](analysis/RECOVERY_SELECTION_AND_HANDOFF.md)
   and [analysis/recovery-lifecycle.json](analysis/recovery-lifecycle.json).
   Vendor material stays ignored. No hardware, environment or real flash access.

## 2026-11-17 — boot environment, reason cache and key-policy caller

1. Executed actual environment get/set wrappers with supplied backend callbacks.
   Getter clipping and original length are independent; read status is ignored.
   Setter paths distinguish new/replace/delete, reserve/mark/append/final errors,
   nonnull empty values and maintenance branches. The following commit function
   actually returns zero without other work. Backend persistence is not modeled.
2. Executed actual reason caching and retained-copy wrapper with synthetic bytes.
   Retained magic overrides raw-reason mapping; retained reason 0xffffffff causes
   rereads because it also denotes an uninitialized cache.
3. Executed actual key policy: reason/power guards, initial release loop, up to
   20 press attempts requiring exact 1/1 and 20 hold pairs requiring nonzero
   values. Delay argument 50 and logical indices have no physical calibration.
4. Executed the boot-main prefix through keyboard setup and construction of the
   exact 298-byte upgrade record for /mnt/backup/backup_fw_sign.zip, stopping at
   0x80c005b8 before subsequent dispatch. Caller ignores setter errors; failed
   registration leaves a seeded prior handle intact, while failed initialization
   clears it. Full traces, append payload and stopped caller frame are checked.
5. All 64 native cases pass (ten getter, 16 setter, one commit-only, 12 reason,
   17 key-policy and eight prefix), totaling 11,630 bounded steps. Added 28 host
   checks; all 550 Python tests pass. Eight fresh exports, code/member hashes,
   observations and reproduction are in
   [analysis/BOOT_ENVIRONMENT_AND_KEY_POLICY.md](analysis/BOOT_ENVIRONMENT_AND_KEY_POLICY.md)
   and [analysis/boot-environment.json](analysis/boot-environment.json).
   Vendor material stays ignored; no hardware, real environment or flash access.

## 2026-11-17 — native environment records, cached reads and staged writes

1. Executed actual read/write adapters with supplied device services. The special
   0x4000–0x4fff window uses a rebased dedicated handle or unrevised fallback;
   outside it, even a zero general handle is forwarded. Negative service results
   become read error 2/write error 3; nonnegative short counts become success.
2. Executed actual KV40 append, native CRC, status parser/writer and sector/key
   cache updates. Checked 32/33-byte keys, total record 4076/4077, empty payload,
   reservation sentinel, sector status/free thresholds and unsigned underflow.
   Separate primary/dirty sector markers and exact serialized bytes are recorded.
3. Injected errors into all five record writes and zero-byte results into later
   stages. Key-cache publication occurs before payload/final status, including
   after a failed key write. A failed final status write can coexist with a
   subsequent successful cached read; this does not prove post-reset acceptance.
4. Executed actual cached lookup/descriptor CRC parsing, delete and connected
   get/set replacement. Pending-replacement state preserves the new cache during
   old-record final removal. Connected native storage writes/reads the previously
   checked 298-byte upgrade payload inside a 333-byte KV40 record. Underlying
   arrays impose synthetic NOR-like writes; actual flash semantics remain open.
5. All 57 native cases pass, totaling 136,410 bounded steps. Added 28 host checks;
   all 578 Python tests pass. Eleven fresh exports, guarded code/table/member
   hashes, complete traces and reproduction are in
   [analysis/ENV_RECORDS_AND_STORAGE.md](analysis/ENV_RECORDS_AND_STORAGE.md)
   and [analysis/env-records.json](analysis/env-records.json).
   Reservation, full sector scan and maintenance remain supplied. No hardware,
   real environment, flash or power-loss/reboot operation was accessed/executed.

## 2026-11-17 — empty-cache sector lookup and reservation/retry policy

1. Executed light EF40 header parsing, primary/dirty status decoding and the
   linked next-sector walker over synthetic headers. Covered bad header, next
   boundary and a relative two-sector link that skips an intermediate sector.
2. Executed actual empty-cache lookup, byte-window record search, descriptor
   CRC parsing and comparison filter. State must be 2 with matching key length,
   name and validity. Deleted/CRC-bad first records are skipped for a later
   match; duplicate eligible keys return the first encountered. Connected getter
   returns payload and clipped count with original length. No startup/reset runs.
3. Executed reservation enumeration/callbacks with supplied detailed free-count/
   cursor views. Request must be strictly smaller than free count. Dirty state 2
   depends on the maintenance flag; a last primary-state-1 sector can set the
   flag and fail instead of being selected. Detailed space decoding remains open.
4. Executed maintenance counting and retry scheduling. The GC relocation callback
   remains supplied. Maintenance clears the flag, after which retry may fail and
   rearm it, or select a previously flag-blocked cursor without any compaction.
5. All 41 native cases pass, totaling 503,936 bounded steps. Added 29 host checks;
   all 607 Python tests pass. Twelve fresh exports, code/table/member hashes,
   complete traces, explicit boundaries and reproduction are in
   [analysis/ENV_SCAN_AND_RESERVATION.md](analysis/ENV_SCAN_AND_RESERVATION.md)
   and [analysis/env-scan.json](analysis/env-scan.json).
   No hardware, real environment/flash, relocation/erase or reboot was accessed.

## 2026-11-17 — detailed sector space, tail scan and cached reservation

1. Removed the supplied full/detail-sector boundary. Executed actual EF40
   detailed parser, record walk/CRC, byte-tail scan and sector-end cache handling.
   Tested one/two records, gaps, incomplete/deleted records, primary states,
   programmed tail/hole/chunk-boundary/final-byte patterns and warm cache slots.
2. Confirmed a CRC integrity error can return 2 with positive recomputed free
   count and a cached cursor. Actual reservation can select that cursor; another
   parse uses the cached end and returns zero without rechecking the bad record.
   Exact-size and one-byte-smaller requests preserve the strict size guard.
3. Executed selected invalid-length/state-5 status programming through actual
   parser/status/write-adapter code. An erased first slot is marked and consumed
   in synthetic backing. Injected marker-write failure leaves bytes unchanged
   while parsing/accounting still proceeds. No actual flash writes occur.
4. All 36 native cases pass (30 space-first, six reservation-first, including
   four sequences), totaling 2,484,506 bounded steps. Added 29 host checks;
   all 636 Python tests pass. Nine fresh exports, guarded code/table/member
   hashes, complete observations and reproduction are in
   [analysis/ENV_SPACE_AND_TAIL_SCAN.md](analysis/ENV_SPACE_AND_TAIL_SCAN.md)
   and [analysis/env-space.json](analysis/env-space.json).
   Device services remain synthetic. Startup, GC relocation/erase, physical
   persistence and standalone hardware boot are not established.

## 2026-11-17 — record relocation, sector collection and defaults restoration

1. Executed actual raw relocation, detailed reservation, status/copy/cache/source
   finalization and duplicate-name guard. Positive fixtures provide enough empty
   sectors to perform the copy; independent final-byte checks distinguish those
   from no-space rejection. Errors cover all seven ordinary move writes, short
   copy, already-marked sources and duplicate-present/absent paths.
2. Executed actual collection and maintenance callbacks, including one/two-record
   moves, deleted/CRC-bad filtering and final source reformat. Collection still
   attempts reformat after move failure and returns zero after format failure
   under supplied error cases. Device erase/program services mutate arrays only.
3. Executed the aligned, below-0x4000 sector formatter and four-sector defaults
   restoration. Logical base is zero; earlier arbitrary-base scan models are
   parameterized without changing their existing fixtures. Formatting errors
   propagate; defaults restoration ignores per-entry append errors. Synthetic
   default table covers derived string length and explicit length.
4. Followed initialization caller 0x80c0d58e statically through its repair/default
   fallback and three-attempt scan/maintenance loop. Its export/hash is included;
   it does not execute in these cases. Connected setup/callbacks remain open.
5. All 35 native cases pass (13 move, ten collect, five format, two maintenance,
   five defaults), totaling 874,556 bounded steps. Added 30 independent host
   checks; all 666 Python tests pass. Eight fresh exports, code/table/member
   hashes, complete traces and reproduction are in
   [analysis/ENV_GC_AND_DEFAULTS.md](analysis/ENV_GC_AND_DEFAULTS.md)
   and [analysis/env-gc.json](analysis/env-gc.json).
   No hardware, real environment/flash, physical erase or actual boot was accessed.

## 2026-11-17 — connected environment initialization, readiness and reserve copy

1. Executed actual initializer 0x80c0d58e, invalid-header/dirty/record callbacks,
   GC/default restoration and outer table/readiness binding 0x80c0d67a. Binding
   invalidates cache addresses while preserving other bytes; readiness is set
   only on zero return. Selected unresolved repairs can coexist with zero return.
2. Identified/executed 0x80c0bc28 as diagnostic dump and 0x80c0bd10 as four-block
   reserve-to-active copy, correcting earlier setup/teardown working names.
   Supplied heap/read/rewrite services cover missing handles, allocation/I/O
   errors, short reads and cleanup. Distinct authored source/destination bytes
   verify actual array copying; a short count can still reach full-block rewrite.
3. Executed invalid-sector copy/default fallback, duplicate/incomplete record
   handling, dirty-sector collection, three scan/maintenance attempts followed
   by dump/copy/restart, and repeated binding after an error. Saved copy errors
   survive defaults fallback and can leave valid defaults with readiness clear.
4. All 34 native cases pass (18 initializer-first, five binding, seven copy,
   four dump), totaling 1,232,662 bounded steps. Added 30 host checks; all 696
   Python tests pass. Seven fresh exports, code/table/member hashes and traces
   are in [analysis/ENV_INITIALIZATION_AND_BACKUP.md](analysis/ENV_INITIALIZATION_AND_BACKUP.md)
   and [analysis/env-initialize.json](analysis/env-initialize.json).
   Bounded name-copy semantics were corrected in the harness; the prior 35 GC
   cases rerun unchanged. One record search uses explicit erased adjacent read
   backing beyond the logical four sectors. No device or physical flash access.

## 2026-11-17 — storage registry, environment setup and NVMS bootstrap

1. Executed named registry lookup, owner/range validation and read/program/erase/
   rewrite dispatch against synthetic descriptors. Handles are registry-row
   pointers; requests clip to the partition span. Physical bases, spans and
   callback implementations remain supplied fixture data.
2. Executed environment setup: preferred `easyflash`, optional `envbak`, required
   fallback `nvms` and required `env` selection, mutex creation and partial
   failure state. Recovered the original ROM table publishing `boots=0`.
   Setup ignores the subsequent NVMS mirror-sync return value.
3. Executed the two 160-byte NVMS mirror comparison/repair paths and the actual
   rewrite fallback. Allocation failure leaves an unmatched lock acquisition;
   erase/program failures can be ignored after a successful page read. Fast
   rewrite and page fallback route a crossing request differently in the supplied
   geometry. Real driver alignment, mutex and atomicity rules are unproven.
4. Executed clean bootstrap through actual environment binding/initialization,
   inner/outer readiness gates and the retained magic/low-byte accessor. The
   framework caller restores its ABI and stops before its next startup phase
   at `0x80c0b7b0`, including after setup failure. This is not a complete boot.
5. All 52 native cases pass, totaling 26,784 bounded steps (maximum 4,024).
   Added 33 host checks; all 729 Python tests pass. Thirteen fresh exports,
   32 code-range guards, CRC/default-table hashes and complete traces are in
   [analysis/ENV_STORAGE_SETUP_AND_NVMS.md](analysis/ENV_STORAGE_SETUP_AND_NVMS.md)
   and [analysis/env-storage.json](analysis/env-storage.json).
   Registry population, physical drivers and flash remain outside the fixtures;
   no device was accessed.

## 2026-11-17 — original storage tables and five driver bindings

1. Recovered original startup configuration publishing five backends (`nand`,
   `nandraw`, `eftl`, `disk`, `sftl`) and two identical 16-row partition tables.
   Startup-copy sources and table/descriptor hashes are checked against the
   original boot member; these are image values, not a live device dump.
2. Mapped `env` to `sftl+0xc0000`, `envbak` to `eftl+0x40000`, `nvms` to
   `eftl+0`, and the recovery/backup/dump/log rows. Recovered actual initializer,
   read/program/erase/rewrite callback bindings for all five backends. Offsets
   remain backend-relative; FTL translation and physical NAND placement are open.
3. Inspected device/partition registry population and lazy EFTL initialization.
   Generic EFTL/SFTL initializers defer real setup; initial capacity/base words
   are sentinels, not established runtime geometry. No new native initialization
   cases are claimed. Corrected the board registration tail-jump metadata before
   hashing its fresh export; no image bytes were changed.
4. Added 20 parser/provenance/configuration checks; all 749 Python tests pass.
   Nine fresh export/code-range hashes and complete recovered facts are in
   [analysis/STORAGE_MAP_AND_DRIVER_BINDINGS.md](analysis/STORAGE_MAP_AND_DRIVER_BINDINGS.md)
   and [analysis/storage-map.json](analysis/storage-map.json).
   No watch, phone or physical storage was accessed.

## 2026-11-17 — native original registry population and lazy EFTL

1. Executed device/partition initialization and backend find against the original
   five descriptors and 16 rows. Actual deferred EFTL/SFTL initializers execute;
   NAND/nandraw/disk initialization and the owner heap are supplied services.
   Initializer errors stop setup; allocation failure preserves partial state,
   and a retry reuses initialized devices before populating all owner slots.
2. Verified missing owners leave supplied/stale owner words untouched while
   partition readiness can still be set. The selected signed start comparison
   accepts a high-bit offset; an oversized span is not checked here. These are
   bounded malformed fixtures with no subsequent device access.
3. Executed lazy EFTL descriptor updates from supplied geometry, success/error/
   repeated-ready guards, 32-bit multiplication/subtraction wrap and the read
   wrapper with supplied inner read status/data. Real geometry is not inferred.
4. All 32 native cases pass in 13,890 steps (maximum 1,490); 24 new host checks
   bring the suite to 773 passing tests. Nine fresh exports and 17 code/data
   guards are recorded in
   [analysis/STORAGE_REGISTRY_AND_LAZY_EFTL.md](analysis/STORAGE_REGISTRY_AND_LAZY_EFTL.md)
   and [analysis/storage-registry.json](analysis/storage-registry.json).

## 2026-11-17 — native EFTL translation and page-read routes

1. Executed the actual translation loop, ready read wrapper and generic/alternate
   page adapter over authored geometry/u16 mapping slots. Cross-page/block reads
   select the expected mapped pages; alternate dispatch adds its base page and
   supplies flag 1. Both lower NAND page services remain supplied.
2. Verified missing mappings fill all remaining bytes with `ff` and return the
   processed prefix length; negative page results return `-1` after preserving
   earlier bytes. Nonnegative status does not validate supplied partial copying.
   Selected u16 index/column truncation and base-addition wrap execute too.
3. All 24 native cases pass in 2,159 steps (maximum 199). Twenty new host checks
   bring the full suite to 793 passing tests. Three fresh exports/code guards,
   complete traces and byte checks are in
   [analysis/EFTL_TRANSLATION_AND_PAGE_READ.md](analysis/EFTL_TRANSLATION_AND_PAGE_READ.md)
   and [analysis/eftl-read.json](analysis/eftl-read.json).
   Mapping reconstruction, actual NAND/OOB data, bus/ECC/DMA and physical storage
   remain outside the fixtures. No device was accessed in either pass.

## 2026-11-17 — English documentation

Translated the remaining Italian prose in the README and initial static-analysis
report into English. Renamed the latter to `analysis/ANALYSIS.md` and updated its
links. Preserved the historical dates, commands, identifiers, hashes and evidence
limits; the initial observations point to the current status and work log.

## 2026-11-17 — native EFTL OOB mapping reconstruction

1. Executed actual block scan `0x80c01d8a` and four-byte OOB checksum verifier
   `0x80c01a0a` over authored bad-block, erase and first-page metadata services.
   Verified the `E` tag, modulo-256 checksum and u16 logical-to-block mapping.
2. Covered initial/repair bad-block handling, nonzero OOB errors, partial state,
   invalid tag/checksum, first-mapping-wins duplicate handling and existing slots.
   Initial completion can request retry; repair completion can set ready marker
   even when all blocks remain reserved. The full initializer is not executed.
3. Verified direct repeats accumulating counters, u16 counter wraps, byte flag
   truncation and a logical index beyond the declared block count but inside
   explicitly supplied backing. These are bounded fixtures, not device faults.
4. All 27 native cases pass in 2,988 steps (maximum 426). Twenty-six new host
   checks bring the full suite to 819 passing tests. Two fresh exports/code
   guards, complete traces and state hashes are in
   [analysis/EFTL_OOB_MAPPING_RESUME.md](analysis/EFTL_OOB_MAPPING_RESUME.md)
   and [analysis/eftl-resume.json](analysis/eftl-resume.json).
   Physical NAND/OOB/ECC, real geometry, erase effects and full boot remain open;
   no device was accessed.

## 2026-11-17 — connected EFTL initializer, geometry and buffer lifetime

1. Executed the actual initializer, NAND geometry collector, OOB scan/checksum,
   counter/table reset and second scan together. Supplied ioctl outputs provide
   geometry; statuses are ignored by the selected collector. Direct cases cover
   missing/zero fields, assertion stops, integer division and u16 metadata stores.
2. Executed marker/force cleanup, three allocations and stopped null fills at
   each allocator failure. Scan errors leave buffers live with the marker clear;
   a repeated failed initialization can overwrite their bindings without freeing
   them. Successful repeats skip work. No address-zero writes are performed.
3. Executed four actual generic format-loop cases with supplied lower ioctls;
   nonzero bad-block status skips erase for kind zero, and erase results are
   ignored. Alternate format and physical erase/OOB effects remain open.
4. Connected actual outer lazy initialization to the complete selected inner
   path, verifying readiness/capacity publication and failure preservation.
   Geometry and all lower NAND/heap/clock services remain synthetic.
5. All 38 native cases pass in 10,603 steps (maximum 752). Thirty-four new host
   checks bring the full suite to 853 passing tests. Six fresh exports/code
   guards, complete state/lifetime traces and stopped boundaries are in
   [analysis/EFTL_INITIALIZATION_AND_GEOMETRY.md](analysis/EFTL_INITIALIZATION_AND_GEOMETRY.md)
   and [analysis/eftl-initialize.json](analysis/eftl-initialize.json).
   No device was accessed. Physical geometry, actual NAND/ECC/bus behavior,
   persistence, restoration and full boot remain open.

## 2026-11-17 — NAND partition dispatch and EFTL OOB serialization

1. Executed actual primary/board-fallback lookup using original ROM partition
   rows, driver geometry refresh, NAND partition read/ioctl wrappers and driver
   dispatch. Actual chip-ioctl code reads authored descriptor fields; root/probe
   and physical data remain supplied. A failed query can leave partial refresh.
2. Verified partition-vs-total page counts, block/page rebasing, alignment and
   zero-span derivation. Range requests mutate both caller words before dispatch,
   including on errors; format can ignore erase failures. Selected read requests
   beyond the span still reach the supplied service; physical bounds are open.
3. Connected actual EFTL geometry collection through lookup, partition ioctls
   and descriptor reads. Executed generic/alternate OOB fetch and actual ECC
   extraction/composition, including native round trips in three selected
   layouts. Direct malformed ECC cases and assertion stops remain bounded.
4. All 58 native cases pass in 5,983 steps (maximum 746). Forty-three new host
   checks bring the suite to 896 passing tests. Eleven fresh exports/code guards,
   three original table/configuration guards and complete traces/hashes are in
   [analysis/NAND_PARTITIONS_AND_OOB.md](analysis/NAND_PARTITIONS_AND_OOB.md)
   and [analysis/nand-partition.json](analysis/nand-partition.json).
   The chip descriptor and page/control results are synthetic. No device or
   physical NAND/ECC/bus was accessed; physical persistence and boot remain open.

## 2026-11-17 — original NAND candidate table, probe and driver-root setup

1. Recovered all 11 original candidate descriptors, ID prefixes, geometry,
   feature sequences, ECC positions and bus/driver operation bindings. Their
   128/256/512-MiB geometry values are image facts, not identification of fitted
   hardware. No physical ID or device-specific data was read.
2. Executed actual matching, ID/reset command builders, three-round probe,
   feature write/read/compare paths, error/assertion boundaries and boot counts
   with supplied power/bus/feature/UID/BBT services. Every original supplied ID
   selects its descriptor; no-match exhausts 33 candidate attempts.
3. Executed actual mutex wrapper and outer driver-root initialization, allocation
   and method binding. Object registration remains supplied; injected failures
   preserve partial state and can leave the object allocation live. Verified the
   optional +0x30 match field's fourth-byte comparison on an authored copy;
   all original +0x30 fields are zero.
4. Native probe plus actual OOB compose/extract round trips cover every original
   descriptor's contiguous layout at offsets 16/20/72. Context setup and page
   data remain authored; no NAND is programmed.
5. All 60 native cases pass in 30,716 steps (maximum 1,998). Thirty-six new host
   checks bring the suite to 932 passing tests. Nine fresh exports/code guards,
   40 original data guards and complete inventory/traces are in
   [analysis/NAND_PROBE_AND_CHIP_TABLE.md](analysis/NAND_PROBE_AND_CHIP_TABLE.md),
   [analysis/nand-chips.json](analysis/nand-chips.json) and
   [analysis/nand-probe.json](analysis/nand-probe.json).
   Electrical bus behavior, physical chip identity/ECC, persistence and full boot
   remain open. No watch or phone was accessed.

## 2026-11-17 — NAND QSPI platform, command packets and busy deadlines

1. Executed actual bus initialization, packet conversion and ROM-version query.
   Descriptor word +0x0c selects clock argument 1/2 at threshold 100; emulated
   MMIO, controller fields and both DMA configurations match. Fences are recorded
   ordering markers; lower clock/pin/DMA/HAL services remain supplied.
2. Executed eleven feature/cache/write-enable/program/erase builders through the
   actual bus transfer. Verified packet/frame fields, direct/private-buffer
   selection at 31/32 bytes with ROM policy, input/output copies, reinitialization
   and distinct nonzero-HAL-status assertion stops. Original opcode bytes agree
   across all eleven candidate descriptors; executed builders use the first.
3. Executed both busy loops: deadline checking precedes checking the busy bit.
   A supplied successful feature read at timeout leaves output ff and returns
   zero after logging; an exactly-on-deadline ready response still times out.
   Downstream page/program/erase handling remains to be followed.
4. All 51 native cases pass in 67,695 steps (maximum 30,838). Thirty-four new host
   checks bring the full suite to 966 passing tests. Eighteen fresh exports/code
   guards and five data guards are recorded in
   [analysis/NAND_BUS_AND_COMMANDS.md](analysis/NAND_BUS_AND_COMMANDS.md) and
   [analysis/nand-bus.json](analysis/nand-bus.json).
   No device was accessed. Physical QSPI/DMA completion, chip identity, ECC,
   persistence, restoration and standalone boot remain open.

## 2026-11-17 — NAND page read/program/copy/erase and connected busy policy

1. Executed actual page read/write/copy/copy-with-OOB/erase routines with both
   actual busy loops. Remapping, command builders, status bytes, retry workaround
   and cache data remain supplied; this pass does not execute lower QSPI HAL.
2. Confirmed the previous timeout finding in actual callers: all-busy reads run
   2,000 polls then continue to supplied cache transfer and can return zero.
   Original ECC mask 0x30 compares against 0x20, so ff does not select that error.
   Program instead returns -102; polling/tick erase returns -104 after 4,000/20
   reads. This is software behavior on fixtures, not an observed hardware fault.
3. Verified geometry/spare bounds, supplied remapping outcomes, first-MiB guards,
   ECC/workaround precedence, direct/private-buffer selection, source/destination
   copy ordering, OOB count/column and authored plane-flag behavior. Explicit
   helper-return injections cover outer errors without claiming natural returns
   from actual command builders that normally succeed or assert.
4. All 77 native cases pass in 200,565 steps (maximum 96,107). Thirty-one new host
   tests bring the suite to 997 passing tests. Eight fresh exports/code guards
   and three data guards are recorded in
   [analysis/NAND_PAGE_POLICY.md](analysis/NAND_PAGE_POLICY.md) and
   [analysis/nand-page.json](analysis/nand-page.json).
   No device was accessed. Actual BBT/remapping/retry/UID, lower HAL/ROM, physical
   ECC/persistence, restoration and standalone boot remain open.

## 2026-11-17 — NAND BBT verification/resume and connected page remapping

1. Executed actual BBT verifier/resume, block/page remappers, active query and
   CRC over authored records. Pinned the 140-byte record and 164-byte context;
   acceptance checks magic, reserved-count-minus-two limit and entry CRC.
   Connected verification/mapping accepts bounded unsorted/duplicate records;
   ordering and uniqueness are not validated by this selected verifier.
2. Verified tail good-block selection, primary/backup validation and repair
   requests with mapping temporarily disabled. Reread/erase/write errors log
   repair failure but resume restores the backup-derived RAM table and returns
   zero. Both invalid records return one with mapping inactive. Insufficient
   good reserved blocks stop at an assertion. Physical storage services remain
   supplied; no device repair is performed.
3. All 58 BBT cases pass in 11,561 steps (maximum 2,441). A second set connects
   actual remapping to all five actual page operations and busy loops: 21 cases
   pass in 51,756 steps (maximum 48,179). First-MiB guards inspect mapped
   addresses; reserved mapped blocks fail before issuing page commands.
4. The prior 77-case page native report reproduces byte for byte with the
   extended runner. Fifty new host checks bring the suite to 1,047 passing tests.
   Six/ten export and code-range hashes, eight/thirteen runner guards and all
   traces are in [analysis/NAND_BBT_AND_MAPPING.md](analysis/NAND_BBT_AND_MAPPING.md),
   [analysis/nand-bbt.json](analysis/nand-bbt.json) and
   [analysis/nand-page-mapping.json](analysis/nand-page-mapping.json).
   BBT provenance/creation, lower HAL/ROM, UID/retry, physical persistence,
   restoration and standalone boot remain open. No device was accessed.

## 2026-11-17 — NAND retry levels, UID acquisition and connected ioctl export

1. Executed actual compatibility/level/retry/reset-check/UID routines through
   actual command builders and the actual busy loop over a supplied bus.
   Extracted all eleven original UID configurations: eight flags enabled,
   32-byte copies, 16 attempts, page zero and original feature sequences.
2. Verified that exhausting five level write/readback attempts can still return
   zero; actual unchanged readback confirms this without helper-error injection.
   Retry restores level zero but does not replace a successful result when
   restore fails. Reset-check fallback shares the setter's behavior. Actual
   busy timeout with ff status can be accepted by retry/UID error-mask policy.
3. Executed complement checks and first/second/last-copy selection. Early UID
   errors preserve prior length; cache errors occur after length clearing.
   Seven cases connect acquisition to actual ioctl 0x18: it can export authored
   prior data with return zero after acquisition failure, or return zero with
   length zero. It rejects descriptors whose UID flag is off. No physical UID
   or successful hardware correction is claimed.
4. All 86 cases pass in 334,591 steps (maximum 100,723); the original 79 cases
   remain identical after adding ioctl export. Forty-four new host tests bring
   the suite to 1,091 passing tests. Fifteen code/37 data guards and fourteen
   fresh exports are recorded in
   [analysis/NAND_RETRY_AND_UID.md](analysis/NAND_RETRY_AND_UID.md),
   [analysis/nand-identity.json](analysis/nand-identity.json) and
   [analysis/nand-identity-native.json](analysis/nand-identity-native.json).
   Lower HAL/ROM, physical retry/UID, BBT provenance/creation, persistence,
   restoration and standalone boot remain open. No device was accessed.

## 2026-11-17 — QSPI HAL/FIFO/DMA wrappers and connected NAND commands

1. Executed actual RAM QSPI controller init, command construction, phase/count/
   status helpers, direct FIFO paths, DMA wrappers and clock selection over an
   authored peripheral model and supplied timer/DMA services. Traces pin reset
   self-clear, register masks, aligned-word/byte-tail and unaligned-byte accesses,
   software count updates and completion acknowledgement.
2. Verified timeout quantization/wrap/inclusive boundary and final status recheck.
   Four-iteration zero-FIFO prefixes keep the count unchanged and restart each
   wait even with advancing start times; they stop before the fifth wait and
   claim no normal return. DMA wait errors propagate after clearing enable;
   setup return is ignored in the selected wrappers. Physical DMA is unvalidated.
3. Connected actual feature/cache/write-enable builders through actual NAND bus
   transfer and HAL to the authored FIFO. Actual HAL timeouts now reach distinct
   platform command/receive/transmit assertion boundaries, with logs/diagnostics
   before stopping. These direct-mode cases use a supplied ROM-version result
   and initialized context; complete board/page/private-buffer integration is open.
4. All 90 cases pass in 11,326 steps (maximum 522). The original 81 cases remain
   identical after connected cases were added. Thirty-seven new host checks bring
   the suite to 1,128 passing tests. Nineteen exports/code guards and three data
   guards are recorded in [analysis/QSPI_HAL_AND_FIFO.md](analysis/QSPI_HAL_AND_FIFO.md)
   and [analysis/qspi-hal.json](analysis/qspi-hal.json).
   Actual DMA initialization/setup/wait/IRQ, remaining pin/board services and
   physical timing/coherency/persistence remain open. No device was accessed;
   backup/restoration and standalone boot remain unresolved.

## 2026-11-17 — DMA backend setup/wait/cancel and IRQ dispatch

1. Executed actual DMA initializer, two setup variants, cancellation, count query,
   polling wait and IRQ handler across four authored controller banks. Verified
   channel bounds/registry indexing, NAND-style transmit/receive settings,
   descriptor masks, cache-request direction, transfer-count shifts/truncation
   and partial changes before unknown-base fatal stops.
2. Actual wait can return zero on either tested status bit: A requests cache
   finalization and clears tracking; B preserves tracking without that request.
   Both-bit cases prefer A. Timeout/recheck/wrap cases and common channel-disable
   writes match. Physical meanings of the status bits remain unverified.
3. Executed IRQ registry dispatch, linked/nonlinked behavior, optional/dual
   callbacks and multi-channel ordering. Connected init/setup/wait and
   init/setup/IRQ cases pass. Cache bodies, timestamps and callbacks remain
   supplied; no physical DMA data movement or interrupt delivery is established.
4. All 60 cases pass in 4,898 steps (maximum 280). Thirty-five new host checks
   bring the suite to 1,163 passing tests. Seven code guards/fresh exports and
   full traces are in [analysis/DMA_BACKEND_AND_IRQ.md](analysis/DMA_BACKEND_AND_IRQ.md)
   and [analysis/dma-backend.json](analysis/dma-backend.json).
   QSPI-to-backend integration, live DMA/IRQ/cache coherency, remaining board
   services and physical persistence/restoration/boot remain open. No device
   was accessed.

## 2026-11-17 — connected QSPI/DMA backend and NAND private-buffer path

1. Connected actual QSPI command/DMA wrappers to actual DMA initialization,
   setup and wait over a shared authored peripheral/descriptor model. Both
   NAND-style channel descriptors are initialized and published. Verified
   addresses, zero/unaligned counts, status precedence, residual tracking,
   independent DMA/controller failures and full-counter wrap.
2. Connected actual private-buffer NAND cache read/write builders through actual
   bus, HAL and backend. Supplied copy services verify pre-copy/copy-back ordering
   and exact bytes. DMA payload movement is intentionally not simulated; zero
   results and sentinel read buffers are control-path fixtures, not NAND data.
   Actual failures reach distinct private-buffer assertions without read copy-back.
3. Verified that DMA and controller waits each receive the full timeout budget.
   Authored timestamp sequences can reach both inclusive limits and still return
   zero; no physical time calibration or global transfer deadline is claimed.
4. All 28 cases pass in 11,754 steps (maximum 567). The prior 90-case QSPI native
   report reproduces byte for byte, and both earlier QSPI/backend reports remain
   exactly reproducible. Twenty-two new host checks bring the suite to 1,185
   passing tests. Twenty-four guarded code spans/exports and three data guards
   are recorded in [analysis/QSPI_DMA_INTEGRATION.md](analysis/QSPI_DMA_INTEGRATION.md)
   and [analysis/qspi-dma.json](analysis/qspi-dma.json).
   Complete page/board integration and physical DMA/IRQ/cache coherency,
   persistence/restoration/standalone boot remain open. No device was accessed.

## 2026-11-17 — original NAND platform initialization and pin controls

1. Executed actual grouped six-bit and 23-record table-driven pin helpers.
   Verified shared fields, selector bounds, ignored P1 bit 11, unmasked
   table-helper values and distinct paired read-modify-write sequences. The
   records identify software fields, not physical package/PCB pin mappings.
2. Executed complete selected NAND bus initialization through actual clock,
   pin controls, QSPI and DMA init. Register 0x9a00000c bit 0x200 is cleared
   then set in two operations; fences remain recorded ordering markers.
   Original adjacent DMA descriptors at 0x80de645c/0x80de64a0 use 68-byte observed
   backing and original registry/owner/context links. Startup-zero provenance
   is pinned by the original zero-table record, not unreadable Ghidra BSS bytes.
3. Connected initialization to private-buffer read/write and executed the actual
   bus-triggered reinitialization path before transfer. Lower cache/copy/clock
   inputs and peripheral effects remain authored; no physical DMA or board boot
   is established.
4. All 47 cases pass in 11,934 steps (maximum 1,037). The prior 90/28-case native
   reports remain byte-for-byte identical. Twenty-five new host checks bring
   the suite to 1,210 passing tests. Twenty-eight code guards/exports and five
   data guards are in [analysis/NAND_PLATFORM_AND_PINS.md](analysis/NAND_PLATFORM_AND_PINS.md),
   [analysis/nand-pins.json](analysis/nand-pins.json) and
   [analysis/nand-platform.json](analysis/nand-platform.json).
   Complete page/ECC/board integration, physical pin/DMA/IRQ/coherency,
   persistence/restoration and standalone boot remain open. No device accessed.

## 2026-11-17 — connected NAND page read, BBT, status FIFO and DMA

1. Connected actual page read to actual BBT page/block remapping, page-load,
   status and quad-cache builders, busy loop, bus, QSPI/FIFO/DMA and selected
   full platform initialization. Deferred initialization occurs inside the
   first bus after remapping. No intermediate command helper is replaced.
2. Verified direct/private threshold 31/32, mapped plane-bit changes, reserved
   and geometry boundaries, unsupported-family retry selection, ECC transfer
   before -101, alternate DMA tracking and original failure assertions.
3. Both complete 2,000-poll cases confirm timeout can still lead to read success:
   the busy helper preserves ff and returns zero. An ECC-bad final status is
   discarded before the caller's ECC policy. Physical data delivery is unproven.
4. All 31 cases pass in 1,418,115 steps (maximum 678,807); prior 90/28/47-case
   native reports reproduce byte for byte. Twenty host checks bring the suite
   to 1,230 passing tests. Thirty-seven code/export and eight data ranges are
   pinned in [analysis/NAND_READ_STACK.md](analysis/NAND_READ_STACK.md) and
   [analysis/nand-read-stack.json](analysis/nand-read-stack.json).
   Connected program/erase/copy and supported-family retry, physical chip/BBT/
   ECC/board/DMA/coherency, persistence/restoration and standalone boot remain
   open. All peripheral/service inputs are authored. No device accessed.

## 2026-11-17 — connected NAND page program, guard, FIFO and DMA

1. Connected actual page program to actual BBT mapping, write-enable, quad
   cache-load, program-execute and status builders, platform/bus/QSPI/FIFO/DMA.
   Direct writes capture caller bytes; private writes copy before submission and
   execute original DMA setup/wait. No hardware movement/persistence is claimed.
2. Verified the mapped-page guard boundary (logical 319 -> physical 447 rejected;
   logical 320 -> physical 512 allowed), mapped plane bit and deferred platform
   initialization. Wrapping column+length arithmetic admits column fffffff0 with
   length 64 and submits it to QSPI; physical wire/device effects are unverified.
3. Three complete 2,000-poll cases preserve ff at timeout, including a final ready
   status. Program returns -102, unlike the connected read's possible success.
   Lower failures stop at original bus assertions; failed cache transfer never
   submits program-execute. Status inputs and leaf services remain authored.
4. All 27 cases pass in 2,087,540 steps (maximum 679,083); previous 90/28/47/31-case
   reports reproduce byte for byte. Eighteen new host checks bring the suite to
   1,248 passing tests. Thirty-nine code and eight data ranges, fresh exports,
   model and observations are recorded in
   [analysis/NAND_PROGRAM_STACK.md](analysis/NAND_PROGRAM_STACK.md) and
   [analysis/nand-program-stack.json](analysis/nand-program-stack.json).
   Connected erase/copy/OOB, supported-family retry through the HAL and physical
   corroboration/persistence/restoration/standalone boot remain open.

## 2026-11-17 — connected NAND erase, copy and OOB patch

1. Connected actual erase/page-copy/copy-with-OOB roots to original BBT mapping,
   builders, both busy loops, platform, bus and QSPI/FIFO. OOB uses hardcoded
   opcode 0x34 and forced-direct quad data; the mapped source page selects its
   plane bit. Zero OOB length still submits the patch; count 65 is rejected.
2. Verified mapped source/destination protection, geometry/reserved boundaries,
   deferred initialization, ECC rejection before enable and original assertions.
   Complete erase budgets (4,000 delay or 20 sleep polls) reject final ready
   status at the limit. Both copy phases retain their own 2,000-poll budget.
3. A source timeout can still reach program-execute and return zero if the
   destination later reports ready; destination timeout returns -102. The case
   with both timeouts executes 4,000 actual status transactions. No physical
   cache, copy, erase, persistence or hardware access is claimed.
4. All 64 cases pass in 5,534,722 steps (maximum 1,353,573). Prior 90/28/47/31/27
   native reports reproduce byte for byte. Twenty-seven new host tests bring
   the suite to 1,275 passing tests. Forty-five code ranges/exports and eight
   data ranges are recorded in
   [analysis/NAND_ERASE_COPY_STACK.md](analysis/NAND_ERASE_COPY_STACK.md) and
   [analysis/nand-maintenance-stack.json](analysis/nand-maintenance-stack.json).
   Supported-family retry/UID through the HAL, higher storage and physical
   corroboration/persistence/restoration/standalone boot remain open.

## 2026-11-17 — connected supported-family retry, page recovery and UID export

1. Connected actual retry setter/compatibility/retry/reset check, page-read ECC
   recovery, UID acquisition and selected ioctl export through original platform,
   builders, bus and QSPI/FIFO. A recovered private read also connects actual
   DMA. Eleven original descriptor/name/sequence sets are guarded; only candidate
   3 matches retry compatibility. Feature/UID/peripheral effects remain authored.
2. Confirmed five verification mismatches still return zero, allowing retry/reset
   checks to report success with unchanged level. Real restoration HAL failure
   instead asserts after retry_valid. Complete busy timeouts can still produce
   successful retry or UID publication through the connected stack.
3. Original UID complement selection executes through first/second/sixteenth or
   sixteen invalid FIFO copies. Actual ioctl exports fresh, stale or zero-length
   state. Cache assertion follows length clear/zeroing; earlier failure preserves
   prior bytes. Combined external BBT/UID guards respect their exact adjacency.
4. All 67 cases pass in 1,565,265 steps (maximum 679,078); prior 90/28/47/31/27/64
   native reports reproduce byte for byte. Thirty new host tests bring the suite
   to 1,305 passing tests. Fifty-two code ranges/exports and 39 data ranges are in
   [analysis/NAND_RETRY_UID_STACK.md](analysis/NAND_RETRY_UID_STACK.md) and
   [analysis/nand-identity-stack.json](analysis/nand-identity-stack.json).
   No physical UID/ECC/flash evidence or device access is claimed. Higher storage,
   BBT provenance/repair, concurrency/coherency/IRQ, persistence, device-specific
   backup/restoration and standalone boot remain open.

## 2026-11-17 — connected NAND partition and RTOS-context dispatch

1. Connected original partition read/ioctl and original operation-table read/ioctl
   callbacks through context selection, mutex wrappers and actual lower BBT/page/
   command/platform/QSPI/DMA. IRQ/context leaves and mutex results are supplied;
   actual selection/lock/unlock bodies execute. Root/ops/callback missing paths
   are covered without replacing a valid callback.
2. Confirmed page rebasing before BBT, extent-independent reads, wrapping page
   addition and caller argument rebasing before missing-driver failure. Format
   executes two actual guarded erase calls, ignores both errors and returns zero.
3. All 39 cases pass in 63,953 steps (maximum 7,925); prior 354 native cases
   reproduce byte for byte. Nineteen new host checks bring
   the suite to 1,324 passing tests. Fifty-five code/export and ten data hashes
   are recorded in [analysis/NAND_DISPATCH_STACK.md](analysis/NAND_DISPATCH_STACK.md)
   and [analysis/nand-dispatch-stack.json](analysis/nand-dispatch-stack.json).
   EFTL mapped/page/OOB integration is next. Driver binding/RTOS/peripheral inputs
   remain authored; concurrency, physical persistence/restoration/boot are open.

## 2026-11-17 — connected ready EFTL translation and OOB extraction to QSPI

1. Connected actual ready EFTL read/translation/page/OOB/extraction through
   partition, original callbacks/context/mutex, BBT/page, bus/QSPI/FIFO/DMA.
   Original 2,048-byte/64-page geometry is used with authored eight-slot mapping
   and explicitly identified OOB metadata variants. Ready state is supplied.
2. Verified multi-page/cross-block output offsets, gap ff fill/prefix return,
   missing-driver fast bypass and lower ECC failure after buffer modification.
   OOB scratch reaches actual extraction; page errors skip output extraction
   even after scratch changes. Direct FIFO data and DMA sentinel remain fixtures.
3. All 32 cases pass in 78,825 steps (maximum 4,224); prior 393 native cases
   reproduce byte for byte. Nineteen new host checks bring the suite to 1,343
   passing tests. Sixty code/export and ten data hashes are in
   [analysis/EFTL_QSPI_STACK.md](analysis/EFTL_QSPI_STACK.md) and
   [analysis/eftl-qspi-stack.json](analysis/eftl-qspi-stack.json).
   Higher storage entry/bounds, mapping reconstruction/provenance, physical
   persistence/restoration/boot and concurrency/coherency remain open.

## 2026-11-17 — registered storage read/bounds through ready EFTL and NAND/QSPI

1. Connected original storage read and owner/bounds helper through the original
   EFTL descriptor callback, ready logical map, page/partition/callback/context/
   BBT/page/bus/QSPI/FIFO and selected DMA. Original 16-row partition/backend
   bytes are cloned and verified; nvms/envbak/recovery are selected. Registry
   binding, ready map, one-MiB runtime capacity and span variants are authored.
2. Verified end/overflow count clipping, zero-size interior versus end behavior,
   missing-owner and original handle/output assertions. The upper storage wrapper
   accepts EFTL short/zero returns after gap fill; negative lower errors cross
   both layers and may follow caller-buffer modification.
3. All 24 cases pass in 37,927 steps (maximum 3,765); prior 425 native cases
   reproduce byte for byte. Eighteen new host checks bring the suite to 1,361
   passing tests. Sixty-two code/export and twelve data hashes are in
   [analysis/STORAGE_EFTL_STACK.md](analysis/STORAGE_EFTL_STACK.md) and
   [analysis/storage-eftl-stack.json](analysis/storage-eftl-stack.json).
   Selected storage reads now reach original lower control code. Broader callers,
   registry/map reconstruction, write/repair atomicity and physical corroboration/
   concurrency/coherency/persistence/backup/restoration/standalone boot remain open.

## 2026-11-17 — connected upper storage program/logical erase/rewrite and full pages

1. Connected actual upper storage mutation APIs, original EFTL callbacks/writer,
   OOB packing and free-block selection through NAND partition/callback/context/
   mutex/BBT/program/erase/bus/QSPI/TX DMA. Partial caller data fills a complete
   2,048+64-byte page; direct FIFO captures all bytes and private DMA stages the
   full page. The 2,112-byte private backing is authored, not allocation proof.
2. Verified existing mapping, first-page erase, actual free-block selection and
   mapping publication, sequence/no-free failures and logical erase's one-byte-ff
   writer path. Two-block erase returns caller byte count after two erase/program
   sequences. Rewrite's original four-byte callback branches to program; it adds
   no replacement transaction in the existing-page fixture.
3. Original flag update precedes NAND mutex/transfer and persists after selected
   assertions. Readback and status-error bad-mark/relocation paths remain deferred
   and excluded explicitly. Supplied ready registry/map/flags/counters, peripherals
   and leaf services establish no physical persistence or atomicity.
4. All 36 cases pass in 266,399 steps (maximum 54,825); prior 449 native cases and
   metadata-adjusted mutation execution reproduce byte for byte. Twenty new host
   checks bring the suite to 1,381 passing tests. Seventy-six code/export and
   twelve data hashes are in [analysis/EFTL_MUTATION_STACK.md](analysis/EFTL_MUTATION_STACK.md)
   and [analysis/eftl-mutation-stack.json](analysis/eftl-mutation-stack.json).
   Readback/relocation/bad marking, broader allocator/map reconstruction, complete
   concurrency/coherency/IRQ, physical corroboration/backup/restoration/boot remain open.

## 2026-11-18 — enabled EFTL readback, checksum and mapping publication

1. Connected enabled write readback through original NAND page/OOB extraction
   and checksum, including selected bidirectional DMA control. Tag/checksum pass
   does not compare logical block identity: a valid logical-7 record is accepted
   while writing logical zero. Cache bytes remain authored, not physical data.
2. Failed check after free-block program leaves its flag advanced without new
   RAM mapping publication. Private RX models no movement and exposes stale TX
   bytes in the selected fixture; this is a model boundary, not a device finding.
3. All 16 cases pass in 799,362 steps (maximum 57,438); prior 485 native cases
   reproduce byte for byte. Twelve host checks bring the suite to 1,393 passing
   tests. Seventy-seven code/export and twelve data hashes are recorded in
   [analysis/EFTL_READBACK_STACK.md](analysis/EFTL_READBACK_STACK.md) and
   [analysis/eftl-readback-stack.json](analysis/eftl-readback-stack.json).
   I/O-error relocation/bad marking, prefix copying, atomicity and physical
   corroboration/restoration/standalone boot remain open.

## 2026-11-18 — original bad marking and bounded zero-prefix relocation

1. Connected original repair, bad-mark adapter and three-page NAND marker writes
   through the actual lower stack. Generic ioctl/context/mutex and fast paths
   execute. Marker failure is not propagated by the void EFTL adapter; repair
   can return a selected block while marking the old block failed.
2. Verified no-free retirement, erase-failure mark/reselect and successful first-
   page relocation/retry/publication. Readback I/O error enters real repair, unlike
   tag/checksum rejection. Prefix allocation failure stops at the original assert
   after RAM bad-flag update and new-block erase; successful prefix copy is deferred.
3. All 22 cases pass in 801,098 steps (maximum 112,664); prior 501 native cases
   reproduce byte for byte. Sixteen host checks bring the suite to 1,409 passing
   tests. Eighty code/export and twelve data hashes are in
   [analysis/EFTL_REPAIR_STACK.md](analysis/EFTL_REPAIR_STACK.md) and
   [analysis/eftl-repair-stack.json](analysis/eftl-repair-stack.json).
   Ready maps/flags, statuses/peripherals and leaf services remain authored.
   Successful prefix migration, recursive repair, complete atomicity/concurrency,
   physical marking/persistence/backup/restoration/standalone boot remain open.

## 2026-11-18 — prefix migration, heap lifetime and recursive EFTL repair

1. Executed original one/two-page prefix copying through NAND/QSPI, including
   saving/restoring the pending 2,112-byte page at supplied allocator/copy/free
   boundaries. Prefix mapping publication precedes the caller's pending-page
   retry. Direct FIFO observations preserve distinct copied page bytes/order.
2. Verified prefix logical-ID rejection and selected bad-tag/checksum acceptance;
   this path checks different metadata from ordinary write readback. Read errors
   and second-page mismatches restore/free pending data without new publication.
   Prefix-program failure restores/frees before recursive relocation; selected
   success, no-free and recursive allocation failure preserve precise lifetimes.
3. All 20 native cases pass in 3,211,729 steps (maximum 323,829); prior 523 native
   cases reproduce byte for byte. Eighteen host checks bring the suite to 1,427
   passing tests. Eighty code/export and twelve data hashes are in
   [analysis/EFTL_PREFIX_STACK.md](analysis/EFTL_PREFIX_STACK.md) and
   [analysis/eftl-prefix-stack.json](analysis/eftl-prefix-stack.json).
   Generic RX still models no DMA movement and can copy stale TX bytes. Source
   cache pages, maps/statuses/peripherals and leaf services remain authored.
   Larger/combined readback-repair paths, persistent atomicity/concurrency and
   physical corroboration/backup/restoration/standalone boot remain open.

## 2026-11-18 — combined prefix repair, readback and repeated relocation

1. Connected prefix migration with enabled current-page readback. Bad final
   tag/checksum returns `-2` without rolling back the prefix's already published
   RAM map. Retry I/O/program failure with no free block can leave that map
   naming a block whose flag is now bad. A second free block permits another
   selected outer relocation; inner recursive-prefix repair is covered too.
2. Traced failed OOB readback updating shared scratch before repair saves it:
   captured pending-page retries contain those supplied OOB bytes. Final
   readback inputs are independent authored bytes; this establishes data flow,
   not physical corruption, persistence or a device accepting inconsistent media.
3. All 20 native cases pass in 4,426,280 steps (maximum 381,917). The runner and
   eighty original guarded code ranges are unchanged from the prefix pass.
   Sixteen host checks bring the suite to 1,443 passing tests. Evidence and the
   same code/export plus twelve data hashes are in
   [analysis/EFTL_REPAIR_READBACK.md](analysis/EFTL_REPAIR_READBACK.md) and
   [analysis/eftl-repair-readback.json](analysis/eftl-repair-readback.json).
   Generic DMA still models no movement and can expose stale buffer data.
   Larger/further failure paths, persistent atomicity/concurrency, physical
   corroboration/backup/restoration/standalone boot remain open.

## 2026-11-18 — EFTL map scan through original NAND marker and OOB reads

1. Connected the original scanner and bad-block adapter through ioctl 10, actual
   three-page NAND marker checking, OOB extraction, partition/context/mutex,
   BBT/page/bus/QSPI and selected DMA control. The first non-ff marker pair
   returns 103; negative marker-read errors trigger erase even in first-scan mode.
2. Verified first-encountered duplicate retention through actual OOB transport,
   skipping a marked old candidate, partial mapping after OOB errors, positive
   marker handling in repair mode and erase-failure retry/zero-return behavior.
   Source marker/OOB bytes and erase outcomes are independent authored inputs;
   this is direct scan execution, not persistent reboot recovery.
3. All 22 native cases pass in 156,671 steps (maximum 19,315); all 563 previous
   native cases reproduce byte for byte with the extended runner. Eighteen host
   checks bring the suite to 1,461 passing tests. Eighty-three code/export and
   twelve data hashes are in [analysis/EFTL_SCAN_STACK.md](analysis/EFTL_SCAN_STACK.md)
   and [analysis/eftl-scan-stack.json](analysis/eftl-scan-stack.json).
   Full initializer/geometry/scan/retry connection to this lower stack, physical
   persistence/BBT provenance, concurrency and backup/restoration/boot remain open.

## 2026-11-18 — full selected EFTL initialization through NAND/QSPI

1. Connected original lookup/geometry, context reset, allocation/fill, generic
   format, scan/retry and lazy readiness through original NAND/BBT/QSPI. The
   registry row and eight-block partition are authored; geometry ioctls execute
   against the original chip descriptor. IRQ-context FIFO and normal-context
   stale-DMA cases remain distinct, without invented physical DMA movement.
2. Verified forced marked-buffer cleanup/reuse, all three null-allocation fill
   stops, marker/repeated-call guards, missing-registry assertion and scan-error
   live buffers. Positive first-scan reset reaches actual repair scan. A repair
   returning zero with eight reserved blocks can publish global readiness with
   capacity zero. OOB error leaves an initially clear ready byte clear, while
   failed forced eager reinitialization retains an already-set ready byte and
   the old capacity even though its context marker is zero.
3. All 23 native cases pass in 648,613 steps (maximum 83,438); all 585 previous
   native cases reproduce byte for byte. Nineteen host checks bring the suite to
   1,480 passing tests. Eighty-nine code/export and
   twelve data hashes are in
   [analysis/EFTL_BOOTSTRAP_STACK.md](analysis/EFTL_BOOTSTRAP_STACK.md) and
   [analysis/eftl-bootstrap-stack.json](analysis/eftl-bootstrap-stack.json).
   Registry/probe/BBT startup, wider partitions/heap generations, persistence,
   concurrency, physical backup/restoration and standalone boot remain open.

## 2026-11-18 — original NAND candidate probing through QSPI FIFO

1. Connected original per-candidate platform/clock/pin/DMA setup, five-byte ID
   transport/matching, reset and feature write/readback through the actual bus
   and QSPI HAL. All eleven original candidates are exercised with authored
   FIFO IDs. Candidate bus words 104/83 select different original clock branches;
   these are software selector observations, not physical clock measurements.
2. Distinguished real ID/reset/feature bus assertion stops from earlier supplied
   helper-error returns. Feature mismatch retains descriptor selection without
   setting boot guards. Operation-wrapper mutex creation occurs after successful
   probing; supplied power/workaround/UID/BBT error results remain unpropagated.
3. All 26 native cases pass in 256,313 steps (maximum 38,801, success on the
   33rd/final candidate attempt); all 608 previous native reports reproduce byte
   for byte. Eighteen host checks bring the suite to 1,498 passing tests.
   Native observations and 42 code/export plus 30 data hashes are recorded in
   [analysis/NAND_PROBE_STACK.md](analysis/NAND_PROBE_STACK.md) and
   [analysis/nand-probe-stack.json](analysis/nand-probe-stack.json).
   ID/register/MMIO/timer inputs, power/mutex and auxiliary UID/workaround/BBT
   services remain authored. Actual auxiliary/BBT startup, driver registry,
   physical identification, persistence and backup/restoration/boot remain open.

## 2026-11-18 — BBT recovery and mapped reads through original NAND/QSPI

1. Connected actual BBT verification/CRC, reserved-tail marker scan, backup
   reread/erase/program and following mapped reads through original NAND/bus/QSPI.
   A recovered `[1, 3, 7]` table drives caller page 600 to actual load address 792;
   inactive mapping loads 600. Record/FIFO/status inputs remain authored and
   captured erase/program commands do not mutate persistent cells in this model.
2. Verified zero return and restored active RAM mapping after actual reread ECC,
   erase and program errors; no-good/one-good tail assertions; count limits,
   accepted unsorted/duplicate records and reserved-page rejection. Direct verify
   with an already active map can fail before a NAND read; resume clears it first.
3. All 21 native cases pass in 342,220 steps (maximum 34,562). Sixteen targeted
   host checks are included in the combined 1,525-test passing suite. Eighty-seven
   code/export and fourteen data hashes are in
   [analysis/NAND_BBT_STACK.md](analysis/NAND_BBT_STACK.md) and
   [analysis/nand-bbt-stack.json](analysis/nand-bbt-stack.json).

## 2026-11-18 — original first-chip probe joined to BBT recovery

1. Replaced the selected probe's supplied BBT return with actual recovery through
   NAND/QSPI. Real no-table return 1 is ignored: the probe can return zero, set
   guard counts and let its wrapper create a mutex while BBT magic is inactive.
   Real repair errors can likewise leave active RAM mapping and probe success.
   A BBT assertion stops before guard/mutex publication, after descriptor selection.
2. Executed the actual first-chip unsupported-family workaround branch and its
   compatibility checks. UID/power/mutex and library/peripheral effects remain
   supplied; supported-family workaround and actual UID integration stay open.
3. All 12 native cases pass in 235,814 steps (maximum 37,339). Eleven targeted
   host checks join the same 1,525-test suite. Ninety-three code/export and 36
   data hashes are in [analysis/NAND_PROBE_BBT_STACK.md](analysis/NAND_PROBE_BBT_STACK.md)
   and [analysis/nand-probe-bbt-stack.json](analysis/nand-probe-bbt-stack.json).
   Both macroblocks retain authored read-only record inputs and establish no
   physical table provenance, persistent repair or standalone boot/recovery.
   All 634 previous native reports reproduce byte for byte with the extended
   runner and refactored probe model; both new evidence files reproduce exactly.

## 2026-11-18 — original UID joined to probe and BBT recovery

1. Connected original UID acquisition/verification through platform/QSPI FIFO
   inside the first-chip probe, before ordinary feature programming and actual
   BBT recovery. First, second and sixteenth complement-valid copies publish
   length 16. All-invalid copies clear length while probe/BBT can still succeed.
2. Selected early feature/ECC errors preserve authored prior length 17 and UID
   sentinel bytes. Original ioctl 24 after successful probe exports that retained
   state; successful acquisition exports 16 verified bytes. This establishes
   error-state behavior over authored inputs, not physical UID provenance.
3. Eleven native cases pass in 245,971 steps (maximum 34,710), including backup
   repair, actual erase failure, ignored no-table result and wrapper mutex order.
   Ninety-eight code/export and 37 data hashes accompany
   [analysis/NAND_PROBE_UID_BBT.md](analysis/NAND_PROBE_UID_BBT.md) and
   [analysis/nand-probe-uid-bbt.json](analysis/nand-probe-uid-bbt.json).

## 2026-11-18 — supported-family workaround and UID inside original probe

1. Joined actual candidate-3 compatibility/reset/E0-level and UID bodies to
   original probe/platform/FIFO. Original descriptor/sequence bytes remain
   unchanged. Reset opcodes 66/99 and requested delays precede E0 handling and
   UID; ordinary feature programming subsequently restores B0 to 0x19.
2. E0=2, second-attempt confirmation and five ignored/unconfirmed writes now run
   inside the probe. Five mismatches can leave E0=2 with successful probe and
   valid UID. Early UID errors again permit subsequent export of authored prior
   state. This scope keeps BBT supplied for candidate 3's 4-KiB-page geometry.
3. Ten native cases pass in 131,238 steps (maximum 28,586). Forty-nine code/export
   and 31 data hashes accompany [analysis/NAND_PROBE_AUX.md](analysis/NAND_PROBE_AUX.md)
   and [analysis/nand-probe-aux.json](analysis/nand-probe-aux.json). The two scopes
   share 20 host tests in the 1,545-test suite. All 667 preceding shared-runner
   native cases reproduce byte for byte; both new evidence files reproduce.
   No hardware access or persistent media change occurred. Initial BBT creation,
   wider geometry/registry/startup and safe backup/restoration remain open.

## 2026-11-18 — original object registry lookup and insertion

1. Executed original name/type lookup and registration list bodies over authored
   60-byte objects, including first/seeded/three-node append, duplicate name/type
   and pointer rejection, and actual next/preceding-link-cell publication.
2. Verified the 32-byte comparison/31-byte copy boundary: a 32-byte name can
   register yet miss full-name lookup, and repeated full-name registration can
   publish duplicate stored prefixes. Type 279 is stored as byte 23 but misses
   lookup 279; empty names work while null inputs reach the actual assertion.
3. Existing, retried and failed mutex creation plus returned lock/unlock errors
   exercise original unchecked caller policy. Null-handle lock behavior is
   supplied, without a real RTOS/concurrency claim. All 19 native cases pass in
   16,274 steps (maximum 1,103). Forty-four code/export and 33 data hashes are in
   [analysis/NAND_OBJECT_REGISTRY.md](analysis/NAND_OBJECT_REGISTRY.md) and
   [analysis/nand-object-stack.json](analysis/nand-object-stack.json).

## 2026-11-18 — outer NAND driver root through probe/UID/BBT/registry

1. Joined original root initializer and operation-table callback to actual
   probe/wrapper/platform/QSPI/UID/BBT and object registration. Original tables
   remain unchanged. Real lookup after return retrieves the allocated object
   with its original method table bound; seeded append and other-type coexistence
   also execute. Property/heap/mutex/library/peripheral effects remain supplied.
2. Followed actual inner feature failure to outer -6; property/driver-mutex/BBT
   assertions stop before allocation. Object allocation failure retains completed
   inner state. Duplicate registration returns -11 and leaves the newly allocated
   object live but unlinked, while existing lookup still returns the prior object.
3. Actual no-BBT and backup-repair-error results still allow successful root
   registration. Early UID errors can preserve and later export authored old UID
   bytes even after registration. These are controlled RAM/caller contracts,
   without physical UID, persistent media or standalone boot evidence.
4. All 14 native cases pass in 245,078 steps (maximum 40,092). The two scopes add
   25 host tests to the 1,570-test suite. All 688 preceding shared-runner native
   reports reproduce byte for byte, as do both new evidence files. One hundred
   one code/export and 38 data hashes accompany
   [analysis/NAND_DRIVER_ROOT_STACK.md](analysis/NAND_DRIVER_ROOT_STACK.md) and
   [analysis/nand-root-stack.json](analysis/nand-root-stack.json). Initial BBT
   creation, wider geometry, registry removal/lifetimes/concurrency, broader
   storage/startup, real persistence and safe backup/restoration remain open.

## 2026-11-18 — original object opening, reference counters and ioctl policy

1. Executed original register-and-open/open/ioctl bodies with authored method
   callbacks. Missing open callback/table can return zero without incrementing
   count; subsequent ioctl rejects the unopened object. Repeated positive-count
   open skips the callback. Negative and signed-overflow count fixtures also
   distinguish success from a usable positive reference count.
2. Real registration precedes open: callback error leaves a linked zero-count
   object; duplicate registration's -11 becomes wrapper -1 without reopening.
   Ioctl forwarding preserves supplied callback output even when it returns an
   error. Null object inputs stop at their original assertions.
3. All 17 native cases pass in 12,660 steps (maximum 922). Forty-seven code/export
   and 35 data hashes accompany [analysis/NAND_OBJECT_OPEN.md](analysis/NAND_OBJECT_OPEN.md)
   and [analysis/nand-object-open.json](analysis/nand-object-open.json). Close,
   decrement, removal and concurrent ownership are still outside this pass.

## 2026-11-18 — consumers of the actual registered NAND object

1. Added explicit post-root consumer calls through original generic open/ioctl,
   original NAND methods, context/mutex wrappers and chip geometry/BBT queries.
   Original root/probe/UID/BBT/registration still execute first. Successful root
   return and later consumer returns/assertions are recorded separately.
2. Geometry commands 0x1001/0x1002 issue actual queries 13/2/1/14, publishing the
   selected descriptor ID, page-size times count and actual active-BBT byte.
   No-BBT startup can publish capacity with active byte zero. IRQ/scheduler
   contexts bypass locks; acquire/release assertions leave output unpublished.
3. Commands 0x1003, invalid command and null output cover selected no-op/error
   paths. Original suspend/resume methods return zero without transfers for
   the selected non-null object; original owner strings identify those methods.
   Other NAND partition/data paths remain separate.
   Authored callback/RTOS/peripheral/media inputs do not prove physical operation.
4. All 15 native cases pass in 261,061 steps (maximum 21,629). One hundred eight
   code/export and 44 data hashes accompany
   [analysis/NAND_OBJECT_CONSUMER.md](analysis/NAND_OBJECT_CONSUMER.md) and
   [analysis/nand-object-consumer.json](analysis/nand-object-consumer.json). The
   two scopes add 26 host tests to the 1,596-test suite. All 721 preceding shared-
   runner native reports reproduce byte for byte; both evidence files reproduce.
   Close/removal/reclamation/concurrency, wider startup/storage integration,
   initial BBT provenance, persistence and safe device restoration remain open.

## 2026-11-18 — main-image object close, reference and dispatch policy

1. Followed original owner-name references into the main image and executed its
   generic open/close/write/ioctl/active bodies with authored objects/callbacks.
   Only the last close calls the backend. That close decrements first, so a
   backend error leaves count zero; a missing close callback instead leaves a
   positive count unchanged despite zero return. Active and later operations
   distinguish those states. Negative/overflow counts are explicit fixtures.
2. Verified write/ioctl tail forwarding, supplied status/effect propagation,
   missing methods, null assertions and ABI/buffer guards. Original main owner
   strings identify the APIs; removal, deallocation and RTOS/concurrent ownership
   remain outside this pass. The existing boot runner/vectors are unchanged.
3. All 26 native cases pass in 691 steps (maximum 84). Five code/export and four
   data hashes accompany [analysis/MAIN_OBJECT_LIFECYCLE.md](analysis/MAIN_OBJECT_LIFECYCLE.md)
   and [analysis/main-object-lifecycle.json](analysis/main-object-lifecycle.json).

## 2026-11-18 — original main NAND methods behind object consumers

1. Bound an authored object to the original main NAND method table and executed
   actual main generic consumers plus original NAND open/close/ioctl. Repeated
   references defer close; final close/reopen executes the original methods.
   The original +8 write slot is null and real generic write returns zero without
   a backend transfer. Main probe/registration and physical teardown are unproven.
2. Original geometry ioctl propagates supplied lower-query responses/errors at
   each of four positions, writing output only after all succeed. Covered alias,
   no-op, invalid/null output, zero BBT flag and explicit multiplication wrap.
   Original property/method/operation tables stay unchanged; lower driver query
   behavior remains supplied, unlike the earlier fully joined boot NAND scope.
3. All 15 native cases pass in 1,430 steps (maximum 157). Eight code/export and ten
   data hashes accompany [analysis/MAIN_NAND_OBJECT.md](analysis/MAIN_NAND_OBJECT.md)
   and [analysis/main-nand-object.json](analysis/main-nand-object.json). The two
   scopes add 24 host tests to the 1,620-test suite; both evidence files reproduce.
   Main lower-driver/probe/registry integration, removal/reclamation/concurrency,
   persistence, initial BBT provenance and safe backup/restoration remain open.

## 2026-11-18 — main geometry through actual context/chip/BBT-active bodies

1. Replaced supplied main lower geometry results with original lower/context/
   lock/chip switch and BBT-active code. Two unchanged original descriptors
   yield 2-KiB/128-MiB and 4-KiB/512-MiB software geometry. Selected pointer,
   mutex/RTOS effects and BBT magic remain authored; no probe/media/CRC runs.
2. Checked exact/wrong/inactive magic, no selected chip, normal/IRQ/scheduler/
   absent-mutex paths and acquire/release assertions. Failure leaves geometry
   output unpublished; a real no-chip result still traverses normal release.
3. All 13 native cases pass in 4,213 steps (maximum 499). Fourteen code/export
   and 13 data hashes accompany
   [analysis/MAIN_NAND_QUERY_STACK.md](analysis/MAIN_NAND_QUERY_STACK.md) and
   [analysis/main-nand-query-stack.json](analysis/main-nand-query-stack.json).

## 2026-11-18 — main root/registry/PM publication joined to geometry consumers

1. Executed original main root and operation initializer, actual main registry
   lookup/duplicate/insertion and subsequent object consumers. Probe, BSP
   property/heap/RTOS/library/PM-binding services remain supplied. A supplied
   successful probe publishes an original descriptor; actual candidate search,
   UID, BBT recovery and bus initialization remain outside this scope.
2. Real registration precedes cached-object publication, then a dev_nand_pm
   property lookup and binding call. A supplied -9 return from that call is
   ignored. Missing PM property asserts after registry/cache publication.
   Duplicate registration retains an unlinked allocation but skips cache/PM;
   probe, allocation, driver-mutex and property failures expose earlier stages.
3. All 12 native cases pass in 4,763 steps (maximum 725). Eighteen code/export
   and 16 data hashes accompany [analysis/MAIN_NAND_ROOT_STACK.md](analysis/MAIN_NAND_ROOT_STACK.md)
   and [analysis/main-nand-root-stack.json](analysis/main-nand-root-stack.json).
   The two scopes add 24 host tests to the 1,644-test suite. All 41 prior main-
   object native reports reproduce byte for byte; both new evidence files
   reproduce. Existing guard/log values are preserved. Actual main probe/UID/
   BBT/platform/media, wider storage/startup, PM internals, reclamation/concurrency
   and safe physical backup/restoration/boot remain open.

## 2026-11-18 — actual main candidate probe, ID/reset builders and feature policy

1. Extracted the original main-image eleven-chip table independently of the boot
   table, including descriptor/feature/geometry/UID/reset fields and hashes.
   Actual main probe, matcher and ID/reset builders execute over the unchanged
   descriptors and bus binding. Bus callbacks, regulator/feature services and
   workaround/UID/BBT bodies remain supplied; delay arguments are observed,
   without electrical/timing validation.
2. Selected all eleven candidates, round-two and final-33rd-attempt matches;
   observed real no-match -4, caller/builder assertions and feature write -5,
   read -6 and mismatch -7. Missing regulator continues; selected negative
   supplied power/auxiliary return-register values are ignored. Supplied BBT
   result 1 with zero magic still permits success and actual guard publication.
   UID's status convention and real BBT recovery are not established here.
3. All 24 native cases pass in 13,623 steps (maximum 2,091). Eighteen code/export
   and 35 data hashes accompany [analysis/MAIN_NAND_PROBE.md](analysis/MAIN_NAND_PROBE.md),
   [analysis/main-nand-probe.json](analysis/main-nand-probe.json) and
   [analysis/main-nand-chips.json](analysis/main-nand-chips.json).

## 2026-11-18 — actual main probe joined to root publication and geometry

1. Replaced the supplied probe in a new connected scope with actual candidate
   detection/ID/reset/feature policy, followed by original root/wrapper/registry/
   cache/PM publication and subsequent open/geometry/close callers. Geometry now
   follows the descriptor selected by authored ID responses: first-chip 128 MiB
   and candidate-3 512 MiB. Supplied no-BBT still registers with inactive geometry.
2. Real no-match and feature-mismatch results become outer -6 before allocation;
   only mismatch retains selection. Append/duplicate, existing mutex, allocation
   failure and late PM assertion preserve their distinct original state. A
   successful probe and guard counts do not imply successful object/cache/PM
   publication or active BBT.
3. All 10 native cases pass in 8,732 steps (maximum 2,003). Twenty-two code/export
   and 38 data hashes accompany [analysis/MAIN_NAND_PROBE_ROOT.md](analysis/MAIN_NAND_PROBE_ROOT.md)
   and [analysis/main-nand-probe-root.json](analysis/main-nand-probe-root.json).
   Both evidence files and inventory reproduce; all 66 prior main native cases
   reproduce byte for byte. Existing configuration/guard/log values are preserved.
   The two scopes add 24 host checks; all 1,668 tests pass. Main bus/platform/
   feature transport, actual main UID/workaround/BBT, broader storage/startup,
   PM internals, reclamation/concurrency and physical restoration/boot remain open.

## 2026-11-18 — original main bus/platform and feature packets

1. Executed actual main bus init/transfer and feature read/write builders over
   supplied HAL/revision/DMA/pin/copy services and authored MMIO. Clock-word
   boundaries, original controller/DMA-link publication, ignored initialization
   statuses, normalized direction/dummy fields, direct/bounce thresholds,
   copying and partial receive effects now have main-image native evidence.
2. Disabled flag 0x80c10e39 returns -1 before pending reinitialization is cleared
   or any revision/command call. Otherwise reinitialization flag 0x80c10e38 is
   cleared before actual init. Init itself preserves both flags. HAL failures
   stop at distinct original transport assertions; disabled feature calls reach
   actual builder assertions. No assertion body or physical peripheral runs.
3. All 35 native cases pass in 3,168 steps (maximum 200), with four code/export
   and two original data hashes. The direct fixture clones the first descriptor
   to vary its bus word; original source/binding bytes remain guarded. See
   [analysis/MAIN_NAND_BUS.md](analysis/MAIN_NAND_BUS.md) and
   [analysis/main-nand-bus.json](analysis/main-nand-bus.json).

## 2026-11-18 — main probe/platform/bus/feature path through root consumers

1. Connected actual main bus initialization/packet conversion and feature
   builders to original probe/matcher/ID/reset, root/wrapper/registry/cache/PM
   publication and subsequent open/geometry/close. All eleven unchanged original
   descriptors now drive their own bus clock policy, feature packets and actual
   geometry queries. HAL/FIFO/DMA, revision, power, UID/workaround/BBT and
   BSP/RTOS/heap/library/PM services remain supplied.
2. Real HAL command/data faults stop inside transport. Authored disabled-flag
   transitions after selected commands expose actual feature-builder assertions;
   these cases do not establish an actual asynchronous setter or race. Readback
   mismatch instead returns probe -7 and outer -6 before allocation. Supplied
   no-BBT, duplicate registration and late PM assertion retain their distinct
   successful-probe state; registry publication does not imply active BBT.
3. All 25 native cases pass in 44,902 steps (maximum 4,202), with 26 code/export
   and 38 data hashes. See [analysis/MAIN_NAND_BUS_PROBE.md](analysis/MAIN_NAND_BUS_PROBE.md)
   and [analysis/main-nand-bus-probe.json](analysis/main-nand-bus-probe.json).
   Both new evidence files reproduce; all 100 earlier main native cases
   reproduce byte for byte. Parent configuration/guards/log tags are unchanged;
   narrow inherited harness hooks support the new scope. Twenty-six new host
   checks join the passing 1,694-test suite. Main HAL/FIFO/DMA and revision bodies,
   actual UID/workaround/BBT, wider storage and physical restoration/boot remain open.

## 2026-11-18 — actual main QSPI HAL, FIFO, clock and revision policy

1. Executed original main controller init, command packing/submission, count/
   readiness/completion helpers, aligned/unaligned FIFO receive/transmit, DMA
   wrappers, clock selection and revision policy. MMIO reset/status/FIFO/W1C,
   64-bit ticks/frequency, ROM string and DMA setup/wait/copy remain authored.
   Corrected Ghidra function metadata that attached the independent completion
   entry to command; imported bytes and instruction semantics remain unchanged.
2. Covered command null inputs, empty command completion, FIFO tails/counts,
   direct/data/completion timeouts, deadline rechecks, exact deadline, counter
   wrap, sub-kHz and multiplication-wrap cases. Four zero-FIFO cases stop at a
   non-progress prefix. DMA setup status is ignored while wait propagates;
   request bit is cleared and successful DMA retains count. Actual revision
   recognizes exact v1.1.03/v1.1.16 over the authored string.
3. All 89 native cases pass in 8,704 steps (maximum 410), with 14 code/export
   and two original data hashes. See [analysis/MAIN_QSPI_HAL.md](analysis/MAIN_QSPI_HAL.md)
   and [analysis/main-qspi-hal.json](analysis/main-qspi-hal.json). Actual DMA
   backend/cache, full main probe/root linkage through this HAL and physical
   operation remain open.

## 2026-11-18 — main bus and feature packets through actual HAL/FIFO

1. Joined original main bus transfer, feature builders and revision to actual
   command/FIFO/DMA-wrapper code over an authored initialized controller. This
   scope does not execute platform/probe/root. Original binding/selected source
   descriptor and revision literals remain immutable. Direct, bounce, threshold,
   old/unknown revision, unaligned, feature-byte and timeout cases execute.
2. Actual HAL timeout 3 reaches original bus assertions. Supplied DMA setup -9
   followed by successful wait can still lead to success and copyback of unchanged
   authored bounce bytes. Wait failure instead skips copyback and retains caller
   bytes, even if supplied setup already filled bounce memory. These state/status
   dependencies do not establish real DMA/media behavior.
3. All 24 native cases pass in 14,877 steps (maximum 1,846), with 18 code/export
   and four original data hashes. See [analysis/MAIN_QSPI_BUS.md](analysis/MAIN_QSPI_BUS.md)
   and [analysis/main-qspi-bus.json](analysis/main-qspi-bus.json). Both new evidence
   files and vectors reproduce; all 160 earlier main native cases reproduce byte
   for byte. Twenty-eight new host checks join the passing 1,722-test suite.
   Older shared runners are unchanged. Next: actual main DMA backend/cache,
   then full platform/probe/root through HAL and main UID/workaround/BBT/media.
4. At the user's request, recorded a rough qualitative project RE estimate of
   50–60% in [analysis/RE_STATUS.md](analysis/RE_STATUS.md). This subjective scope
   assessment has substantial uncertainty and does not measure coverage or time
   remaining. Hardware, complete pairing and safe restoration/boot are major gates.

## 2026-11-18 — actual main DMA initialization/setup/cancel/count/wait

1. Executed six original main DMA bodies over authored descriptors/MMIO/status/
   ticks and supplied cache services. Covered four recognized banks, invalid
   channels, NAND TX/RX, masks/widths, setup variants, cancellation, count-query
   null guards, primary/alternate/both status, timeout/recheck and counter wrap.
   Native wait reads both status registers before branching, despite a possible
   short-circuit impression from pseudocode. Primary clears tracking; alternate
   success and timeout retain it.
2. Main initializer differs from boot for an unrecognized base: actual code
   writes slot 28+channel and returns zero instead of calling the boot fatal
   boundary. Authored base 0x93100000/channel 5 publishes slot 33 in explicit
   35-slot guarded backing. No valid fifth bank, production allocation boundary
   or physical memory-corruption claim follows. Main IRQ remains outside scope.
3. All 46 native cases pass in 3,021 steps (maximum 204), with six code/export
   hashes. See [analysis/MAIN_DMA_BACKEND.md](analysis/MAIN_DMA_BACKEND.md) and
   [analysis/main-dma-backend.json](analysis/main-dma-backend.json). Metadata seed
   includes the reviewed complete wait-result tail; image bytes are unchanged.

## 2026-11-18 — main DMA backend joined to QSPI and NAND bounce packets

1. Connected actual main DMA init/setup/wait to original QSPI command/completion/
   DMA wrappers and selected NAND bounce packets. Two authored descriptors are
   initialized and registered at actual main table slots 26/27. Original main
   platform descriptor addresses, full probe/root, IRQ/cache bodies and physical
   DMA movement remain outside this scope.
2. Primary/alternate status preserves distinct tracking while returning zero.
   Backend and QSPI completion waits have separate budgets. Backend timeout or
   later QSPI timeout reaches original NAND bounce assertions. With no physical
   movement modeled, successful direct DMA leaves caller bytes unchanged and
   successful bounce read copies authored sentinel bytes. Software success
   does not establish delivered data or coherency.
3. All 28 native cases pass in 11,758 steps (maximum 574), with 21 code/export
   and four data hashes. See [analysis/MAIN_QSPI_DMA.md](analysis/MAIN_QSPI_DMA.md)
   and [analysis/main-qspi-dma.json](analysis/main-qspi-dma.json). Both new evidence
   files and vectors reproduce; all 273 prior main native cases reproduce byte
   for byte. The shared main HAL adds only a default I/O-filter factory hook.
   Twenty-eight new host checks join the passing 1,750-test suite. Next: actual
   main platform/DMA linkage and reinitialization, full probe/root through this
   backend, main IRQ/cache and UID/workaround/BBT/media, plus physical restoration/boot.

## 2026-11-18 — original main platform and adjacent DMA descriptor publication

1. Executed actual main platform/clock/QSPI/DMA initialization at original
   adjacent TX/RX addresses, with reciprocal controller links and actual main
   registry slots 26/27. Startup-aware facts independently place both observed
   68-byte records in a zero-table region. The record extent is an access
   boundary, not a complete allocation claim; controller initial state remains
   authored and pin/GPIO/cache/copy bodies remain supplied.
2. Covered clock boundaries, original clear-then-set board accesses, ignored
   supplied pin errors, mode-one controller retention, unchanged private bytes,
   tracking cleanup and retained pending/disabled flags. A cloned first chip
   descriptor varies only its bus word; original source/binding bytes are guarded.
3. All eight native cases pass in 2,802 steps (maximum 353), with 21 code/export
   and four data hashes. See [analysis/MAIN_NAND_PLATFORM.md](analysis/MAIN_NAND_PLATFORM.md),
   [analysis/main-nand-platform.json](analysis/main-nand-platform.json) and
   [analysis/main-nand-platform-facts.json](analysis/main-nand-platform-facts.json).

## 2026-11-18 — main platform/DMA links and reinitialized NAND bounce transfers

1. Joined actual main platform initialization and original descriptor addresses
   to NAND bus/revision/QSPI/DMA-backend bounce transfers. Deferred initialization
   follows the actual pending-flag branch. A separate case initializes first,
   then performs real reinitialization at the same addresses with preserved
   private fields. Disabled transfer retains the pending flag both before and
   after an explicit successful initialization.
2. Primary/alternate status, backend/later-QSPI timeout and retained registry/
   tracking/request-bit states execute. Physical movement is not simulated;
   successful receive may copy unchanged authored bounce sentinels. No full
   candidate probe/root, actual UID/BBT/media, IRQ/cache or hardware proof follows.
3. All 14 native cases pass in 9,235 steps (maximum 1,057), with 21 code/export
   and four data hashes. See [analysis/MAIN_NAND_PLATFORM_TRANSFER.md](analysis/MAIN_NAND_PLATFORM_TRANSFER.md)
   and [analysis/main-nand-platform-transfer.json](analysis/main-nand-platform-transfer.json).
   Startup facts, vectors and both evidence files reproduce; all 347 earlier
   main native cases reproduce byte for byte. Existing harness configuration/
   guards remain unchanged through narrow pointer/backing/I/O extension hooks.
   Twenty-four new host checks join the passing 1,774-test suite. Next: full main
   probe/root through this platform/HAL/backend and actual UID/workaround/BBT/media.

## 2026-11-18 — main probe/root through original platform and QSPI FIFO

1. Joined original main root/wrapper, all eleven candidate descriptors, matcher,
   ID/reset/feature builders, actual platform/clock/QSPI FIFO/revision and DMA
   initialization to actual registry/cache/PM publication and later object
   open/geometry/close. Descriptors/bindings are unchanged; original adjacent
   DMA records and registry links now participate in the same caller chain.
2. All eleven selections drive actual FIFO counts/bytes and software geometry.
   Append, duplicate, late PM assertion and supplied no-BBT/inactive geometry
   retain their distinct publication states. Power/pin/GPIO/workaround/UID/BBT,
   BSP/RTOS/heap/library/PM bodies remain supplied. These short forced packets
   do not execute DMA setup/wait or establish physical chip/media behavior.
3. All 15 native cases pass in 98,379 steps (maximum 11,401), with 43 code/export
   and 40 data hashes. See [analysis/MAIN_NAND_FULL_PROBE.md](analysis/MAIN_NAND_FULL_PROBE.md)
   and [analysis/main-nand-full-probe.json](analysis/main-nand-full-probe.json).

## 2026-11-18 — full main FIFO probe retries and real timeout assertions

1. Executed second-round, final-33rd and complete no-match paths with real
   platform reinitialization and ID FIFO on each attempt. All-ff responses
   leave selection/guards zero and produce outer -6 before allocation, while
   actual controller/DMA links remain. A dedicated 30,000-step bound admits
   this joined workload; previous scopes retain their default 10,000 limit.
2. Actual HAL readiness/completion loops produce transport timeout assertions.
   A feature-write completion timeout retains the modeled FIFO byte/feature
   state while guards/publication remain absent. Feature mismatch instead
   returns actual probe -7 then wrapper -6. Disabled ID, absent regulator,
   negative pin service and allocation failure expose earlier/later stages.
   Ticks, status and FIFO responses are authored; no assertion body or physical
   acceptance/recovery is established.
3. All 12 native cases pass in 85,212 steps (maximum 29,185), with the same
   guarded corpus. See [analysis/MAIN_NAND_FULL_PROBE_FAULTS.md](analysis/MAIN_NAND_FULL_PROBE_FAULTS.md)
   and [analysis/main-nand-full-probe-faults.json](analysis/main-nand-full-probe-faults.json).
   Both evidence files/vectors reproduce; all 369 earlier main native cases
   reproduce byte for byte. Parent configuration/guards/log tags are unchanged;
   narrow emulator/bound and model-initialization hooks support this scope.
   Twenty-eight new host checks join the passing 1,802-test suite. Next: actual
   main workaround/UID/BBT and page/media callers, IRQ/cache/pin bodies and physical
   backup/restoration/boot.

## 2026-11-19 — original main workaround/reset/level logic inside probe

1. Executed actual main family comparison, reset-enable/power-reset commands,
   requested delays and E0 level checking/setting inside the original platform/
   FIFO/root chain. Unsupported-family return -1 is ignored by probe. Supported
   first/second confirmation and five unconfirmed writes execute; the real setter
   still returns zero after five mismatches. UID/BBT remain supplied in this scope.
2. Actual HAL reset/completion/E0-read faults stop at original transport assertions
   before workaround return. Family names, descriptor bytes and feature sequences
   are immutable. Main identity inventory independently records all eleven UID
   flag/mode/copy/page/size/config/ECC records. FIFO/register/timing inputs and
   bounded library/power/platform services remain authored or supplied.
3. All eight native cases pass in 51,955 steps (maximum 11,317), with 54 code/export
   and 65 data hashes. See [analysis/MAIN_NAND_WORKAROUND.md](analysis/MAIN_NAND_WORKAROUND.md),
   [analysis/main-nand-aux-workaround.json](analysis/main-nand-aux-workaround.json)
   and [analysis/main-nand-identity.json](analysis/main-nand-identity.json).

## 2026-11-19 — actual main UID setup/load/busy/cache/complement checks

1. Joined original main void UID routine, feature setup/readback, page load, busy
   status and direct 32-byte cache FIFO to actual workaround/probe/root/geometry.
   First/second/sixteenth copy, no complementary copy, feature mismatch, ECC reject,
   two status reads, no-UID flag and selected Winbond/DOSILICON/ESMT descriptors
   execute. UID bytes/status/E0 are authored; BBT and library/platform services
   remain supplied, with no physical identity or media claim.
2. Handled UID errors may return normally while leaving prior UID state or length
   zero; outer probe and registration still succeed. Readiness timeout leaves
   cleared cache backing, while completion timeout retains FIFO bytes with length
   still zero. Actual transport assertions stop before normal UID completion.
   Sixteenth-copy case reads 521 total FIFO bytes; the new scope uses a 1024-byte
   aggregate trace guard, preserving the prior scope's 512-byte default.
3. All 14 native cases pass in 130,133 steps (maximum 24,357). See
   [analysis/MAIN_NAND_UID.md](analysis/MAIN_NAND_UID.md) and
   [analysis/main-nand-aux-uid.json](analysis/main-nand-aux-uid.json). Inventory,
   vectors and both evidence files reproduce; all 396 previous main native cases
   reproduce byte for byte. Narrow auxiliary/model/FIFO hooks preserve prior
   configurations and bounds. Twenty-eight new host checks join the passing
   1,830-test suite. Next: actual main BBT recovery/repair, UID export/consumers,
   page/media paths, IRQ/cache/pin bodies and physical backup/restoration/boot.

## 2026-11-19 — actual main UID export through context/chip locking

1. Joined original context query 24 and chip ioctl to the actual main UID/probe/
   platform/FIFO/root chain. Export writes the current length byte and UID bytes
   without revalidating acquisition freshness. Handled setup/ECC errors expose
   authored prior state; no valid copy exports length zero. The original no-UID
   descriptor returns -201 without writing. Generic object geometry ioctl does
   not forward this direct UID query. Copy and RTOS services remain supplied.
2. Actual context IRQ/scheduler bypass and mutex helper branches execute. Acquire
   failure stops before chip dispatch; release failure stops after bytes have
   already been copied. A geometry/open/close sequence can export repeatedly
   after generic close. Source/output guards and per-operation snapshots hold.
3. All 16 native cases pass in 141,306 steps (maximum 23,961), with 54 code/export
   and 65 data hashes. See [analysis/MAIN_NAND_UID_EXPORT.md](analysis/MAIN_NAND_UID_EXPORT.md)
   and [analysis/main-nand-uid-export.json](analysis/main-nand-uid-export.json).

## 2026-11-19 — actual main BBT verifier/resume/CRC joined to probe and consumers

1. Executed original main BBT verifier, reserved-tail selection, backup recovery
   and CRC against the original main lookup table inside first-chip probe/UID/
   platform/FIFO/root, then actual geometry and UID export. Marker and BBT page
   read/write/erase services are supplied over authored records; no physical
   media or persistent repair is claimed. Empty/count-limit/CRC/read errors,
   malformed ordering/duplicates, alternate tail pairs and assertions execute.
2. Actual recovery restores active RAM magic and returns zero after supplied
   reread/erase/write failures. Neither-record return one is ignored by outer
   probe, which registers the device while geometry reports inactive BBT. Valid
   BBT does not refresh retained UID state. The original 164-byte BBT ends at the
   128-byte UID buffer; combined span guards preserve the adjacent source.
3. All 18 native cases pass in 117,251 steps (maximum 7,082), with 57 code/export
   and 67 data hashes. See [analysis/MAIN_NAND_BBT.md](analysis/MAIN_NAND_BBT.md)
   and [analysis/main-nand-bbt.json](analysis/main-nand-bbt.json). All 434 preceding
   main native cases reproduce byte for byte after narrow operation/BBT/guard
   hooks, preserving original configurations and bounds. The two scopes add
   38 host checks to the passing 1,868-test suite. Next: actual main BBT remapping
   and lower page/DMA integration, further identity/media consumers and physical
   backup/restoration/boot.

## 2026-11-19 — actual main block/page remapping after recovered BBT

1. Joined original main block and page remappers to actual BBT recovery, first-
   chip probe/UID/platform/root and later geometry/UID export. Recovered table
   entries and backup boundary drive translation; page remainder is preserved.
   Reserved-limit errors retain prior output. Inactive tables bypass mapping;
   active maximum-word block input can wrap to zero. Inputs are authored.
2. Accepted duplicate entries advance twice, while an accepted unsorted list
   can stop before a later bad entry. Repair failure can leave active mapping;
   selected final reserved pair changes the exclusive boundary. Recovered BBT,
   UID and object state remain unchanged by remapping. Lower BBT page/marker
   services remain supplied, without physical table or persistent repair claims.
3. All 20 native cases pass in 134,246 steps (maximum 6,858), with 59 code/export
   and 67 data hashes. See [analysis/MAIN_NAND_BBT_MAPPING.md](analysis/MAIN_NAND_BBT_MAPPING.md)
   and [analysis/main-nand-bbt-mapping.json](analysis/main-nand-bbt-mapping.json).

## 2026-11-19 — original main mapped page read through direct QSPI FIFO

1. Executed actual main page read, recovered-BBT remapping, load builder, busy
   status, direct x4 cache builder and QSPI FIFO after original probe/UID/root.
   One-byte/word-tail/128-byte reads, last usable/reserved bounds, exact OOB end,
   wrapping column arithmetic, inactive/duplicate/unsorted tables and repeated
   reads execute. FIFO bytes/peripheral/status/timer inputs remain authored.
2. ECC rejection follows actual unsupported-family retry, still receives cache
   data and then returns -101. Actual transport timeouts distinguish no FIFO
   delivery from retained payload after completion failure. Per-operation runtime
   snapshots preserve pre-read counters and intermediate buffers. BBT recovery's
   own page callbacks remain supplied; this scope does not yet connect those
   callbacks or asynchronous/private DMA/program/erase to the reader.
3. All 23 native cases pass in 186,325 steps (maximum 10,686), with 62 code/export
   and 67 data hashes. See [analysis/MAIN_NAND_PAGE_READ.md](analysis/MAIN_NAND_PAGE_READ.md)
   and [analysis/main-nand-page-read.json](analysis/main-nand-page-read.json).
   All 472 preceding main native cases, including the 20 mapping cases, reproduce
   byte for byte after narrow snapshot/packet-failure/data-line hooks. Fixed
   configurations and bounds remain unchanged. Forty new host checks join the
   passing 1,908-test suite. Next: actual main BBT page callbacks and DMA/program/
   erase integration, further consumers and physical backup/restoration/boot.

## 2026-11-19 — actual main BBT record reads through original NAND/QSPI

1. Connected original BBT verifier and resume's 140-byte record/reread calls to
   actual main remapping/load/busy/direct-x4-cache/QSPI FIFO inside probe/UID/root
   and later geometry/export/mapping consumers. Recovery clears RAM magic before
   these reads, so original remapping passes through the tail pages. Marker and
   repair erase/write services remain supplied in this scope; FIFO bytes are
   authored, with no physical table or persistent repair claim.
2. Actual primary ECC can deliver bytes and then return -101 before verification;
   actual backup reread ECC skips repair and still restores active RAM magic
   with zero recovery return. Original transport timeouts distinguish no delivery
   from all 140 bytes retained before assertion. Fake page/reread return injection
   is excluded. Harness logger routing preserves original transport assertions.
3. All 14 native cases pass in 189,370 steps (maximum 19,562), with 63 code/export
   and 67 data hashes. See [analysis/MAIN_NAND_BBT_RECORD_READ.md](analysis/MAIN_NAND_BBT_RECORD_READ.md)
   and [analysis/main-nand-bbt-record-read.json](analysis/main-nand-bbt-record-read.json).

## 2026-11-19 — original main three-page marker scan through NAND/QSPI

1. Joined actual main bad-marker checker and original reserved-tail selection to
   recovery record reads through actual page/load/status/direct-cache/FIFO. Two
   good candidate blocks require six marker reads before the record. Late bad
   markers repeat partial scans while no primary exists. Final reserved pair
   requires 30 checker calls and 35 page reads; no-good/one-good scans reach the
   original assertion before record/publication. Erase/write remain supplied.
2. A transient first marker ECC failure followed by a successful second check
   can select backup 1023 while primary remains zero, causing original assertion
   despite authored later usable blocks. Two consecutive ECC failures instead
   advance selection to 1022/1021. Native cases and host policy agree. Transport
   failures retain completed marker work or delivered bytes before acceptance.
3. All 13 native cases pass in 285,080 steps (maximum 49,444). Both scopes use a
   200,000-step bound for complete selected scans; prior bounds/configurations
   remain unchanged, as does the 1024-byte aggregate FIFO trace guard. See
   [analysis/MAIN_NAND_BBT_MARKER_READ.md](analysis/MAIN_NAND_BBT_MARKER_READ.md) and
   [analysis/main-nand-bbt-marker-read.json](analysis/main-nand-bbt-marker-read.json).
   All 495 preceding main native cases reproduce byte for byte. Twenty-eight
   new host checks join the passing 1,936-test suite. Next: actual repair erase/
   program, asynchronous/private DMA, wider consumers and physical restoration/boot.

## 2026-11-19 — actual main BBT repair erase through NAND/QSPI

1. Joined original main erase, block remapping, enable/erase command builders,
   busy status and QSPI to actual BBT marker/record/CRC recovery and later root/
   geometry/UID/mapping consumers. RAM magic is zero during repair, so primary
   block 1023 maps directly to erase page 65472. Program remains supplied in this
   scope; peripheral/status inputs remain authored, without physical erasure or
   persistent repair claims.
2. Actual status 4 returns -104 and skips program, but resume restores active RAM
   magic and returns zero. Ready/busy/status-mask and no-repair cases execute.
   Command/status timeouts stop at original transport assertions, retaining
   inactive magic and preventing publication. Erase-status completion timeout
   counts the delivered status byte without a normal erase return.
3. All 11 native cases pass in 278,269 steps (maximum 27,397), with 69 code/export
   and 67 data hashes. See [analysis/MAIN_NAND_BBT_ERASE.md](analysis/MAIN_NAND_BBT_ERASE.md)
   and [analysis/main-nand-bbt-erase.json](analysis/main-nand-bbt-erase.json).

## 2026-11-19 — original main BBT repair program and exact TX FIFO payload

1. Connected original main program, direct cache-load/program builders, enable,
   page remapping and busy loops through actual TX FIFO inside recovery. The
   complete 140-byte backup reread payload is transmitted at column zero before
   programming primary page 65472. Actual marker/read/CRC/erase/program now joins
   first-descriptor probe/UID/root and consumers, over authored peripheral inputs
   and supplied library/platform services. Physical persistence remains unproved.
2. Actual program status 8 returns -102 after full TX; recovery still restores
   active RAM magic and returns zero. Erase failure skips program. Command/TX/
   status timeouts preserve distinct sent-byte/status counts and leave RAM magic
   zero before publication. The selected original recovery does not reread the
   repaired primary. No backend record update or readback is fabricated.
3. All 13 native cases pass in 378,902 steps (maximum 32,348). See
   [analysis/MAIN_NAND_BBT_PROGRAM.md](analysis/MAIN_NAND_BBT_PROGRAM.md) and
   [analysis/main-nand-bbt-program.json](analysis/main-nand-bbt-program.json).
   Both scopes share 69 code/export and 67 data hashes and the 200,000-step bound.
   All 522 preceding main native cases reproduce byte for byte after narrow
   policy-factory/FIFO-write hooks. Prior configurations/bounds remain unchanged.
   Thirty new host checks join the passing 1,966-test suite. Next: complete busy
   exhaustion, asynchronous/private DMA, wider consumers and physical restoration/boot.

## 2026-11-19 — full original main read busy boundaries inside BBT recovery

1. Executed all 2000 original busy polls through actual feature/bus/QSPI FIFO
   inside selected primary-record recovery. Limit checking precedes readiness
   and output publication: persistent busy, last-poll ready and last-poll ECC
   all leave output ff and helper return zero. The reader can still receive and
   accept the authored valid BBT record. Penultimate ready/ECC instead publishes
   its real byte; penultimate ECC causes actual retry and record rejection.
2. Native and host traces stream exact UTF-8 events plus LF into counted SHA-256
   windows, retaining original selected loop execution and supplied leaf services.
   Full read windows have 36,001 events including timeout log; no raw inside-window
   strings are retained in JSON. Surrounding actions and state remain explicit.
   The new scope uses 4,000,000-step and 8192-byte aggregate RX guards; previous
   scope limits/configurations are unchanged. No elapsed-time or physical-ready
   claim is made over authored statuses/peripherals.
3. All five native cases pass in 3,759,349 steps (maximum 754,985), with the same
   69 code/export and 67 data hashes as the prior repair corpus. See
   [analysis/MAIN_NAND_BUSY_READ.md](analysis/MAIN_NAND_BUSY_READ.md) and
   [analysis/main-nand-busy-read.json](analysis/main-nand-busy-read.json).

## 2026-11-19 — complete main erase/program busy limits through repair

1. Executed all 4000 erase and 2000 program polls inside actual marker/read/CRC/
   erase/program/root recovery. Last-poll ready is discarded just like persistent
   busy. Erase caller returns -104 and skips program; program caller returns -102
   after full TX. Both handled errors still restore active RAM magic and return
   zero from recovery. Penultimate ready permits normal successful completion.
2. Full erase windows have 72,001 counted events; ordinary UID/marker/record and
   non-target repair windows keep one-poll behavior. Exact hashes distinguish
   different final FIFO bytes despite identical published output. All firmware
   bytes, exports and constant data are unchanged. RX totals exceed the preceding
   scope's trace guard without changing individual one-byte status packets or
   establishing physical FIFO size, timing or persistence.
3. All six native cases pass in 6,783,698 steps (maximum 1,498,880). See
   [analysis/MAIN_NAND_BUSY_REPAIR.md](analysis/MAIN_NAND_BUSY_REPAIR.md) and
   [analysis/main-nand-busy-repair.json](analysis/main-nand-busy-repair.json).
   All 546 preceding main native cases reproduce byte for byte. Twenty-four new
   host checks join the passing 1,990-test suite. Next: asynchronous/private DMA,
   nonblocking scheduling, wider media/PM consumers and physical restoration/boot.

## 2026-11-19 — main mode-zero reads through original private-buffer DMA

1. Connected original mode-zero page/cache builders to actual QSPI DMA setup/
   wait using the RX record initialized by the full probe, after actual BBT
   recovery/repair/root publication. Lengths up to 31 use direct FIFO; 32/64
   bytes use DMA on the selected revision, while older ROM falls back to FIFO.
   The packet stores the original no-op callback, but this bus path never calls it.
2. Primary completion clears tracking and calls the cache-finish service;
   alternate completion returns zero with tracking retained. Both copy retained
   authored private-buffer bytes: physical DMA movement is not modeled. DMA
   timeout and later QSPI timeout stop before copy with different tracking state.
   ECC rejection can follow delivered data; assertions retain published root/BBT.
3. All 16 native cases pass in 524,188 steps (maximum 33,924). See
   [analysis/MAIN_NAND_ASYNC_READ.md](analysis/MAIN_NAND_ASYNC_READ.md) and
   [analysis/main-nand-async-read.json](analysis/main-nand-async-read.json).

## 2026-11-19 — main mode-zero erase guards and complete sleep-poll limit

1. Connected original mode-zero erase to recovered block mapping and the
   original enabled guard byte. Logical block 4 maps below the published guard
   boundary and returns -250; logical block 5 maps exactly to it and proceeds.
   Original write-enable/erase/status packets execute through actual QSPI FIFO.
2. Original helper requests one-tick sleeps and allows 20 status reads. Ready
   on read 20 is discarded and erase returns -104, like persistent busy; ready
   on read 19 succeeds. Supplied sleeps establish call arguments, not elapsed
   time, scheduling or IRQ-driven completion. Transport assertions occur after
   publication; no physical erase or persistent state change is simulated.
3. All 14 native cases pass in 473,271 steps (maximum 39,369). See
   [analysis/MAIN_NAND_SLEEP_ERASE.md](analysis/MAIN_NAND_SLEEP_ERASE.md) and
   [analysis/main-nand-async-erase.json](analysis/main-nand-async-erase.json).
   Both scopes share 72 code/export and 68 data hashes. All 557 preceding main
   native cases reproduce byte for byte after the narrow DMA-read hook and
   metadata seed. Thirty-four host checks join the passing 2,024-test suite.
   Next: mode-zero program, IRQ/event scheduling, wider media/PM consumers and
   physical data/coherency/persistence/restoration/boot validation.

## 2026-11-19 — main mode-zero program through original initialized TX DMA

1. Connected original mode-zero page program/cache builder to actual bus/QSPI/
   DMA setup/wait over the TX record initialized by the complete probe, after
   full BBT marker/read/CRC/repair/root publication. Recovered mapping and the
   original enabled 512-page guard run before enable/staging. Selected 31-byte
   requests use direct FIFO, while 32/64 use private-buffer DMA on newer ROM.
2. Original bus stages source bytes before DMA. DMA/QSPI faults retain staging
   and stop before program execute. Primary TX completion calls cache finish
   with zero tracking; alternate completion skips it and still permits execute.
   Direct FIFO emits exact source bytes; no DMA FIFO writes, physical program
   or persistence are fabricated. The stored original callback is not invoked.
3. Actual column checks accept the exact end and unsigned wrapping addition;
   mapping/guard/null/zero-size failures precede IO. Program failure status
   returns -102 after execute, and transport assertions retain published state.
   Repeated programs preserve intermediate staging hashes and mapped pages.
   Program mode zero still uses blocking status polling after cache transfer.
4. All 26 native cases pass in 851,318 steps (maximum 34,390), with 71 code/export
   and 68 data hashes and the unchanged 200,000-step bound. See
   [analysis/MAIN_NAND_MODE_ZERO_PROGRAM.md](analysis/MAIN_NAND_MODE_ZERO_PROGRAM.md)
   and [analysis/main-nand-program.json](analysis/main-nand-program.json).
   All 587 preceding main native cases reproduce byte for byte after the
   metadata seed; all 71 exports reproduce byte for byte after the final seed.
   Twenty-six new host checks join the passing 2,050-test suite.
   Actual IRQ/event scheduling, physical DMA/cache/coherency/persistence, wider
   media/PM consumers and safe restoration/standalone boot remain open.

## 2026-11-19 — original main DMA IRQ dispatch and fallback bank

1. Executed original main IRQ handler 0x702a041c by ordinary harness call.
   Complete pending words are acknowledged before channel work. Primary handling
   finalizes/clears tracking before its callback, preserving channel enable for
   any nonzero linked word; alternate handling always stops and retains tracking
   when it runs alone. Both pending groups invoke both callbacks in that order.
2. Four recognized banks walk seven registry slots each. Unknown bases walk
   fallback slots 28–34, matching main initializer publication without the boot
   fatal path. Explicit guarded 35-slot backing establishes computed accesses,
   not a fifth physical bank or production allocation extent. Channel-6 dispatch
   in the initializer-restricted bank and reverse descriptor order also execute.
3. All 26 native cases pass in 3,809 steps (maximum 279), including connected
   init/setup/dispatch and supplied callbacks. All 46 preceding main backend
   cases reproduce byte for byte after narrow configuration/cache/bank hooks.
   See [analysis/MAIN_DMA_IRQ.md](analysis/MAIN_DMA_IRQ.md) and
   [analysis/main-dma-irq.json](analysis/main-dma-irq.json). IRQ vector/trap entry,
   delivery/nesting/scheduling and actual callback consumers remain open.

## 2026-11-19 — actual cache guards through main DMA/IRQ and recovered NAND

1. Executed original cache prepare/finish bodies for selected high-half/zero
   addresses. Their signed nonpositive guard returns zero before interrupt-state
   services, CSR access or fences. This verifies the earlier static/host guard
   contract without proving physical cacheability, maintenance or coherency.
2. All 72 backend/IRQ guard cases pass in 6,936 steps (maximum 283), sharing nine
   code/export hashes with the IRQ scope. This includes all 26 IRQ cases and all
   46 earlier backend cases under the new actual-cache service boundary.
3. Connected the same actual guards to full original recovered BBT/root NAND
   mode-zero reads and programs over original initialized RX/TX records. All 16
   reads pass in 524,220 steps (maximum 33,932); all 26 programs pass in 851,374
   steps (maximum 34,398). All 42 preceding observations/traces remain identical;
   each cache call adds exactly two executed instructions. Code/export hashes
   number 74/73 respectively, with all 68 prior data hashes retained.
4. All four scopes total 140 native cases under distinct service boundaries;
   these are not distinct hardware scenarios or a coverage metric. Thirty new
   host checks join the passing 2,080-test suite and cover native equality,
   guards, callback ordering, fallback slots and cache-call step differences. See
   [analysis/MAIN_DMA_CACHE_GUARDS.md](analysis/MAIN_DMA_CACHE_GUARDS.md),
   [analysis/main-dma-cache-guards.json](analysis/main-dma-cache-guards.json),
   [analysis/main-nand-cache-read.json](analysis/main-nand-cache-read.json) and
   [analysis/main-nand-cache-program.json](analysis/main-nand-cache-program.json).
   Positive-address CSR progress, live IRQ/scheduling, physical DMA/coherency,
   persistence, wider media/PM consumers and restoration/standalone boot remain open.

## 2026-11-19 — original positive-address cache CSR loops and bounded stalls

1. Executed original prepare/finish/invalidate range loops and whole-cache
   command through actual context/save/restore/critical/diagnostic bodies.
   Range commands use control bit 1, aligned start and unsigned wrapped end;
   whole-cache command 6 is unconditional and does not poll address feedback.
2. Explicit CSR readbacks verify multiple commands, backward progress, aligned/
   unaligned zero lengths, wrapped end and last-positive-address comparison.
   No software line stride is invented. Stalled cases stop before another
   command at a marked harness bound, retaining entered state and claiming no
   firmware timeout or normal return. The three hash-guarded fences remain
   recorded no-ops because the emulator lacks that userop; ordering is unproved.
3. All 43 native cases pass in 6,039 steps (maximum 330). See
   [analysis/MAIN_CACHE_CSR_RANGES.md](analysis/MAIN_CACHE_CSR_RANGES.md) and
   [analysis/main-cache-range.json](analysis/main-cache-range.json). Hardware
   cache progression/completion/coherency and production positive-address
   consumers remain open.

## 2026-11-19 — actual main RTOS critical depth, context and diagnostic state

1. Executed original critical entry/exit and wrapper/context/diagnostic code
   over authored RTOS/thread/CSR backing. Entry clears MIE, then increments depth
   when the scheduler gate is nonzero. Exit reenables MIE only on a nonzero-to-
   zero depth transition. A completed pair can enable initially clear MIE; a
   scheduler-off pair leaves MIE clear. Existing depth and unsigned wrap differ.
2. Nonzero context bypasses critical entry/exit and writes zero to the save
   output. Normal-context save leaves the output sentinel unchanged, and selected
   restore ignores its argument; the pair is not a saved-MIE restoration model.
   Actual optional diagnostics record caller/stage/depth values. These supplied
   state combinations do not establish production validity or a live RTOS bug.
3. All 22 native cases pass in 1,922 steps (maximum 165). See
   [analysis/MAIN_RTOS_CRITICAL_SECTIONS.md](analysis/MAIN_RTOS_CRITICAL_SECTIONS.md)
   and [analysis/main-cache-critical.json](analysis/main-cache-critical.json).
   Both scopes pin ten original code/export hashes and a 5,000-step bound.
   All 186 preceding backend/IRQ/cache/NAND native cases reproduce byte for byte
   after the metadata seed. Thirty-two new host checks join the passing
   2,112-test suite, covering complete native observations, CSR/depth/diagnostic
   boundaries and marked nonreturning stops. Both JSON reports reproduce byte
   for byte from the original archive, pinned exports and native observations.
   Live IRQ/scheduler/current-thread concurrency, physical cache/DMA coherence,
   persistence, wider consumers and restoration/standalone boot remain open.

## 2026-11-19 — weekly-credit checkpoint and Claude handoff

1. Prepared `HANDOFF_CLAUDE.md` (local, untracked) at the user's request as weekly
   Codex credits run low. It records the verified analysis baseline `3685f79`,
   recent commits, local ignored inputs/tooling, test/native reproduction,
   selected regression set, evidence limitations and a ready-to-use resume prompt.
   No native analysis or validation job remains unfinished at this checkpoint.
2. Latest verified state remains 2,112 passing host tests; the latest cache/RTOS
   scopes contain 43 + 22 passing native cases, and 186 preceding selected
   backend/IRQ/cache/NAND cases reproduce byte for byte. This handoff changes
   documentation only; those test results belong to the verified analysis commit.
3. Reviewed the subjective whole-project RE planning estimate: retain roughly
   50–60% complete, with 40–50% remaining and substantial uncertainty. This is
   neither measured coverage nor OS implementation progress. Signed-chain boot,
   device backup/restoration, hardware validation, complete pairing and broader
   required application/algorithm behavior remain major work and feasibility gates.
4. The concrete native continuation is to trace context/scheduler/current-thread
   producers and actual interrupt entry/registration before extending callback
   and production DMA/cache/PM consumers. Keep the standalone boot/restoration
   gate prominent. The handoff identifies exact addresses and existing tools;
   older completed matrices need not be rediscovered.

## 2026-11-19 — main trap entry, interrupt dispatch, PLIC API and FreeRTOS port

1. Found the real main trap path, which no analysis project had disassembled: it
   runs from the RAM copy (`.copy2`, image `0x70dce45c` → `0x80d32e00`). Added
   read-only scanners for constant-built references, control flow/CSR sites and
   in-memory disassembly/decompilation. The previous "context" word `0x80c121a4`
   is written only by the C trap handler (1 on entry, 0 on exit), so it is an
   in-trap flag. The scheduler gate and current-thread fields are FreeRTOS
   `xSchedulerRunning`/`pxCurrentTCB`, identified from `core/freertos/tasks.c`
   assertions and the structure of `xTaskIncrementTick`/`vTaskSwitchContext`.
2. Executed natively the original trap entry/frame (`0x198` bytes, integer/FP
   registers, `mstatus`/`mepc`, Andes `0x7c6`/`0x7c7`, `fcsr`), C handler, core
   and PLIC dispatch, PLIC register/enable/disable/mask/restore/init/deinit,
   timer, exception/syscall/yield and first-task/scheduler-start bodies. All
   **57 cases pass in 7,326 steps** over authored memory/CSRs/registers/claims.
   Results include:
   - ID mask `0xefffffff`;
   - local enable wrap at source 16 (`mie` bit 0);
   - default infinite-loop handlers for unregistered or zero claims;
   - an unbounded claim index;
   - an unconditional `mepc` skip after every exception;
   - first-task start without `fcsr`;
   - loss of the in-trap flag after a nested trap.
3. An independent raw decoder recovers **23 interrupt registrations**: 18 far
   calls matching the decompiler, and 5 direct RAM calls that re-register
   sources `0xb`/`0xc`/`0xe`, including one from `vPortSetupTimerInterrupt`.
   The DMA handler `0x702a041c` serves four controllers
   (`0x12`/`0x16`/`0x19`/`0x1c` at `0x92000000`/`0x93000000`/`0x93040000`/
   `0x93080000`). See [analysis/MAIN_TRAP_IRQ_DISPATCH.md](analysis/MAIN_TRAP_IRQ_DISPATCH.md)
   and [analysis/main-trap-irq.json](analysis/main-trap-irq.json); both the
   native report and the evidence regenerate byte for byte. No project metadata
   changed. Twenty new host checks join the passing **2,132-test** suite. Original tick/switch/timer setup, task creation, the remaining device
   handlers, the deep-sleep routine, live preemption/nesting and timer frequency
   remain open.

## 2026-11-19 — FreeRTOS tick, context selection, port timer and task creation

1. Executed natively the original kernel bodies the trap scope still supplied:
   `xTaskIncrementTick`, `vTaskSwitchContext`, the list primitives,
   `prvResetNextTaskUnblockTime`, `vPortSetupTimerInterrupt`, the source-14
   acknowledgement, the run-time counter, `pxPortInitialiseStack`,
   `prvInitialiseNewTask`, `prvAddNewTaskToReadyList` with the task critical
   section, `xTaskCreateStatic` and libgcc `__clzsi2`. All **61 cases pass in
   10,317 steps** over authored kernel state, TCBs, stacks and supplied
   `mtime`/claim reads. Eight connected cases run the original trap entry,
   timer handler, first-task start and scheduler start with the actual tick/
   switch/timer setup instead of stubs.
2. Results include:
   - a tick of 1000 `mtime` counts, with the initial compare written
     low-then-high;
   - PLIC source 14 registered by the port, with a handler that writes 2 or 4
     to `0x91005000`;
   - 10 priorities, 20-byte names, a `0x4c0`-byte TCB, the method-2 stack
     check, 64-bit run-time statistics, newlib reentrancy and per-task
     `errno`;
   - a silent priority clamp to 9;
   - ties before scheduler start won by the newest task;
   - `MIE` kept clear by task creation until the first task starts;
   - a zero priority bitmap that indexes the delayed-list header;
   - new tasks that start with `gp` = `tp` = 0.

   The initial frame writes Andes CSR `0x7c6` = `0x21` and `0x7c7` = stack base
   + `0x198`. These are interpreted as hardware stack-protection control and
   bound under the AndeStar V5 CSR numbering. See
   [analysis/MAIN_FREERTOS_KERNEL.md](analysis/MAIN_FREERTOS_KERNEL.md) and
   [analysis/main-freertos-kernel.json](analysis/main-freertos-kernel.json); the
   vectors, native report and evidence regenerate byte for byte. Seventeen
   new host checks join the suite. Dynamic creation, blocking APIs, deletion,
   timer frequency and live multi-task scheduling remain open.

## 2026-11-19 — power-management wake gate, dynamic IRQ re-registration and wake body

1. Executed the main-image power-management wake path that is ordinary code:
   the configuration gate `0x80d341d8` (custom CSR `0xfc1`, enabled when the
   three-bit field at bits 6-8 is zero), the conditional re-registration
   routine `0x80d4217c` that re-points PLIC sources `0xe`/`0xc`/`0xb` at RAM
   handlers through the original register/enable bodies, the three identical
   RAM handlers, and the wake body `0x80d41fb8` that pokes the `0x90008000`
   clock/PM block and `0x91000004` with a bounded 10-iteration delay and then
   restores them. All **13 cases pass in 457 steps**.
2. Recorded the deep-sleep save/`wfi`/resume twins `0x80d34470`/`0x80d343a0`
   statically: a full integer/FP/CSR save to a dedicated stack, `fence`+`wfi`,
   then a symmetric restore that writes Andes `0x7c6` = `0x21`, matching the
   hardware stack-protection interpretation. `fence`/`wfi` and the sleep stack
   are not executed. See
   [analysis/MAIN_PM_WAKE.md](analysis/MAIN_PM_WAKE.md) and
   [analysis/main-pm-wake.json](analysis/main-pm-wake.json); the vectors, native
   report and evidence regenerate byte for byte. Ten new host checks join the
   suite. The sleep states, CSR `0xfc1` field meaning, the `0x90008000`/
   `0x91000004` registers and the runtime device sources behind `0xe`/`0xc`/
   `0xb` remain open.

## 2026-11-19 — GPIO pad multiplexer, shared IRQ handler and per-pin dispatch

1. Executed three original main-image bodies that form a GPIO/pad controller:
   the pad multiplexer `0x80d42c84` (a 4-bit field per pin into a bank selected
   by the controller base, eight pins per 32-bit register), the GPIO interrupt
   dispatcher `0x80d436b4` (walks the 16-row callback table at `0x80c118c8`,
   acknowledges `controller + 0x30` per pin and calls the registered handler),
   and the shared interrupt handler `0x70293d50` (registered for PLIC sources
   9/10/`0x2a`-`0x2d`), which performs the clock/PM wake poke for two bases and
   then tail-calls the dispatcher. All **18 cases pass in 2,405 steps** over
   authored controller structs, MMIO banks and callback table; registered
   handlers are supplied stubs.
2. Recovered the bank table (`0x91003000`/`0x91004000`/`0x98005000` →
   `0x91000080`/`0x90`/`0xa0`; `0x9a00a000` → `0x910000b0` with the pin bounded
   to <= 4), the row layout {base, bit, arg0, _, handler, arg1}, the
   ascending-bit service order and the trace record order (base then pending).
   See [analysis/MAIN_GPIO_DISPATCH.md](analysis/MAIN_GPIO_DISPATCH.md) and
   [analysis/main-gpio-dispatch.json](analysis/main-gpio-dispatch.json); the
   vectors, native report and evidence regenerate byte for byte. Ten new host
   checks join the suite. The registration that populates the callback table,
   the bulk pad applier at `0x80d42cfc` and the physical pin assignments remain
   open.

## 2026-11-19 — GPIO pull/drive pad writer and interrupt enable/commit

1. Extended the GPIO/pad controller with two more original bodies: the
   pull/drive pad writer `0x80d42fcc` (a 2-bit field per pin, four pins per
   32-bit register, bank table `0x80d4745c` → `0x91000100`/`0x120`/`0x140`,
   direct `0x91000160`) and the interrupt enable/commit routine `0x80d43774`,
   which walks the 16-row callback table at `0x80c118c8`, acknowledges each
   registered pin (`controller + 0x30`), reads gate/scheduler state and commits
   the enable on `controller + 0x20`/`0x2c` through a handshake on `0x900080b0`,
   wrapping the commit in a critical section only when the scheduler state is
   non-zero. All **13 cases pass in 895 steps**.
2. The gate `0x80d341d8`, the scheduler-state reader `0x80d362b0` and the
   critical save/restore wrappers `0x80d379ee`/`0x80d37a1a` are supplied
   sequential-return stubs (their own behavior is covered by MAIN_PM_WAKE and
   MAIN_RTOS_CRITICAL_SECTIONS); the handshake value is 2 when the gate returns
   non-zero, else 1. See
   [analysis/MAIN_GPIO_CONFIG.md](analysis/MAIN_GPIO_CONFIG.md) and
   [analysis/main-gpio-config.json](analysis/main-gpio-config.json); the
   vectors, native report and evidence regenerate byte for byte. Eleven new host
   checks join the suite. The routine that populates the callback table, the
   handshake responder on `0x900080b0` and the physical pin roles remain open.

## 2026-11-19 — GPIO interrupt registration and trigger mode

1. Executed the GPIO interrupt registration routine `0x80d43068`, completing the
   register/enable/dispatch chain. It converts the pin mask to a bit index with
   libgcc `__ctzsi2` (`0x7094514c`), inserts or updates the pin's row in the
   16-row callback table at `0x80c118c8` (layout {base +0, bit +4, arg0 +8,
   mode byte +0xc, handler +0x10, arg1 +0x14}), and programs the controller's
   trigger registers `+0x38`/`+0x34`/`+0x3c` for one of five modes before
   enabling the pin through the `0x900080b0` handshake. All **12 cases pass in
   2,475 steps**.
2. Recovered the five trigger-mode encodings, the in-place row update (no
   duplication), first-free-row placement, the full-table and invalid-mode error
   returns, and the conditional critical wrapping. The gate, scheduler-state
   reader and critical save/restore wrappers are supplied stubs. See
   [analysis/MAIN_GPIO_REGISTER.md](analysis/MAIN_GPIO_REGISTER.md) and
   [analysis/main-gpio-register.json](analysis/main-gpio-register.json); the
   vectors, native report and evidence regenerate byte for byte. Eleven new host
   checks join the suite. The edge/level meaning of the trigger bits, the pin
   registrants and the de-registration path remain open.

## 2026-11-19 — xTaskResumeAll scheduler unlock

Executed the original `xTaskResumeAll` (`0x80d3a720`) over authored kernel
state, reusing the task critical section, list primitives,
`xTaskIncrementTick` and `prvResetNextTaskUnblockTime` as guarded original code
(only `configASSERT`, the diagnostic body and `vPortYield` are stubs). **9 cases
pass in 1,593 steps**: decrement-only, unlock with no work/no tasks, pending-ready
drain at lower/higher/two priorities, pended-tick catch-up and deadline wake,
and the not-suspended assertion. See
[analysis/MAIN_SCHED_RESUME.md](analysis/MAIN_SCHED_RESUME.md) and
[analysis/main-sched-resume.json](analysis/main-sched-resume.json); vectors,
native report and evidence regenerate byte for byte. Eleven new host checks.
`vTaskSuspendAll` and the blocking APIs remain open.

## 2026-11-19 — vTaskDelay, suspend-all and delayed-list insertion

Executed the original `vTaskDelay` (`0x80d3a84c`) end to end, reusing
`vTaskSuspendAll` (`0x80d3969a`), `prvAddCurrentTaskToDelayedList` (`0x80d3927a`),
`vListInsert` (`0x80d37db4`), the list primitives and the whole of
`xTaskResumeAll` as guarded original code (only `configASSERT`, the diagnostic
body and `vPortYield` are stubs). **8 cases pass in 1,337 steps**: zero-tick
yield, move to the delayed list with `xNextTaskUnblockTime` update, ready-bit
clear/keep, ordered insertion before/after an existing sleeper, overflow-list
wrap without an unblock update, and the suspended-at-entry assertion. See
[analysis/MAIN_TASK_DELAY.md](analysis/MAIN_TASK_DELAY.md) and
[analysis/main-task-delay.json](analysis/main-task-delay.json); vectors, native
report and evidence regenerate byte for byte. Nine new host checks.
`xTaskDelayUntil`, event-list block/unblock (queues/semaphores) and task
deletion remain open.

## 2026-11-19 — vTaskDelete and prvDeleteTCB task deletion

1. Executed natively the original `vTaskDelete` (`0x80d3a45c`) and
   `prvDeleteTCB` (`0x80d3939c`) end to end, reusing `vTaskEnterCritical`,
   `vTaskExitCritical`, `uxListRemove`, `vListInsertEnd` and
   `prvResetNextTaskUnblockTime` as guarded original code. All **12 cases pass
   in 1,191 steps** over authored kernel state, TCBs and lists. `configASSERT`,
   the critical diagnostic body, `vPortYield`, newlib `_reclaim_reent` and
   `vPortFree` are supplied.
2. Results include:
   - `prvDeleteTCB` freeing by `ucStaticallyAllocated` (mode 0 frees stack then
     TCB, 1 frees the TCB, 2 frees nothing, else asserts at line `0x10b9`);
   - deleting another task removing it from its state and event lists, clearing
     the priority bit only when that ready list empties, decrementing
     `uxCurrentNumberOfTasks`, recomputing the next unblock time and freeing the
     TCB immediately;
   - deleting the running task appending it to the termination list and
     incrementing `uxDeletedTasksWaitingCleanUp`, deferring the free to the idle
     task, then yielding;
   - a self-delete asserting `uxSchedulerSuspended == 0` (line `0x516`);
   - no yield before the scheduler starts.

   See [analysis/MAIN_TASK_DELETION.md](analysis/MAIN_TASK_DELETION.md) and
   [analysis/main-task-deletion.json](analysis/main-task-deletion.json); the
   vectors, native report and evidence regenerate byte for byte. Ten new host
   checks join the suite. The idle-task termination sweep, the actual heap free
   and live rescheduling after a yield remain open.

## 2026-11-19 — eTaskGetState, uxTaskPriorityGet and vTaskPrioritySet

1. Executed natively the original `eTaskGetState` (`0x80d3a55e`),
   `uxTaskPriorityGet` (`0x80d3a5f4`) and `vTaskPrioritySet` (`0x80d3a61c`),
   reusing `vTaskEnterCritical`, `vTaskExitCritical`, `uxListRemove` and
   `vListInsertEnd` as guarded original code; `vTaskPrioritySet` tail calls the
   original `vTaskExitCritical`. All **19 cases pass in 1,692 steps** over
   authored kernel state, TCBs and lists. `configASSERT`, the critical
   diagnostic body and `vPortYield` are supplied; here the yield returns so the
   priority change completes.
2. Results include:
   - `eTaskGetState` mapping each state list to its code (running 0, ready 1,
     blocked 2, suspended 3, deleted 4), and reporting a suspended task that is
     still waiting on an event or a notification as blocked;
   - `vTaskPrioritySet` clamping above 9 with an assert, reordering the ready
     list, preserving a mutex-inherited active priority, rewriting the unmarked
     event-list value to `10 - newPriority`, and yielding only when a lower
     self-priority or a raised peer reaches the current priority.

   See [analysis/MAIN_TASK_QUERY.md](analysis/MAIN_TASK_QUERY.md) and
   [analysis/main-task-query.json](analysis/main-task-query.json); the vectors,
   native report and evidence regenerate byte for byte. Fourteen new host checks
   join the suite. vTaskSuspend/Resume, mutex inheritance and the queue/
   semaphore/event-group/notification APIs remain open.

## 2026-11-19 — bootloader main-firmware signature gate and handoff

1. Executed the original bootloader boot decision `0x80c00918` and firmware
   loader `0x80c00876` end to end in the `boot-runtime` project, supplying the
   file-system leaves, the signature verifier `0x80c0e2b6` and the image handoff
   `0x80c0084a` as stubs. All **10 cases pass in 460 steps**. This upgrades the
   boot-chain control flow from static reading to bounded execution.
2. Established by execution that the main firmware at `0x70160000` is entered
   **only** when the loader returns success, which happens **only** when the
   signature verifier returns nonzero. A failed verification logs
   `firmware secure verify failed!!!` and `load firmware failed!!!`; an oversize
   image (> `0xe00000`) is rejected before open/verify; a failed open or short
   read skips verification. None of these jump into the loaded bytes.
3. Supplying a passing verifier result is not a bypass: a nonzero result on the
   device still requires a signature valid under the embedded key. The verifier
   internals are already executed for the recovery image in
   [analysis/RECOVERY_VALIDATOR_NATIVE.md](analysis/RECOVERY_VALIDATOR_NATIVE.md).

   See [analysis/MAIN_BOOT_GATE.md](analysis/MAIN_BOOT_GATE.md) and
   [analysis/main-boot-gate.json](analysis/main-boot-gate.json); the vectors,
   native report and evidence regenerate byte for byte. Ten new host checks join
   the suite. A safe boot attempt still requires a verified physical flash
   backup, a tested recovery-entry/restore guarantee and confirmation of
   device-side enforcement — none obtainable offline.

## 2026-11-19 — bootloader recovery-entry gate and boot manager decision

1. Executed the original recovery-entry detector `0x80c00312` end to end in the
   `boot-runtime` project, supplying the boot-reason reader, power check, key
   poll and delay as stubs (a new `store` stub kind writes the scripted button
   states and the power flag into the quiet stack). All **8 cases pass in 1,758
   steps**; the independent model reproduces every call and the return value.
2. Established the recovery-entry conditions: boot reason not 3 or 6, external
   power present, and two keys (poll indices 0 and 1) held together through a
   release wait, a 20-poll both-pressed window and a 20-poll confirmation
   window. Reasons 3/6 skip power and keys; no power skips the keys.
3. Read the boot manager `0x80c00454` statically: it enters recovery only via
   the detector or a pre-written `upgrade` record (state 2), and then
   **unconditionally calls the main-firmware boot `0x80c00918` as its last
   step**. Because the main boot returns on a signature failure (it never jumps
   into unverified bytes), a failed main verification does not fall through to
   recovery — recovery must be requested earlier.

   The two-key-plus-power and `upgrade`-record branches describe the analyzed
   boot manager. See
   [analysis/MAIN_RECOVERY_GATE.md](analysis/MAIN_RECOVERY_GATE.md) and
   [analysis/main-recovery-gate.json](analysis/main-recovery-gate.json); the
   vectors, native report and evidence regenerate byte for byte. Eight new host
   checks join the suite. The physical key mapping, the power threshold and a
   demonstrably recoverable over-the-air restore remain open and need the device.

## 2026-11-19 — ICNA3311 display panel DCS read-id, probe and command player

1. Identified the display as a Chipone **ICNA3311 AMOLED** over MIPI DCS
   (strings `drv_display_init`, `icna3311_probe_success`, `icna3311_read_38_gamma`).
   Executed three original main-image bodies in `main-runtime`: the DCS read-id
   `0x702c8238`, the panel probe `0x702c82d8` and the command-table player
   `0x702c8314`. All **9 cases pass in 565 steps**; a `transfer` stub captures
   the command bytes the code emits and injects scripted responses, so the DCS
   framing is verified.
2. Recovered contracts:
   - read-id issues DCS `0xDA/0xDB/0xDC` (RDID1/2/3) and accumulates a 24-bit id;
   - the probe matches that id against nine embedded ICNA3311 variant ids
     (`0x250905`,`0x5a0905`,`0x250906`,`0x1b0909`,`0x4b090d`,`0x5c0913`,
     `0x5b0913`,`0x250914`,`0x2c0914`);
   - the command-table player walks `{type, nargs, payload}` entries, issuing a
     DCS write (type 0, device op `+0xc`) or a `delay(ms)` (type 1), advancing
     `nargs + 2`; a null table or zero length returns `0xfffffff6`.

   The DCS read op is at device `+0x10`, write at `+0xc`, behind handle
   `0x70f8e694`. See [analysis/MAIN_DISPLAY_PANEL.md](analysis/MAIN_DISPLAY_PANEL.md)
   and [analysis/main-display-panel.json](analysis/main-display-panel.json); the
   vectors, native report and evidence regenerate byte for byte. Ten new host
   checks join the suite. This is a driver contract; the rail/reset bring-up
   (`0x702c8c70`), the real init tables, the framebuffer/refresh path, backlight
   and panel timing remain open and need the device.

## 2026-11-19 — ICNA3311 display bring-up and real panel init tables

1. Executed the display power/reset bring-up `0x702c8ae2` and the DCS
   command-table player `0x702c8314` over the **real** ICNA3311 init table from
   a firmware panel descriptor. Both **2 cases pass**; the write stub captures
   the real init bytes, so the init DCS stream is verified.
2. Bring-up sequence: enable 1.8 V rail, 5 ms, enable 3.3 V rail, configure bus,
   reset low, 12 ms, reset high, 12 ms. The real 416×416 init (variant
   `0x1b0909`) issues 25 DCS writes including `35 00` tear-on, `51 ff` max
   brightness, `3a 55` RGB565, `2a 00 12 01 b1` / `2b 00 00 01 9f` (416×416
   window) and the ICNA3311 page-select writes.
3. Decoded all nine embedded variant init tables and their geometry (192×490,
   416×416, 390×450); the device runs one, read at runtime by the panel probe.

   See [analysis/MAIN_DISPLAY_INIT.md](analysis/MAIN_DISPLAY_INIT.md) and
   [analysis/main-display-init.json](analysis/main-display-init.json); vectors,
   native report and evidence regenerate byte for byte. Seven new host checks
   join the suite. Sleep-out/display-on sequencing, the framebuffer/refresh path
   and backlight runtime control remain open and need the device.

## 2026-11-20 — sensor-hub LSM6DSO probe, reset and SPI register framing

1. Executed every original sensor-hub body from the LSM6DSO init/probe
   `0x80f71cb2` down to the SPI read/write callbacks `0x80f6fafa`/`0x80f6fb60`
   in the `sensor-runtime` project. All **12 native cases pass** (5,689 steps).
   Only the SPI transfer helper `0x80f898ae`, memcpy, the delay and the logger
   are supplied. A new `spi` stub captures the transmitted bytes and injects
   scripted receive bytes and statuses.
2. The layer matches ST's public `lsm6dso_reg.c`: the register context
   `0x80fd876c` is `{write_reg, read_reg, handle}`. Reset is a read-modify-write
   of `CTRL3_C` (`0x12`) bit 0, polled up to ten times 1 ms apart. The identity
   read is register `0x0F`, accepted only as `0x6C`, with three attempts 10 ms
   apart (result 0/1/4).
3. Captured SPI framing: a read sends `reg | 0x80` plus dummy bytes (`n + 1`
   bytes, data from `rx[1..]`). A write sends `reg, data[0]`. Both use timeout
   5000. A failed WHO_AM_I read leaves the probe buffer unchanged, so the cached
   id is stale. A failed reset-poll read uses an uninitialized stack byte, and
   the vectors do not exercise it.

   See [analysis/SENSORHUB_IMU_PROBE.md](analysis/SENSORHUB_IMU_PROBE.md) and
   [analysis/sensorhub-imu-probe.json](analysis/sensorhub-imu-probe.json). The
   vectors, native report and evidence regenerate byte for byte, and nine new
   host checks join the suite. Still open: the caller `0x80f726ee` (bus handle,
   chip select, SPI mode/clock, interrupt setup), the transfer helper/controller,
   post-identity configuration and the data path. These need further work or the
   device.

## 2026-11-20 — sensor-hub LSM6DSO attach and hub board records

1. Executed the LSM6DSO attach routine `0x80f726ee` end to end, including the
   original probe chain and the `INTERNAL_FREQ_FINE` accessor, over the real
   `dev_lsm6dso` board record. All **11 native cases pass** (4,308 steps).
   Results: 0 attached, 1 probe failure, 4 missing board record or SPI handle,
   10 cache allocation failure. GPIO failures are only logged.
2. Decoded the hub board-record table registered at `0x80f6257c` from its
   `auipc`/`addi` pairs:
   - board `Pamir` 1.0.0;
   - LSM6DSO and an alternative BMI2xx on `sens_spi1_dev0`, IRQ pin 43, mode 4;
   - AK09918/MMC5603 magnetometers on `sens_i2c2`;
   - MAX8617x on `sens_spi0_dev0` with rails `PPG_1V8`/`PPG_VLED`, pin 39.
3. The SPI device is configured at 8 MHz (`{8000000, 0x807, 0, 0, 0}`
   captured). A 0x605-byte `drivers_sensor` cache is published. The trimmed
   26 Hz ODR `6667 × (1 + 0.0015 × fine) / 256` is stored as binary32. The
   interrupt is installed on pin 43 with handler `0x80f701ba` and left disabled.
   Accelerometer and gyroscope descriptors are then registered.
4. Found and documented a Ghidra RV32 SLEIGH artifact: `c.fsw` stores 8 bytes
   (the full FLEN=64 register) instead of 4. The computed value was checked to
   be the correct IEEE binary32.

   See [analysis/SENSORHUB_IMU_INIT.md](analysis/SENSORHUB_IMU_INIT.md) and
   [analysis/sensorhub-imu-init.json](analysis/sensorhub-imu-init.json). The
   vectors, native report and evidence regenerate byte for byte, and the probe
   report is unchanged under the extended runner.

## 2026-11-20 — sensor-hub LSM6DSO register accessor sweep

1. Executed every accessor in the hub LSM6DSO register block
   `0x80f7291a`–`0x80f72e86` in isolation, through the original context
   dispatch and SPI callbacks. All **95 native cases pass** (7,561 steps). The
   26 accessors match ST `lsm6dso_reg.c` by register and bit field: full scale,
   ODR fields, BDU, power modes, reset/boot, gyro LPF1, I3C disable, FIFO batch
   and mode, FIFO level and overrun, data-ready flags, raw 6-byte output reads
   and the ODR trim.
2. Observed behaviour:
   - masked read-modify-write; a failed read skips the write;
   - unmasked `val << n` in the ODR, boot and gyro power-mode writers;
   - getters store stale stack bytes after a failed read (not exercised);
   - raw reads use the full 7-byte callback buffer.

   The sweep also confirms the AndeStar `bfoz` insert/extract semantics. See
   [analysis/SENSORHUB_IMU_REGS.md](analysis/SENSORHUB_IMU_REGS.md) and
   [analysis/sensorhub-imu-regs.json](analysis/sensorhub-imu-regs.json). The
   vectors, native report and evidence regenerate byte for byte.

## 2026-11-20 — sensor-hub LSM6DSO enable/disable configuration

1. Executed the mode setter `0x80f70da2` with all its callees real:
   configuration, rate, ODR event, register dump, every register accessor and
   the SPI callbacks. All **26 native cases pass** (51,920 steps). Each case
   starts from the original image values of the globals.
2. Gyroscope enable:
   - reset, I3C, high performance, BDU;
   - ±8 g and 2000 dps;
   - gyroscope LPF1 bandwidth 7 with high performance;
   - FIFO batch and ODR code 2–7 for 26–833 Hz (other rates → 2);
   - continuous FIFO;
   - event `{0x103, ODR × 100}` (2604 for 26.04 Hz).
3. Accelerometer-only power follows the selector `0x80f16b1c`: ultra-low power
   for 0, high performance for 2, low/normal otherwise. Disable sets both ODR
   fields to 0.
4. The embedded-function programs (two 380-pair ST UCF FSM programs, selector
   5 or 6) are identified and hashed but not executed or redistributed. The
   image default selector 8 is invalid and is cleared.
5. Found a second Ghidra SLEIGH defect: `fcvt.wu.s` drops its `rd` write. The
   runner repairs only the reviewed site and records each repair. Both FP
   defects are noted in [analysis/NATIVE_REPAIR.md](analysis/NATIVE_REPAIR.md).
   The runner now takes its step bound from the vectors, and earlier scopes
   regenerate byte for byte.

   See [analysis/SENSORHUB_IMU_MODE.md](analysis/SENSORHUB_IMU_MODE.md) and
   [analysis/sensorhub-imu-mode.json](analysis/sensorhub-imu-mode.json).

## 2026-11-20 — sensor-hub LSM6DSO FIFO drain, packet and orientation remap

1. Executed the FIFO drain `0x80f710ac` with its original getters, register
   dump, packet allocation/release, tagged-word decoder and orientation remap.
   All **28 native cases pass** (24,301 steps).
2. One pass:
   - takes `min(level, 160 − buffered)` words, an even number with the
     gyroscope flag set;
   - reads `7n + 1` bytes in one transfer starting with `0xf8`, using a heap
     buffer above 60 words;
   - appends the words to the cache;
   - builds an accelerometer packet (4096 LSB/g, rate rounded down to a
     multiple of 25, timestamp moved back by `1000/rate` ms per word left);
   - decodes tag-2 words with per-axis offsets and skips gyroscope words;
   - remaps through the 8-entry orientation table, with an optional wrist
     flip of x/y.
3. Error results: 3 inactive, 4 SPI failure, 10 no buffer. Overflow or overrun
   returns 6 with event `0x102`, and the third consecutive overflow restores
   the sensor.

   See [analysis/SENSORHUB_IMU_FIFO.md](analysis/SENSORHUB_IMU_FIFO.md) and
   [analysis/sensorhub-imu-fifo.json](analysis/sensorhub-imu-fifo.json). All
   earlier IMU scopes regenerate byte for byte under the extended runner.

## 2026-11-20 — ZTW622 touch register layer and report handler

1. Executed the ZTW622 I2C register layer, report timer wrapper, dispatcher and
   event handler `0x701eb18a` in `main-runtime`. All **29 native cases pass**
   (6,358 steps).
2. The layer uses I2C address `0x20` and 16-bit LE registers. A failed bus
   transfer resets the bus and retries once. Clear interrupt is command
   `0x0003`, with up to three attempts.
3. The handler is a state machine: 1 report, 3 wake gesture, 6 busy, the rest
   clear only. A report reads 16 bytes from `0x0080` (header plus two 6-byte
   points) and applies 0/90/180/270 rotation and the 180° flip. It also
   handles large-object and no-change statuses, and the wake gesture `0x0126`
   against its mask. The 0x38-byte event goes to the callback, and the
   interrupt is cleared only when the callback succeeds.
4. Added the generic runner `ValidateNativeScope.java` with a `bus` stub. The
   IMU runner is unchanged.

   See [analysis/MAIN_TOUCH_REPORT.md](analysis/MAIN_TOUCH_REPORT.md) and
   [analysis/main-touch-report.json](analysis/main-touch-report.json).

## 2026-11-20 — main-image board records (hardware map)

1. Decoded all 22 main-side board records registered by `0x701632c4`. An RV32C
   scanner resolves each registration call's name, data and size from the
   original code. Results:
   - touch ZTW622 and STK31E60 on `i2c3` (rails `LDO2_TP`/`TP_1V8`, pins 15/21);
   - AW32012 and CW6305 on `sens_i2c1`;
   - GNSS AG3335 on `uart1` (rails `GPS_1V8`/`GPS_0V8`);
   - Bluetooth "bluebox" on `uart2`;
   - PSRAM `HSPI0`/`HSPI1` at 198 MHz, plus `OSPI`;
   - LCD rails `LCD_1V8`/`LCD_3V3`;
   - motor on pin 95.

   See [analysis/MAIN_BOARD_RECORDS.md](analysis/MAIN_BOARD_RECORDS.md) and
   [analysis/main-board-records.json](analysis/main-board-records.json).

## 2026-11-20 — ZTW622 touch attach/probe, rails, reset, modes and version

1. Executed the original ZTW622 attach/probe, rail switch, reset, mode setter
   and version read over the real `dev_ztw622` record. All **23 native cases
   pass** (6,990 steps).
2. Power-up order: vdda off and discharged, 100 ms, then `TP_1V8` on, then
   `LDO2_TP` on, 1 ms. The hardware reset waits 1 ms, drives the pin high,
   then low for 100 ms around an I2C suspend, then high, and waits 200 ms.
3. Probe: command `0x01f8`, `0xc000 = 1`, 22-byte information block at
   `0x09d2`, then soft reset `0x0ff8`. The chip id `0xe622` comes from the
   information block or register `0x0120`. Failures release everything stage
   by stage and return 0.
4. Recorded the mode-set register sequences and the version, resolution,
   channel and glove registers.

   See [analysis/MAIN_TOUCH_CONTROL.md](analysis/MAIN_TOUCH_CONTROL.md).

## 2026-11-20 — CW6305 charger register layer and controls

1. Executed the CW6305 charger driver's register layer and every
   register-level control in `main-runtime`. All **38 native cases pass**
   (2,873 steps). The driver talks I2C `0x0b` with 8-bit registers.
2. Controls recovered:
   - charge enable: `0x01` bit 6;
   - fast-charge current: `0x04`, 10–470 mA in four segments;
   - safety timer: `0x06` bits 6:5;
   - power off: clear both watchdogs at `0x08`, then set `0x07` bit 7;
   - interrupt source `0x0b`, status `0x0d`/`0x0e` and id `0x00`;
   - the 11-register initial table with three attempts.
3. The board also carries an alternative AW32012 driver, and the fitted
   charger is chosen at runtime by an id test.

   See [analysis/MAIN_CHARGER_CW6305.md](analysis/MAIN_CHARGER_CW6305.md).

## 2026-11-20 — AW32012 charger register layer and controls

1. Executed the alternative AW32012 charger driver in `main-runtime`. All
   **47 native cases pass** (3,424 steps). The driver talks I2C `0x49`.
2. Controls recovered:
   - charge disable: `0x01` bit 3, active high;
   - fast current: `0x02`, `(mA − 8) / 8`;
   - termination current: `0x03`, `(mA − 1) / 2`;
   - power off: `0x06` bit 5;
   - status/charge state `0x08`, fault `0x09`, id `0x0a` and switch mode
     `0x0d`;
   - VBUS reset: `0x21` behind the `0x69` unlock;
   - the 13-register init table.

   See [analysis/MAIN_CHARGER_AW32012.md](analysis/MAIN_CHARGER_AW32012.md).

## 2026-11-20 — STK31E60 ambient-light sensor

1. Executed the STK31E60 ALS driver in `main-runtime`: register layer, init,
   integration, gain, data-ready wait and read. All **31 native cases pass**
   (4,519 steps).
2. Findings:
   - I2C `0x48`, three attempts 2 ms apart;
   - init: vendor registers forced to `0x80`, then `0x07/0x08/0x3d/0x6a/0x6b`
     and gain `0x17 = 0xb0`;
   - integration code `trunc(ms × 1000 / 99 − 1)` in `0x6e/0x6f` (16.6 ms at
     init);
   - 16-entry gain table;
   - ALS read waits out the mode period, polls `0x10` bit 7, reads
     `0x13 << 8 | 0x14` and falls back to the cached value.
3. Repaired two more `fcvt.wu.s` sites.

   See [analysis/MAIN_ALS_STK31E60.md](analysis/MAIN_ALS_STK31E60.md).

## 2026-11-20 — vibration motor

1. Executed the `dev_NL_motor` on/off, pulse and duration query. All **21
   native cases pass**. The motor is GPIO pin 95. A pulse is switch-on plus a
   one-shot timer of 25/25/50/50/80/130/25/25 ms for levels 1–8 (1000 ms
   otherwise). See [analysis/MAIN_MOTOR.md](analysis/MAIN_MOTOR.md).

## 2026-11-20 — AG3335 GNSS PAIR protocol

1. Identified the GNSS as an Airoha AG3335M driven by `$PAIR` sentences.
   - The framing `$PAIR<code>[,<params>]*XOR\r\n` and the original checksum
     are verified: 8 native cases, e.g. `$PAIR002*38`.
   - Decoded the 43-entry `PAIR001` acknowledgement table.
   - Cataloged all 49 send-with-retry call sites, each code and parameter
     operand verified. Examples: band mode `105/003/104/002`, EPO
     `470/530/550`, search mode `066`, low-power `680/730`, defconfig
     `005/006/007/084/178/778`.
2. Found a libc `vfprintf` word (`0xf33b89ff`, opcode `0x7f`) that Ghidra and
   LLVM cannot decode; noted in NATIVE_REPAIR.

   See [analysis/MAIN_GNSS_PAIR.md](analysis/MAIN_GNSS_PAIR.md).

## 2026-11-20 — ICNA3311 panel operations

1. Executed the ICNA3311 operations through the original DCS player. All
   **15 native cases pass**. Recovered:
   - dimming `53 20/28` and brightness `51 <level>`;
   - sawtooth (page 0x90 `4E`), gamma (page 0x50 `38/39`) and HBM `66 02/00`;
   - paged register read/write;
   - the vendor unlock/lock key sequences around each command.

   See [analysis/MAIN_DISPLAY_PANEL_OPS.md](analysis/MAIN_DISPLAY_PANEL_OPS.md).

## 2026-11-20 — watch-side OTA install path

1. Reverse-engineered the watch-side OTA pipeline that receives a package and
   decides whether to stage it:
   - **Integrity** `0x70161360(crc, buffer, length)` is the standard reflected
     CRC32 (table at `0x709bc4fc` verified as the `0xedb88320` polynomial),
     seeded `0xffffffff`, chained in `0x4000`-byte chunks
     (`ota_calculate_file_crc32` `0x7021e3ba`) and finally inverted — i.e. zlib
     CRC32. Executed natively: **8 cases pass**; `"123456789"` → `0xCBF43926`,
     and a two-chunk run reproduces the one-pass CRC of the 32 bytes.
   - **Validation** (`downloader_request_validate` `0x7021b990`): the received
     CRC32 must equal the declared file CRC32, then the file is **read back from
     flash and re-hashed** to the same CRC32 (`readback CRC32 matched!`) before
     the state advances — a corrupt write is caught before staging.
   - **Persisted records** survive reboot: a download record
     `file_type, file_size, CRC32, received_size, received_CRC32` keyed per type
     (`ota.record.v1.firmware`/`.data`, table `0x709ed450`) and a 40-byte
     `ota.record.v1.upgrade.package`, base64 via `0x7030c06c` into system
     properties (`0x7030c300`).
   - **Catalog**: the 13 upgrade modules at `0x70f60fa8` map file type → install
     path (`firmware.bin`/`data.bin`/`offlineasr_data.zip`); ceilings firmware
     `0x20000000`, data `0x200000`; six downloader delegate callbacks; single
     global state byte at `0x70f95948`.

   See [analysis/MAIN_OTA_INSTALL.md](analysis/MAIN_OTA_INSTALL.md). Vectors,
   native report and evidence regenerate byte for byte; full suite 2,368 OK.

## 2026-11-20 — ZTW622 touch open

1. Executed `ztw622_open` `0x701ebed8` on top of the verified touch register/
   reset/version layer. All **10 native cases pass**. Recovered:
   - bring-up: find `dev_ztw622`, open/configure the I2C bus, configure the
     interrupt pin, attach the handler `0x701eacae`, set the rotation flag;
   - **check-mode probe**: up to three reads of registers `0x13`/`0x121`
     (`0x701eaf56`), soft-reset `0x701eb702(1)` and retry on failure; both
     matching -> normal mode (`+0x1c = 1`), otherwise the version block
     `0x701ebc50` and bootloader mode (`+0x1c = 2`);
   - enable: write `0xd4 = 0x3c`, soft reset, clear interrupt, enable the GPIO
     IRQ (`0x702bda0c`), start the input task (`0x80d3ddd8`, entry `0x701eca9c`),
     program the charge active-nap register `0xe3` (`0x701ebe74`), create the
     poll timer (`0x80d36b96`, callback `0x701eb154`), mark opened
     (`+0x2b = +0x28 = 1`);
   - return codes: `0` normal/bootloader, service error on I2C/attach failure,
     `-5` task-alloc fail, `-6` timer-create fail.

   See [analysis/MAIN_TOUCH_OPEN.md](analysis/MAIN_TOUCH_OPEN.md). Vectors,
   native report and evidence regenerate byte for byte.

## 2026-11-20 — ZTW622 touch delivery (dispatcher + poll timer)

1. Executed the two small delivery helpers above the report handler. All
   **7 native cases pass**:
   - event dispatcher `0x701eac38(dev, mode, value_ptr)` builds a 0x38-byte
     event (`+0=1`, `+8=1`, `+0xc=mode`, `+0xe=*value_ptr`) and calls
     `dev->callback(dev, &event, 0)`; returns `-4` for a NULL device/callback,
     else the callback's result;
   - poll-timer callback `0x701eb154` sets the state byte `0x70f8e100 = 2`,
     notifies the input task (`0x80d3dedc`), and on a non-zero notify restarts
     the 5000 ms timer via `0x701eb102` -> `0x80d36ba0(timer, 0x1388)` (`-4`/`-14`
     on a missing/failing timer).

   See [analysis/MAIN_TOUCH_DISPATCH.md](analysis/MAIN_TOUCH_DISPATCH.md).
   Vectors, native report and evidence regenerate byte for byte.

## 2026-11-20 — ZTW622 TP firmware-upgrade worker

1. Executed the input-task body `0x701eca9c` (dispatched by the state byte at
   `0x70f8e100`). All **4 native cases pass**:
   - **state 1** (upgrade): progress events (`0x701eac38` modes 0..5), stop timer
     / disable IRQ / mark upgrading (`+0x2c=5`); enter bootloader (soft reset,
     registers `0x1d5`, `0xc000=1`, `0xc004`, `0xc002=1`, `0xc003=1`, `0x104=1`,
     `0x1d0`); stream the image in 0x40-byte chunks as 10-byte I2C packets
     `[0x01d1, data[k:k+8]]` (malloc/write `0x701ead14`/free); leave the
     bootloader (`0xc003=0`, `0x104=0`, `0x1d0`); verify each block (read `0x1d2`
     back + `memcmp`); finalize (version, re-enable IRQ `+0x2c=1`, restart timer);
   - **state 2** (work/config-reset `0x701ec2a4`): returns 0, or the log level 3
     on failure.
   - The captured packets are exactly the source image bytes in order. This
     completes the ZTW622 touch driver and the OTA "TP firmware" (types 49/51)
     consumer chain.

   See [analysis/MAIN_TOUCH_UPGRADE.md](analysis/MAIN_TOUCH_UPGRADE.md). Vectors,
   native report and evidence regenerate byte for byte.

## 2026-11-20 — gpio_key driver initialisation

1. Executed `drv_key_init` `0x701e9cbe`. All **3 native cases pass**: it finds
   the board record `gpio_key`, fills the driver object `0x70f92bf4` with the
   per-key timing thresholds (debounce `0x7f`, long press `0x1f4`=500 ms, repeat
   `0x1e`, double/combo window `0x320`=800 ms) and the ops table `0x70f60e2c`,
   then registers the driver as `keyboard` (`0x703192ca`). Returns 0 on success,
   1 when the board record is missing. Two per-key config blocks (stride 0x30).

   See [analysis/MAIN_KEY_INIT.md](analysis/MAIN_KEY_INIT.md). Vectors, native
   report and evidence regenerate byte for byte.

## 2026-11-20 — gpio_key state machine (dispatch + state 0)

1. Executed `gpio_key_state_machine` `0x701e923e` dispatch and state 0. All
   **5 native cases pass**:
   - decode `0x702bd6c8` writes a press/release flag; dispatch on the per-key
     state byte (runtime `0x70f92b74 + key*0x18`) through a 7-entry jump table;
   - state 0 press (flag 0): increment the counter (`+4`); below the threshold
     (config `+0x58`) run the timer check `0x701e8afc`; above it, store the next
     state `0x701e90be` (state 1 if config `+0x50` bit 4 else state 2) then the
     timer check;
   - state 0 release (flag != 0): clear the counter and run the idle handler
     `0x701e8dba`.

   See [analysis/MAIN_KEY_STATE.md](analysis/MAIN_KEY_STATE.md). Vectors, native
   report and evidence regenerate byte for byte.

## 2026-11-20 — gpio_key state machine states 2..6

1. Extended the state machine scope to the single-key paths of states 2..6
   (combo-pending global kept clear). All **19 native cases pass** (states 0
   and 2..6):
   - state 2: press stores state 4/5 (flags bit 5) + upload bit 2; release
     uploads bit 8 then holds (store 3) or ends (upload bit 1, store 0);
   - state 3: press uploads bits 0x10/0x4 + store 5; repeat uploads bit 1, store 0;
   - state 4: press store 6 + upload 0x20; release upload 8, store 0;
   - state 5: press counts; release upload 8, store 0;
   - state 6: press upload 0x40 + store 5; release upload 8, store 0.

   See [analysis/MAIN_KEY_STATE.md](analysis/MAIN_KEY_STATE.md). Vectors, native
   report and evidence regenerate byte for byte.

## 2026-11-20 — gpio_key state machine state 1 + two-key combo (driver complete)

1. Added state 1 and the two-key combo pairing. All **26 native cases pass**
   (all seven states). State 1 single-key: press within the combo window
   debounces; past it (or on release) uploads bit 0x10 + state 2; a pending
   combo stores state 2 without the upload. Two-key pairing: with both keys
   active, records the combo indices, logs `combo_key_1/2`, and within the window
   (config `+0x74`, counters above `+0x58`) sets the pending flag `0x70f8e0dc`
   and posts bit 0x400 (else bit 0x10); both resolve to state 2.

   The whole **gpio_key driver** (init + dispatch + all 7 states incl. combo) is
   now executed. See [analysis/MAIN_KEY_STATE.md](analysis/MAIN_KEY_STATE.md).
   Vectors, native report and evidence regenerate byte for byte.

## 2026-11-20 — sensor-hub LSM6DSO descriptor operations

1. Executed the IMU sensor descriptor callbacks. All **10 native cases pass**;
   the verified mode setter (`0x80f70da2`) and FIFO drain (`0x80f710ac`) are
   stubbed:
   - accel/gyro **enable** (`0x80f70f28`/`0x80f70f62`): mode set then mark the
     sensor running (`0x80f17030`/`0x80f1702c`); mode-set failure returns 2;
   - accel/gyro **disable** (`0x80f71046`/`0x80f71c24`): mode off, latch the
     power selector, store the full-scale defaults, log;
   - accel **control** (`0x80f716b2`): command 0 self-test query + event,
     command 2 FIFO flush, else no-op.

   See [analysis/SENSORHUB_IMU_OPS.md](analysis/SENSORHUB_IMU_OPS.md). The
   LSM6DSO driver is now executed end to end except the FIFO read callback
   `0x80f714a0` and the ioctl dispatchers `0x80f716ec`/`0x80f71d58`. Vectors,
   native report and evidence regenerate byte for byte.

## 2026-11-20 — ICNA3311 DSI command-write dispatch

1. Executed `mhs_dc_write_cmd` `0x701620f0` with the DSI engine idle
   (`0x80c1220c = 0`, semaphores skipped). All **6 native cases pass**:
   packetization by the configured kind byte `0x80c00c8c` (kind 2 -> short
   `cmd[0]<<8` type 2) or by length (MIPI data type `0x05`/`0x15`/`0x39`), then
   the low-level writer `0x702a1eb0(config, type, byte0, &cmd[1], len-1)`; NULL
   buffer/zero length -> -10, writer failure -> -1, success -> 0.

   See [analysis/MAIN_DISPLAY_DSI.md](analysis/MAIN_DISPLAY_DSI.md). The
   controller programming `0x70161e66` (0x9a000000 MMIO), the active
   semaphore path and the frame DMA path remain (hardware orchestration).
   Vectors, native report and evidence regenerate byte for byte.

## 2026-11-20 — RTL8763 Bluetooth vendor HCI CRC16

1. Executed `0x703ceb56(crc, buffer, length)`, the vendor HCI command CRC16.
   All **7 native cases pass**: reflected CRC16/MODBUS (poly 0xA001, table
   `0x70a806a8` verified), seed 0xFFFF, `"123456789"` -> `0x4B37`; a two-chunk
   run reproduces the one-pass CRC.

   See [analysis/MAIN_BT_HCI_CRC.md](analysis/MAIN_BT_HCI_CRC.md). Vectors,
   native report and evidence regenerate byte for byte.

## 2026-11-20 — sensor-hub LSM6DSO accelerometer ioctl dispatch

1. Executed the accelerometer ioctl `0x80f71d58` command routing. All **4
   native cases pass**: command `0x01` -> `0x80f62f90`, `0xb2` -> `0x80f6300e`,
   unrouted -> `CMD%d unsupport` logger. Decoded the full ~17-command map from
   the jump tables `0x80fd8658` (`0x9d..0xab`) and `0x80fd8694` (`0x81..0x86`).

   See [analysis/SENSORHUB_IMU_IOCTL.md](analysis/SENSORHUB_IMU_IOCTL.md).
   Vectors, native report and evidence regenerate byte for byte.

## 2026-11-20 — SpellboundOS kernel foundation (traps + timer)

Shifted from reverse engineering to building the new OS (see [GOAL.md](GOAL.md),
[kernel/README.md](kernel/README.md)). Extended the bare RV32 QEMU-virt prototype
(boot + UART echo) with the first real kernel foundations:

- **Machine-mode trap handling**: a trap vector (`kernel/arch/riscv/trap.S`) that
  saves the caller-saved registers, calls `trap_handler`, restores and `mret`s;
  `trap_init` installs `mtvec` in direct mode. Synchronous exceptions print
  `mcause`/`mepc` and park.
- **CLINT machine timer** (`kernel/arch/riscv/timer.c`): a periodic 100 Hz tick
  via `MTIE` + global `MIE`, a 64-bit tick counter, and safe RV32
  `mtime`/`mtimecmp` access.
- **Console module** (`kernel/console.c`): UART `puts`/`puthex`/`putdec`/`getc`.
- `main.c` now boots → installs traps → polled echo → starts the tick → prints
  one `tick N` line per second.

Verified by a clean `-Werror` build (clang + LLVM `ld.lld`) and disassembly
inspection: `mtvec` → `trap_vector` (4-aligned, `mret` present), CLINT
`mtimecmp`/`mtime` access and `csrs mie`. **Runtime test not run in this
environment**: `make test` (`tests/qemu_boot.py`, updated to verify boot + echo +
first tick) needs a system `qemu-system-riscv32`, which is not installed here
(only user-mode `qemu-riscv32`, which cannot run a bare-metal kernel). Build with
`make LLD=<path to ld.lld>` where `ld.lld` is not on PATH.

## 2026-11-20 — SpellboundOS cooperative scheduler

Added a round-robin task scheduler on top of the tick:

- `context_switch` (`kernel/arch/riscv/switch.S`) saves the callee-saved
  registers and `ra` of the current task, swaps stack pointers, and restores the
  next task; a `task_trampoline` runs the task function and then `task_exit`.
- `kernel/sched.c`: `task_create` (sets up an initial context frame on the
  task's own stack), `task_yield`, `task_exit`, `sched_run` (drives tasks from
  the boot context and returns when all exit), up to 8 tasks.
- `main.c` creates two tasks that print `A1 B1 A2 B2 A3 B3` by yielding in
  round-robin, runs them to completion, then enters the idle/tick loop.

Clean `-Werror` build (10 KiB ELF). `tests/qemu_boot.py` now also checks the
round-robin interleaving and the `all tasks done` line. Still verified by build
+ disassembly only (no `qemu-system-riscv32` in this environment to run it).

## 2026-11-20 — SpellboundOS kernel heap (host-tested)

Added `kernel/kmem.c`: a first-fit kernel heap (8-byte alignment, block split on
allocation, forward coalescing on free) with `kmalloc`/`kfree`/`kmem_init`/
`kmem_get_stats`. The allocator is written with `uintptr_t` address arithmetic so
its logic is **portable and unit-tested on the host**: `tests/test_kmem.c`
(included directly, 64 KiB buffer, asserts first-fit, split, coalesce and OOM)
runs under clang with AddressSanitizer/UBSan via `tests/test_kmem_host.py` in the
Python suite — this is the first piece of OS code verified at **runtime** here
(QEMU not required). `main.c` initialises a 32 KiB heap and prints its stats.

## Next work — OS build

- A device/driver registration model; preemptive scheduling (reschedule from the
  timer trap); board abstraction (QEMU vs Bip 6).
- Run `make test` on a host with `qemu-system-riscv32` to confirm boot/echo/
  scheduler/tick at runtime.

## Reverse-engineering remainder (hardware transport/DMA — poor fit for native execution)

- Display: the semaphore-serialized active path, the `0x9a000000` controller
  programming `0x70161e66` and the frame path (`write_frame_work_out`, framebuffer
  DMA, TE interrupt). `mhs_dc_read_cmd` `0x70161f2a`.
- BT: the HCI command builder, `hci_send_any`, the H5/three-wire UART transport
  on `uart2` and the `rtl8763_pack.bin` patch-RAM loader.
- IMU read callback `0x80f714a0` and ioctl dispatchers `0x80f716ec`/`0x80f71d58`.
- OTA bootloader apply: the post-reboot `Upgrade bootloader/firmware/boot
  resource` staging, the cryptographic image signature it checks (beyond the
  CRC32 transfer integrity now covered), and the backup-firmware recovery path
  (`.backup_start`, `backup_fw_sign.zip`).
- Bluetooth controller: RTL8763 transport below `bx_hal_trans_*`
  (`0x702be72a`/`0x702be7b8`), the `serial_dev_*` UART layer on `uart2`,
  `hci_send_any`, and the patch-RAM loader (`load patch ram from %s`).
- Buttons: `gpio_key_state_machine` `0x701e923e`. There are two keys,
  `(0, pin 19)` and `(1, pin 54)`, with per-key timing words and event bits
  `0x1`–`0x800`.
- Display: the framebuffer→DSI refresh path, TE IRQ and the interface
  enable/disable bodies `0x702c8208`/`0x702c8218`; `ztw622_open` `0x701ebed8`.
- Sensor-hub IMU: the descriptor callbacks (open/close/rate/flush) that call
  the now-executed mode setter and FIFO drain, IRQ event `0x101` scheduling,
  the gyroscope delivery caller and the algorithm hook `0x80f63092`. See
  [analysis/SENSORHUB_IMU_FIFO.md](analysis/SENSORHUB_IMU_FIFO.md).

- Main kernel: execute `vTaskSuspend`/`vTaskResume`, the idle-task termination
  sweep, dynamic `xTaskCreate`, mutex priority inheritance and the queue/
  semaphore/event-group/notification APIs. `vTaskDelete`/`prvDeleteTCB`,
  `vTaskDelay` and task state/priority query now execute; see
  [analysis/MAIN_TASK_QUERY.md](analysis/MAIN_TASK_QUERY.md),
  [analysis/MAIN_TASK_DELETION.md](analysis/MAIN_TASK_DELETION.md) and
  [analysis/MAIN_TASK_DELAY.md](analysis/MAIN_TASK_DELAY.md).
- Main interrupts: recover the remaining device interrupt handlers (the
  zero-argument sources and the shared `0x70293d50`), execute the deep-sleep
  save/`wfi`/resume twins on hardware, and validate preemption/nesting and
  timer frequency. The power-management wake gate, dynamic re-registration and
  wake body now execute; see [analysis/MAIN_PM_WAKE.md](analysis/MAIN_PM_WAKE.md)
  and [analysis/MAIN_TRAP_IRQ_DISPATCH.md](analysis/MAIN_TRAP_IRQ_DISPATCH.md).
- Keep the standalone boot/backup/recovery feasibility gate a priority alongside
  native subsystem work: the signed boot chain and device-specific restoration
  remain unresolved and cannot be closed by additional HR test counts alone.
  The main-firmware boot gate now executes: the loader enters `0x70160000`
  only on a positive signature verification, and failures/oversize never jump
  into the image; see [analysis/MAIN_BOOT_GATE.md](analysis/MAIN_BOOT_GATE.md).
  The caller `0x80c00454` now shows the main boot is the unconditional final
  step and a failed verification does not auto-enter recovery; recovery is
  gated by the executed two-key-plus-power detector `0x80c00312` or a
  pre-written `upgrade` record in the analyzed boot manager. See
  [analysis/MAIN_RECOVERY_GATE.md](analysis/MAIN_RECOVERY_GATE.md). Next:
  execute the full boot manager and establish a recoverable OTA restore.
  Selected boot validation, selection, header/counter preparation/completion and
  stopped handoff now execute with supplied board/storage/crypto/BSP services.
  Environment wrappers, cached reason/key policy and the stopped upgrade-record
  caller prefix now execute too. Native environment append/delete, CRC, cached
  lookup/parsing and connected get/set now run with supplied low-level storage.
  Light sector traversal, empty-cache record filters and reservation/maintenance/
  retry policy now execute too. Actual detailed space/record/tail parsing and
  sector-end cache updates now run, including connected reservation after an
  integrity error. Relocation/collection/reformat/default restore, connected
  environment initialization, callbacks, table/readiness binding and dump/reserve
  copying now execute over synthetic services too. Named registry validation,
  handle setup, NVMS mirror repair/rewrite fallback and clean bootstrap now
  execute as well; the ROM table publishes `boots=0`. The original five-backend,
  16-partition configuration and callback bindings are now recovered statically.
  Registry/device population, lazy EFTL descriptor arithmetic and EFTL logical
  translation/page dispatch now execute with supplied lower services. Actual
  QSPI platform initialization/transfer, selected feature/cache/program/erase
  command builders, ROM-version policy and busy deadlines now execute with
  supplied HAL/pin/DMA services and emulated MMIO. Selected actual RAM QSPI HAL
  init/command/direct-FIFO/DMA-wrapper and phase/count/status/clock routines now
  execute too, with supplied timer/DMA internals and authored MMIO. Selected NAND
  feature/cache/write-enable builders connect through actual bus/HAL to the FIFO.
  Actual DMA init/setup/wait/cancel/count/IRQ now execute in a separate guarded
  pass with authored MMIO/cache/timer/callback services. Wait status branches
  differ in tracking cleanup despite both returning zero. Actual QSPI wrappers
  now connect to actual DMA init/setup/wait, including the selected NAND private-
  buffer bus path, with authored statuses/cache/copy services. Each wait retains
  its full timeout budget. Selected full NAND bus initialization now executes
  actual grouped/table-driven pin controls, clock/QSPI/DMA initialization and
  original adjacent descriptor linking, including bus-triggered reinitialization
  followed by transfer. Actual page read now connects BBT remapping, load/status/
  cache builders, busy loops, direct FIFO and private DMA; full timeout and ECC
  failure behavior execute across these layers. Actual program now connects BBT,
  guard, enable/cache/program/status builders and FIFO/DMA too, including complete
  busy timeouts and wrapping column arithmetic. Actual erase/copy/OOB now connect
  both busy loops and original builders through the bus and polling HAL too.
  Source-copy timeout can still return success; destination/erase timeouts fail.
  Supported-family retry/setter/reset checks, page-read recovery and UID/selected
  export now connect through actual bus/HAL/FIFO too, including full timeout and
  stale state cases. Original partition/callback/context/mutex wrappers, ready EFTL
  translation/page/OOB reads and selected registered storage API bounds/read now
  connect through the same lower stack. Follow broader callers/partitions, registry
  and map reconstruction. Selected upper program/logical erase/rewrite now connect
  full-page/OOB staging, original free-block selection and NAND/QSPI/TX DMA too;
  rewrite aliases program and flag updates precede lower assertions. Enabled
  readback, actual bad marking and zero-prefix relocation now connect too; prefix
  allocation failure executes to its original assert. Selected one/two-page
  prefix copying, temporary-buffer lifetime and recursive relocation now execute
  too. Selected combined enabled-readback, repeated outer relocation and scratch
  OOB reuse now execute too. Follow larger migrations, further readback/repair
  branches and complete repair atomicity. The original map scanner now also
  connects three-page bad-marker checking, erase and OOB extraction through
  NAND/BBT/QSPI; duplicate retention and partial scan results are covered with
  authored FIFO records. The selected full initializer/lookup/geometry/format/
  scan/retry and lazy readiness now connect through the lower stack too, over an
  authored eight-block partition and supplied heap/clock services. Follow broader
  registry/probe/BBT startup, distinct heap generations on repeated failures,
  persistent write/retire/reboot reconstruction,
  BBT provenance,
  concurrency and remaining ECC/board integration, physical pin
  mapping, real DMA/IRQ/cache coherency and remaining board services,
  physical retry/UID, BBT provenance/creation and physical ID/geometry
  corroboration. Original candidate matching/probe and driver-root setup now
  execute with supplied services; candidate platform/ID/reset/feature paths now
  also connect through actual QSPI/FIFO for all eleven original descriptors.
  The selected first-chip probe now also joins actual BBT recovery and the
  unsupported-family workaround branch, including real no-table/repair-error
  results. Original UID acquisition and later ioctl export now also join this
  path; actual supported-family reset/E0-level/UID joins candidate 3 with its
  BBT still supplied. Follow wider BBT geometry, initial BBT creation and broader
  startup. Selected root/property/callback/probe/UID/BBT/object registration now
  also connects, including actual lookup/list insertion and retained allocation
  after duplicate rejection. Original object open/reference/ioctl policy and
  post-root NAND geometry/context/BBT consumers now also execute. Main-image
  generic close/reference/write/ioctl and original NAND method consumers now
  execute too. Original main context/chip/BBT-active geometry now also executes,
  with authored selected-descriptor/magic and RTOS state. Main root/wrapper/registry/
  cache/PM publication now joins it with PM/BSP/heap services supplied. Actual
  main probe/matcher/ID/reset builders now also join it over all eleven original
  candidates. Actual main bus/platform/feature packet conversion now also joins
  this path over all eleven descriptors, with HAL/revision/regulator/DMA services
  and auxiliary bodies supplied. Actual main command/FIFO/count/timer/clock/
  revision and DMA wrappers now also execute separately, and original main bus/
  feature packets join them over an authored initialized controller. Follow
  actual main asynchronous/private DMA and nonblocking scheduling, further
  UID/media consumers and alternate chip geometries. Selected full 2000/4000-
  poll read/repair busy limits now execute through actual status FIFO, including
  last-poll ready/ECC discard and ordinary outer recovery after handled errors. Main BBT recovery record/
  reread calls, original three-page marker checks and actual repair erase/program
  now execute through original builders/status and direct QSPI RX/TX FIFO. The
  exact 140-byte backup payload is transmitted without a primary readback; real
  persistence and repair atomicity remain open.
  Actual main block/page remapping now consumes recovered BBT state, and later
  direct page reads execute load/status/x4-cache/FIFO with per-operation state.
  Main BBT verifier/resume/CRC joins the connected repair path; actual context UID
  export also executes, including copied output before mutex release assertion.
  Actual main workaround/reset/level and UID feature/load/
  busy/cache/complement checks now join it, including retained state after UID
  failures and outer probe success without valid acquisition.
  Original main candidate probe/root now joins actual platform/clock/QSPI FIFO/
  revision/DMA initialization and object consumers over all eleven unchanged
  descriptors, including all 33 attempts and actual timeout assertions. DMA
  setup/wait remains separately covered for bounce transfers. Main pin/GPIO
  services, production cache/DMA consumers and live IRQ delivery remain open.
  Main mode-zero reads now connect original private-buffer DMA setup/wait after
  BBT recovery, and mode-zero erase connects original sleep-based polling and
  published guards. DMA data movement and actual scheduling remain unmodeled.
  Main mode-zero program now connects original initialized TX DMA, source staging
  and execute/status with recovered mapping/guards too. Original main IRQ dispatch
  now executes with supplied callbacks and authored pending/registry state;
  original signed cache guards execute inside backend/IRQ and full NAND DMA.
  Original positive-address CSR loops and critical/context/diagnostic bodies now
  execute over explicit register feedback and authored RTOS/thread state too.
  Actual interrupt delivery and physical coherency remain unproved. Follow further main
  UID/BBT consumers and IRQ/events,
  wider storage and PM callers,
  broader close callers, removal/reclamation/concurrency and real property/heap/
  mutex services. Actual retry/
  UID setup/acquisition and UID ioctl export now execute through actual command
  builders and busy loops over a supplied bus. Setter retry exhaustion can return
  zero, and UID ioctl can export prior state after early acquisition errors.
  Physical correction/UID provenance and remaining consumers are open. BBT verifier/resume and block/page remapping now execute with actual CRC
  and supplied storage. Backup repair errors can leave an active RAM table while
  returning zero. Actual remappers also connect to page/program/copy/OOB/erase
  and busy loops over an authored immutable BBT. Actual NAND
  lookup/ioctl/read dispatch, descriptor-backed geometry collection and OOB
  extraction/composition now execute. The selected complete allocation/
  geometry/reset/scan/retry initializer, generic format loops and connected lazy
  publication now execute too, with lower services supplied. Actual page read/
  program/copy/copy-with-OOB/erase now also connect actual BBT remapping, builders,
  busy loops, platform, bus and HAL over authored peripheral inputs; read/source-
  copy timeout can reach success while program/erase reject ff status. Follow lower NAND
  page/ECC/bus transport and physical metadata provenance, alternate format
  handling, remaining
  mapping repair/program/erase paths, SFTL and the concrete physical partition
  map, actual driver callback behavior and rewrite/mutex constraints,
  reserve-image provenance and other factory data,
  broader malformed/stale-cache/concurrency/boundary-read paths,
  real persistence and subsequent boot/recovery/UI
  dispatch, physical reason/gesture behavior, VFS/raw storage/base-address/
  write-atomicity and startup dependencies. Establish a
  physical non-destructive entry/backup/restoration route before device writes.

- Regenerate selected native paths with startup-aware mappings, corrected
  logger return behavior and register-save ABI effects. Current pseudocode
  counts must not be treated as semantic coverage.
- Follow the complete MAX8617X mode/consumer/calibration paths and the health
  IPC pipeline; the selected FIFO fault/recovery/cache primitives, coordinated
  flush, packet allocation/rebinding and mode-1 consumer now have bounded
  native coverage; selected reference/free-call, listener/cache queue and
  mode-2/3 paths now have coverage too. Follow normalized driver reads,
  remaining cache listener registration/application consumers, actual engine
  activation/mask transitions, event scheduling/cleanup and transport beyond
  the now-covered opcode-21 send and main/sensor receive boundaries. Selected
  main registration, retained engine-cache event, engine fanout and engine-7
  non-type-1 HR result handling now have bounded native coverage. Follow real
  algorithm-0x100d initializer 0x708a4818 and other secondary allocation failures,
  supported signal normalization/math and extension
  consumers beyond the now-covered outer allocation/free/restart and borrowed
  view builder. Selected actual setup/component allocation/reset and nested
  cleanup now execute too. Registration/lifetime/dispatch adapters, configuration
  copying and selected guards are covered. Follow motion/minute/reset/wear branches, other
  modes, fusion, malformed input and concurrency paths.
  Validate electrical SPI mode/timing, DMA ownership and live
  sensor operation before implementing hardware code. The selected adapter's
  flag/divider/polling arithmetic and bus/completion/reference contracts are
  now recorded; generic DMA behavior does not prove a configured optical DMA path.
- Audit remaining BBS/volatile-affected exports beyond the selected IPC paths.
  Establish physical timer frequency/continuity across power states and shared-memory attributes/coherency;
  extend guarded DSP support only as required by selected paths. Validate live IRQ/wake/endpoint/
  vring operation and observe exact-multiple fragment behavior.

- Follow population of the capability table and the deeper heart/SpO2 service
  backends; distinguish software records from live hardware measurements.

- Follow the now-reproducible native initializer callbacks to associate nested
  constants and class prototypes with their modules, especially sensor classes
  and BLE callbacks; see the latest report for the 12 callback addresses.

- Map the signed image formats and the loaders for the sensor hub and radio;
  distinguish host-side mathematical signature checks from device behavior.
- Identify the PPG/heart-rate analog front end and the exact SoC silicon, buses
  and memory layout with corroborating evidence beyond driver-name strings.
- Research and validate a non-destructive boot/debug and recovery path, including
  a backup of device-specific data, before considering hardware writes.
- Define the Android/watch transport, authentication and notification/navigation
  contracts, and test them on host and emulator before connecting a watch.
- Follow the native authentication provider/session setup and registered
  callbacks to recover pairing/key provisioning and counter lifecycle; connect
  native module payloads to JS framing before claiming an end-to-end protocol.
- Follow call/audio backends beyond the now-matched application descriptors;
  distinguish map download from the still-unverified Roadstr navigation contract.
- Observe notification rendering and validate a permitted Roadstr handoff.
  The selected legacy listener/store path now reaches a screen request; special
  storage-class/rich/sticky paths and complete UI policy remain open. Reverse
  action serializers are recovered; executing replies/call actions is untested.

# 2026-11-20 — Complete driver registry integration

- Integrated the previously committed device/driver registry into the RV32 build
  and host test targets. Reject invalid or duplicate registrations, clear device
  bindings on reset, and document ownership, synchronization and reset limits.
- Added a host unittest wrapper and checks for duplicates, invalid devices and
  re-registration. The registry is infrastructure only: no hardware driver is
  connected, and reset does not tear down driver resources.
- Keep the cooperative context-switch frame 16-byte aligned, including during
  timer interrupts, and reject null or wrapping task stacks.
- RV32 build and host tests pass; in this sandbox LeakSanitizer requires
  `ASAN_OPTIONS=detect_leaks=0` (ASan and UBSan remain enabled). System QEMU is
  unavailable, so runtime boot and scheduler behavior remain unverified here.

# 2026-11-20 — Harden heap and timer foundations

- Reject heap regions with null or wrapping addresses and allocation sizes that
  overflow the 32-bit block representation. Use subtraction for the split
  threshold so the threshold itself cannot wrap. Host tests cover these cases.
- Read the RV32 64-bit timer counter with machine interrupts temporarily masked,
  restoring the prior enable state. Clamp timer intervals to at least one tick.
- Heap access remains caller-serialized. The timer counter fix has been compiled
  for RV32 but requires system QEMU or hardware for runtime validation.

# 2026-11-20 — RV32 runtime coverage and scheduler lifecycle

- Ran a system QEMU RISC-V build from a temporary directory: boot, serial echo,
  task alternation and the first 100 Hz tick now pass on QEMU virt.
- Scheduler task slots are reusable after exit. Yield from boot and nested
  sched_run are no-ops, preventing an invalid or overwritten boot context. Reject
  stacks that lose too much space to alignment; callers still must provide enough
  stack for their code and interrupts. The scheduler remains cooperative and is
  not safe for concurrent calls from interrupt handlers.
- Added RV32 runtime tests for invalid/full task tables, repeated task lifecycle,
  48,000 yields with timer interrupts, timer counter rollover and interrupt-enable
  preservation, plus heap overflow and coalescing. The counter is seeded near
  rollover by the test; QEMU does not prove real hardware timing or interrupt
  behavior. Host heap and registry tests also pass under ASan/UBSan.
- Build rules now track header dependencies. System QEMU was unpacked locally for
  this run, not installed; future runs require a system QEMU executable or an
  equivalent local setup via the QEMU make variable.

# 2026-11-20 — Board initialization and UART binding

- Startup initializes the QEMU virt board after clearing BSS. The board
  registers and probes its 16550 UART, which supplies the console's byte I/O.
  The board also supplies the addresses and input clock for the machine timer.
- Boot, serial echo, scheduler lifecycle, timer rollover and heap tests pass
  through the same initialization path on RV32 QEMU virt.

# 2026-11-20 — Cooperative task sleep

- Tasks can suspend themselves for a number of timer ticks. The scheduler
  continues to run ready tasks and waits for interrupts on the boot stack when
  all remaining tasks are asleep. The timer interrupt only advances the tick
  counter. The scheduler checks wake times before dispatch.
- QEMU tests cover zero-delay yields, two sleeping tasks, minimum elapsed ticks,
  and a sleeping task waking across the full 64-bit timer counter wrap.

# 2026-11-20 — Machine trap diagnostics

- Unhandled machine traps report the cause, instruction address and trap value,
  mask interrupt sources and park the hart. The timer trap still returns normally.
  A QEMU guest executes an illegal instruction to check the diagnostic through
  the hardware trap vector.
- All QEMU and sanitized host kernel checks pass. The Python suite passed 2,409
  cases on its first run. Its eight errors came from a missing cryptography
  package, including one test module that could not be imported. The three
  affected modules passed all 15 tests with the dependency available, covering
  all 2,418 distinct cases across the two runs.

# 2026-11-20 — Sensor-hub LSM6DSO sample delivery

- The shared FIFO read callback now executes the packet allocator, tagged XYZ
  decoder and release wrapper with authored FIFO inputs. All 13 native cases
  pass, including nine new cases for delivery and failure. The four prior
  empty/error observations reproduce unchanged.
- Verified the accelerometer and dual-stream headers, timestamp backdating,
  calibration offsets, rate cap and overlapping cache compaction. Allocation
  failures preserve pending words. Decoder failures preserve the buffer and
  post event `0x102`; the supplied queue result controls packet freeing.
- All 60 IMU host tests pass. The drain and lower services remain supplied in
  this scope. See [the callback report](analysis/SENSORHUB_IMU_READ.md).

# 2026-11-20 — Backup, boot, Bluetooth and driver evidence

- Added a read-only backup inventory checker and verified the local stock OTA
  against its recorded size and SHA-256. The archive and five image signature
  checks reproduce. The stock reference contains zero verified device readbacks.
- Added six native main boot cases through the original verifier. They check
  the 64-byte signature cutoff, SHA chunk boundaries and both ECDSA outcomes at
  the stock image length. All 16 cases pass with cryptographic leaves supplied.
- Verified the ordered authorization exchange on the same app channel in the
  previously recorded Gadgetbridge reconnect. The report excludes the
  challenge, proof and key bytes. Fresh pairing remains open.
- Connected the original LSM6DSO FIFO drain to sample delivery in three cases
  with supplied SPI responses. All 16 cases pass. The boot and IMU prior
  observations reproduce unchanged, and 152 focused host tests pass.

## SpellboundOS — Timer-driven preemption

- Replaced the separate cooperative switch with a full RV32 integer trap frame.
  Task requests enter through a private ECALL, and the timer can select the next
  runnable task before MRET. New tasks inherit the boot context's interrupt
  enable state, and resumed tasks recover their own saved state.
- Preemption is opt-in. The QEMU test starts workers that spin on each other,
  checks register and interrupt state across switches, and wakes a sleeper
  while a peer stays CPU-bound. The cooperative and boot tests still pass.
- Tasks share memory on hart 0. Stacks must cover trap handling, and callers
  serialize shared kernel resources when preemption is enabled.

## SpellboundOS — External interrupts on QEMU virt

- Configure hart 0's machine PLIC context at board startup and dispatch each
  external machine interrupt by claiming, invoking the device handler and
  completing. Validate registrations and mask unexpectedly enabled sources.
- The QEMU test delivers two successive UART transmit-ready interrupts through
  the PLIC, with a device acknowledgement before each completion. The full
  QEMU kernel suite passes with the external interrupt path present.

## SpellboundOS — Interrupt-driven serial input

- The QEMU virt console receives bytes through its registered UART interrupt.
  The handler drains into a bounded ring and drops new bytes when the ring is
  full. The initial echo waits in WFI before the periodic timer starts. The
  receive check and WFI run with global interrupts masked to avoid a lost wake.
- QEMU boot checks the first interrupt-driven byte and two ordered bursts that
  cross the ring index boundary. The separate PLIC test still verifies two
  successive claims and completions through the UART interrupt source.

## SpellboundOS — Timer deadline accounting

- Ignore interrupt delivery before the programmed deadline. Only an accepted
  tick can preempt a task. Advance from the preceding deadline when possible
  and coalesce missed periods rather than replaying a burst of time slices.
- Tests cover early delivery, short handler latency, delayed service, and the
  earlier logical counter rollover and sleep behavior. All seven QEMU checks
  and the two sanitized host checks pass.

## SpellboundOS — Atomic reservations across task switches

- Clear the hart's LR/SC reservation whenever the trap return changes stacks.
  The dummy SC targets the unused x0 frame slot. QEMU checks that a task cannot
  complete a conditional store using a later reservation made by its peer.

## SpellboundOS — Scheduler events

- Tasks can wait on a binary event. A signal wakes one waiter or latches until
  a task takes it. The scheduler masks global interrupts between checking for
  runnable tasks and entering WFI to avoid losing an interrupt wakeup.
- QEMU covers coalesced signals, signaling before a wait, two tasks waiting on
  one event, and a signal on an unrelated event leaving both tasks blocked.

## SpellboundOS — Console tasks driven by UART readiness

- The UART driver notifies on an empty-to-readable receive queue transition.
  The first echo and ongoing console service wait on a scheduler event. The
  clock report runs in its own sleeping task. A board without usable UART
  interrupts retains polling for input.
- QEMU verifies the first echo with the timer off, both bursts across the queue
  boundary and clock reports before and after the bursts.

## SpellboundOS — Event wait timeouts

- A timed wait returns whether it received a signal. Zero ticks polls and
  consumes the latch. Positive waits expire on the timer without consuming a
  signal that arrives at or after expiry.
- QEMU covers success, timeout while idle, a late signal while the expired task
  still has not run, and a timeout across the 64-bit tick counter wrap. All
  seven QEMU checks and both sanitized host checks pass.

# 2026-11-21 — SpellboundOS ring buffer, mutex/message queue and Goldfish RTC

- **Byte ring buffer (`kernel/ringbuf.c`, `kernel/ringbuf.h`)**: added a
  freestanding, full-capacity bounded byte ring buffer over caller-owned
  storage (single-byte push/pop/peek and bulk read/write). Refactored
  `kernel/drivers/uart16550.c` to use it for the 64-byte console RX queue.
- **Task synchronization (`kernel/sync.c`, `kernel/sync.h`, `task_current()`)**:
  exposed `task_current()` in `sched.h` and cleared reused task sleep/event
  fields in `task_create`. Added `kmutex` (non-recursive, owner-checked mutex
  with blocking and bounded-timeout waits that recompute remaining ticks across
  spurious/barging wakeups and 64-bit tick wrap) and `msgq` (bounded fixed-size
  FIFO message queue with ISR-safe `try_send`/`try_recv` and task-context
  blocking/timed `send`/`recv`).
- **Real-time clock (`kernel/rtc.c`, `kernel/drivers/goldfish_rtc.c`)**: added
  a hardware-independent RTC interface with freestanding 64-bit Unix-to-UTC
  calendar conversion (`rtc_unix_to_datetime`, no libgcc division dependency)
  and a Goldfish RTC driver registered on QEMU `virt` (`rtc0` at `0x00101000`,
  PLIC IRQ 11). Reads latch `TIME_LOW` before `TIME_HIGH` with interrupts
  masked; one-shot alarms write `ALARM_HIGH` before `ALARM_LOW` and clear the
  device interrupt before invoking the callback. `kernel_main` prints the boot
  UTC timestamp when an RTC is bound.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` over
    `test_kmem_host`, `test_driver_host`, `test_ringbuf_host`, `test_sync_host`,
    `test_rtc_host`): all five C/ASan/UBSan test suites pass cleanly under
    `-Werror -fno-sanitize-recover=all`.
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all eight RV32 QEMU test
    ELFs (including new `sync_test.elf` and `rtc_test.elf`); `llvm-objdump`
    confirms register access order in `goldfish_rtc.o`.
  - **Runtime QEMU tests not executed in this environment**: `qemu-system-riscv32`
    is not installed here, so `make test` remains to be run on a host with
    system QEMU.

# 2026-11-21 — SpellboundOS bus layer (GPIO/I2C/SPI), watch input, gpio_keys and syscon

- **Board power control (`kernel/drivers/sifive_test.c`, `kernel/board.h`)**:
  added the SiFive Test syscon driver (`syscon0` at `0x00100000`, `0x5555`
  poweroff, `0x7777` reboot, `0x3333` fail) registered and probed by QEMU
  `virt` during `board_init`, exposing `board_poweroff()` and `board_reboot()`
  with a safe masked-interrupt `wfi` park fallback.
- **Bus abstractions (`kernel/bus.c`, `kernel/bus.h`)**: added freestanding,
  validated GPIO, I2C and SPI registries and dispatch helpers (`gpio_configure`,
  `gpio_read`, `gpio_write`, `gpio_set_irq`, `i2c_transfer`, `i2c_write_read`,
  `i2c_reset`, `spi_transfer`, `spi_write_then_read`).
- **Watch input queue and portable button driver (`kernel/input.c`,
  `kernel/drivers/gpio_keys.c`)**: added an ISR-safe input event queue backed
  by `msgq` (with automatic tick timestamping and drop accounting) plus an
  independently authored multi-key debouncer and gesture state machine
  supporting short click, double click, long press and simultaneous two-key
  combo detection over `bus.h`.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    six `test_*_host.py` modules): **6/6 pass** under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`), covering syscon MMIO values,
    GPIO/I2C/SPI bounds and framing, input overflow/stamping, and every
    `gpio_keys` gesture transition.
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all nine RV32 QEMU test
    ELFs (including new `input_test.elf`). Runtime QEMU execution still awaits
    a host with `qemu-system-riscv32`.

# 2026-11-22 — SpellboundOS sensor delivery, LSM6DSO IMU (SPI) and ZTW622 touch (I2C)

- **Sensor sample delivery (`kernel/sensor.c`, `kernel/sensor.h`)**: added an
  ISR-safe `msgq`-backed `sensor_sample` queue (`sensor_init`, `sensor_post`
  with automatic tick stamping and drop accounting, `sensor_poll`,
  `sensor_wait`, `sensor_wait_for`) plus `sensor_remap_xyz` implementing all
  eight orthogonal 3D board orientations and wrist-flip negation with
  overflow-safe `int16_t` clamping.
- **LSM6DSO 6-axis IMU driver (`kernel/drivers/lsm6dso.c`,
  `kernel/drivers/lsm6dso.h`)**: independently authored 4-wire SPI driver over
  `bus.h` implementing `CTRL3_C` software-reset polling, 3-attempt `WHO_AM_I`
  (`0x6C`) probing, I3C disable, BDU/IF_INC, accelerometer and gyroscope
  ODR/full-scale/power-mode configuration, continuous FIFO batching, direct raw
  axis reads, and chunked 7-byte tagged FIFO draining (`XL_NC` tag 2, `GYRO_NC`
  tag 1) with calibration offsets, orientation remap, overrun recovery and
  delivery into `sensor.h`.
- **ZTW622 touch controller driver (`kernel/drivers/ztw622.c`,
  `kernel/drivers/ztw622.h`)**: independently authored 16-bit LE I2C driver
  (`0x20`) over `bus.h` with automatic I2C bus-reset retry, optional GPIO
  hardware reset, `0x01F8`/`0xC000`/`0x09D2`/`0x0FF8` probe sequence with
  `0x0120` fallback checking chip ID `0xE622`, firmware version and resolution
  reads, active/nap config, 3-attempt interrupt clearing (`0x0003`), 2-finger
  DOWN/MOVE/UP slot tracking with 0°/90°/180°/270° rotation and 180° flip,
  large-object (`0x0010`) and wake-gesture (`0x0126`) dispatch to `input.h`.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    seven `test_*_host.py` modules): **7/7 pass** under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`).
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all ten RV32 QEMU test ELFs
    (including new `sensors_test.elf`).

# 2026-11-22 — SpellboundOS ALS, chargers, haptic motor, RGB565 framebuffer and ICNA3311 display

- **STK31E60 ambient light sensor (`kernel/drivers/stk31e60.c`, `.h`)**:
  independently authored I2C (`0x48`) driver over `bus.h` with 3-attempt
  read/write retries, chip ID (`0x3E == 0xE0`) probe, trim/init sequence,
  pure-integer integration time encoding (`16.6 ms -> 0x00A6`), gain scaling,
  data-ready polling (`0x10` bit 7), cached fallback on read errors and
  `SENSOR_ALS` publishing into `sensor.h`.
- **CW6305 and AW32012 battery chargers (`kernel/drivers/charger.c`, `.h`)**:
  unified I2C charger interface with runtime auto-probe (`0x0B` CW6305 then
  `0x49` AW32012), write-on-change charge enable, 4-segment piecewise CW6305
  (10–470 mA) and linear AW32012 fast/pre-charge current encoders, AW32012
  unlock/relock VBUS reset (`0x69`/`0x21`), CW6305 WDT-clearing poweroff and
  status/fault decoding.
- **Haptic vibration motor (`kernel/drivers/motor.c`, `.h`)**: portable GPIO
  haptic driver over `bus.h` with level duration mapping (1–8 ->
  25/25/50/50/80/130/25/25 ms, default 1000 ms) and non-blocking tick-based
  multi-step haptic pattern playback.
- **RGB565 framebuffer & ICNA3311 AMOLED panel (`kernel/fb.c`, `.h`,
  `kernel/drivers/icna3311.c`, `.h`)**: freestanding RGB565 2D graphics engine
  (clipping, lines, rounded rects, circles, filled triangles, compact 5x7
  scalable ASCII font and dirty-rectangle tracking) paired with an
  independently authored ICNA3311 MIPI DCS driver (RDID1–3 `0xDA/0xDB/0xDC`
  9-variant probe, DCS command-table player, page-0 unlock/lock
  brightness/dimming/HBM, power control and even-aligned dirty-rect `0x2A/0x2B/0x2C`
  flush).
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    eight `test_*_host.py` modules): **8/8 pass** under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`).
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all eleven RV32 QEMU test
    ELFs (including new `display_test.elf`).

# 2026-11-22 — SpellboundOS watch services, SpellboundFit wire protocol and interactive shell

- **Watch notification, Roadstr navigation and call services (`kernel/notify.c`,
  `.h`)**: added an interrupt-safe 16-item newest-first notification store with
  unread accounting, oldest-entry eviction, up to 4 quick actions per
  notification and action dispatch callbacks; plus a Roadstr turn-by-turn
  navigation store (11 maneuvers, roundabout exit, distance, ETA, street/next
  street, revision tracking) and incoming/active call state store.
- **SpellboundFit v1 binary link protocol (`kernel/proto.c`, `.h`)**:
  independently authored transport-agnostic framed protocol (`"SB"` magic,
  version 1, type, LE16 sequence/length, up to 256-byte payload, reflected IEEE
  CRC-32 trailer). Includes a streaming byte-by-byte decoder that recovers from
  noise and CRC faults, watch-to-phone encoders (`NOTIFY_ACTION`, `TELEMETRY`),
  and `proto_dispatch` wiring `PING`, `TIME_SYNC`, `NOTIFY_POST`,
  `NOTIFY_DISMISS`, `NAV_UPDATE`, `NAV_CLEAR` and `CALL_STATE` into watch
  services with `PONG`/`ACK`/`NACK` responses.
- **Interactive console command shell (`kernel/shell.c`, `.h`)**: freestanding
  line-editing shell with quoted-argument tokenization, custom command
  registration and built-in `help`, `uptime`, `date`, `heap`, `drivers`,
  `sensors`, `input`, `notify`, `nav`, `poweroff` and `reboot` commands.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    nine `test_*_host.py` modules): **9/9 pass** under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`).
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all twelve RV32 QEMU test
    ELFs (including new `shell_test.elf`).

# 2026-11-22 — SpellboundOS power manager, watch UI compositor and Bip 6 board descriptor

- **Power & auto-brightness manager (`kernel/power.c`, `.h`)**: added
  `POWER_ACTIVE` / `POWER_DIM` / `POWER_AOD` / `POWER_SLEEP` screen state
  machine with inactivity timeouts, wake/sleep transitions, pure-integer
  piecewise ALS lux-to-brightness curve (24..255), HBM activation (>= 245),
  battery/DND/haptics state and `power_apply_panel()` synchronization into
  `icna3311`.
- **Watch UI compositor (`kernel/ui.c`, `.h`)**: added freestanding RGB565 UI
  compositor driven by `input_event`s and rendering into `struct fb`:
  - `UI_SCREEN_WATCHFACE` (local timezone RTC clock, date, battery bar, unread
    notification badge, steps/HR footer and low-burn-in AOD mode);
  - `UI_SCREEN_NOTIFICATIONS` (card view, selection, dismiss on long press and
    quick-action firing on double click/tap);
  - `UI_SCREEN_NAVIGATION` (Roadstr turn-by-turn screen with geometric maneuver
    arrows for straight/left/right/roundabout/U-turn/arrive, meters/km
    formatting, street name and ETA, auto-promoting on new maneuver revisions);
  - `UI_SCREEN_CALL` (incoming/active call overlay with auto-promotion);
  - `UI_SCREEN_QUICK_SETTINGS` (interactive toggles for Auto-Brightness, DND,
    Haptics and AOD).
- **Bip 6 hardware inventory header (`kernel/boards/bip6/board_desc.h`)**:
  read-only C constants consolidating the verified Bip 6 (`mhs003`) peripheral
  buses, addresses, GPIO pins, rails and display dimensions from `analysis/`.
  No Bip 6 bootable image is produced while backup/recovery/boot remains gated.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    ten `test_*_host.py` modules): **10/10 pass** under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`).
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all thirteen RV32 QEMU test
    ELFs (including new `ui_test.elf`).

# 2026-11-22 — SpellboundOS KV settings store, IMU activity pipeline and Python companion protocol bridge

- **Power-fail-safe KV store (`kernel/kv.c`, `.h`)**: added an append-only
  log-structured key-value store with `"SK"` record headers, IEEE CRC-32
  integrity checks, tombstone deletion, clean torn-tail recovery on remount,
  scratch-buffered log compaction (`kv_compact`) and `u32` helpers.
- **IMU activity & wrist-wake pipeline (`kernel/activity.c`, `.h`)**: added a
  pure-integer (`isqrt_u32`, no libgcc/FPU) pedometer with exponential baseline
  tracking, hysteresis peak detection and 3-step cadence confirmation (rejecting
  isolated jolts), distance/calorie estimators, and a cooldown-gated wrist-raise
  wake detector.
- **Python companion protocol & Roadstr bridge (`companion/protocol.py`,
  `companion/roadstr.py`)**: implemented the companion-side SpellboundFit v1
  binary framed codec (`StreamDecoder`, `PING`/`TIME_SYNC`/`NOTIFY_POST`/
  `NOTIFY_DISMISS`/`NAV_UPDATE`/`NAV_CLEAR`/`CALL_STATE`/`NOTIFY_ACTION`/
  `TELEMETRY`) plus an English/Italian Roadstr turn-by-turn notification parser.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    eleven `test_*_host.py` modules plus `tests/test_companion_proto.py`):
    **all pass** under Clang ASan+UBSan (`-Werror -fno-sanitize-recover=all`),
    including a live Python -> C (`kernel/proto.c` + `kernel/notify.c`) ->
    Python binary wire interoperability round-trip.
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all fourteen RV32 QEMU test
    ELFs (including new `activity_test.elf`).

# 2026-11-22 — SpellboundOS AG3335 GNSS PAIR/NMEA driver and unified watch_app runtime

- **AG3335M GNSS driver (`kernel/drivers/ag3335.c`, `.h`)**: independently
  authored PAIR/NMEA protocol driver matching the verified `$PAIR<code>[,<params>]*HH\r\n`
  framing and XOR checksums (`$PAIR002*38`, `$PAIR104,1*22`,
  `$PAIR066,1,1,1,1,0,0*3A`), `PAIR001` acknowledgement parsing and pure-integer
  fixed-point NMEA `$GxRMC`/`$GxGGA` parsing (signed microdegrees, satellites,
  0.1-knot speed and decimeter altitude, zero FPU/stdio).
- **Unified watch runtime (`kernel/watch_app.c`, `.h`)**: end-to-end vertical
  slice orchestrator binding `input.h`, `sensor.h`, `activity.h`, `proto.h`,
  `notify.h`, `kv.h`, `power.h`, `motor.h`, `ui.h` and `icna3311.h` into
  `watch_app_init` / `watch_app_feed_proto` / `watch_app_step` /
  `watch_app_save_settings` (draining input & sensors, triggering DND-aware
  haptic patterns, waking on wrist-raise/alerts, forwarding UI quick actions as
  `PROTO_NOTIFY_ACTION`, emitting periodic `PROTO_TELEMETRY`, flushing dirty
  framebuffer regions to ICNA3311 and persisting settings in KV).
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    twelve `test_*_host.py` modules plus `tests/test_companion_proto.py`):
    **all pass** under Clang ASan+UBSan (`-Werror -fno-sanitize-recover=all`).
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all fifteen RV32 QEMU test
    ELFs (including new `watch_app_test.elf`).

# 2026-11-22 — SpellboundOS MAX8617X optical PPG driver and integer HR estimator

- **MAX8617X optical PPG SPI driver (`kernel/drivers/max8617x.c`, `.h`)**:
  independently authored SPI driver over `bus.h` implementing 10-bit FIFO count
  (`((reg3 & 0xC0) << 2) | reg4`), `0x08 0x80` burst reads, big-endian 32-bit
  word unpacking (`channel[30:29]`, `meas_id[28:24]`, sign-extended 20-bit
  `value[19:0]`), frame-word alignment and overflow recovery touching registers
  `0x09`/`0x0A`/`0x0D`.
- **Pure-integer PPG heart-rate estimator (`kernel/hr.c`, `.h`)**: freestanding
  no-FPU heart-rate estimator with slow DC baseline removal, low-pass
  smoothing, adaptive peak detection with 40–220 BPM physiological bounds,
  median-of-5 inter-beat-interval (IBI) filtering, 3-second no-beat flatline
  invalidation and `SENSOR_HEART_RATE` publishing into `sensor.h`.
- **Verification**:
  - Host sanitized suite (`make test-host` and `python3 -m unittest` across all
    thirteen `test_*_host.py` modules): **13/13 pass** under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`), verifying 60 / 75 / 140 BPM waveforms
    within ±2 BPM and flatline invalidation.
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all sixteen RV32 QEMU test
    ELFs (including new `hr_test.elf`).

# 2026-11-22 — SpellboundOS RTL8763 HCI framing, RFC 8439 ChaCha20-Poly1305 and encrypted companion link

- **RTL8763 Bluetooth HCI framing (`kernel/drivers/rtl8763.c`, `.h`)**:
  independently authored reflected CRC16/MODBUS (`0xA001`, seed `0xFFFF`,
  `"123456789" -> 0x4B37`), HCI H4 standard/vendor-CRC command builders and
  H5 SLIP byte-stuffing encoder/decoder (`0xC0`/`0xDB`) for `uart2`.
- **Freestanding cryptography (`kernel/crypto.c`, `.h`)**: zero-dependency,
  zero-heap, constant-time-verified FIPS 180-4 SHA-256, RFC 2104/4231
  HMAC-SHA256, RFC 5869 HKDF-SHA256 and RFC 8439 ChaCha20-Poly1305 AEAD (5×26-bit
  limb Poly1305, zero libgcc division).
- **Authenticated encrypted companion link (`kernel/secure_link.c`, `.h`,
  `companion/secure_link.py`)**: mutual-proof HKDF handshake (`HELLO` /
  `HELLO_ACK` with 32-byte watch HMAC proof), directional ChaCha20-Poly1305
  session keys and strict monotonic 64-bit anti-replay counters with a pure-Python
  companion mirror verified live against `kernel/secure_link.c`.
- **Verification**:
  - Host sanitized suite (`tests/test_bt_crypto_host.py`,
    `tests/test_companion_secure.py` and full `make test-host`): all **14/14** C
    host suites + Python↔C encrypted interop pass under Clang ASan+UBSan
    (`-Werror -fno-sanitize-recover=all`), including official FIPS/RFC test
    vectors and replay/tamper rejection.
  - RV32 cross-build (`clang` + NDK `ld.lld` + `llvm-objcopy`): clean `-Werror`
    build of `spellbound.elf`, `spellbound.bin` and all seventeen RV32 QEMU test
    ELFs (including new `crypto_test.elf`).

# 2026-11-22 — SpellboundOS desktop C-kernel watch simulator and PNG screen exporter

- **Host C-kernel simulator (`companion/sim_host.c`, `companion/simulator.py`,
  `companion/cli.py`)**: compiles the actual freestanding C SpellboundOS stack
  (`watch_app`, `ui`, `fb`, `power`, `proto`, `secure_link`, `crypto`, `notify`,
  `activity`, `kv`, `hr`, `motor`, `icna3311`, `shell`, `input`, `sensor`, `rtc`)
  at Bip 6's 390×450 RGB565 resolution into `build/host/libspellbound_sim.so`
  and drives it from Python over an encrypted ChaCha20-Poly1305 session.
- **Zero-dependency PNG renderer & CLI (`make sim-demo`)**: converts the live
  RGB565 framebuffer into standard PNG images using Python `zlib`, exporting
  all six watch screens (Watchface, Notifications, Roadstr Navigation, Incoming
  Call, Quick Settings and AOD) and supporting direct shell inspection.
- **Verification**:
  - `python3 -m unittest tests.test_simulator -v`: compiles the shared library
    with `-Werror` and verifies encrypted PING/PONG, notification + quick-action
    round-trip, Roadstr auto-promotion, walking pedometer + ALS HBM + telemetry,
    live shell commands and 6 valid rendered 390×450 PNG screenshots.

# 2026-11-22 — SpellboundFit Android companion app (Protocol, ChaCha20-Poly1305 SecureLink, Roadstr bridge & BLE GATT)

- **Android Gradle project (`android/SpellboundFit/`)**: independently authored
  Android companion application targeting `compileSdk`/`targetSdk` 35 (`minSdk`
  26, Java 17):
  - `dev.spellboundfit.protocol.Protocol`: byte-exact SpellboundFit v1 binary
    framed codec (`"SB"`, IEEE CRC-32, `StreamDecoder`) matching `kernel/proto.c`;
  - `dev.spellboundfit.protocol.SecureLink`: pure-Java RFC 8439
    ChaCha20-Poly1305 AEAD + HKDF-SHA256 mutual-proof handshake and monotonic
    anti-replay matching `kernel/secure_link.c`;
  - `dev.spellboundfit.roadstr.RoadstrParser`: English and Italian Roadstr
    turn-by-turn notification parser;
  - `dev.spellboundfit.ble.BleWatchClient`: BLE GATT client with MTU
    negotiation, CCCD subscription, encrypted handshake and telemetry/action
    callbacks;
  - `dev.spellboundfit.service.WatchNotificationListener`: Android
    `NotificationListenerService` forwarding phone alerts and Roadstr guidance
    to the watch and triggering `PendingIntent` actions on watch replies;
  - `dev.spellboundfit.MainActivity`: status/telemetry dashboard with
    notification-listener permission shortcut, time sync and test senders.
- **Verification**:
  - `python3 -m unittest tests.test_android_companion -v`: compiles **all**
    Android app and test Java sources cleanly with `javac -Xlint:all -Werror`
    against `android-35/android.jar`, passes the pure-JVM RFC 8439 / CRC-32 /
    Roadstr suite, and passes a **live bidirectional Java ↔ C encrypted session**
    (handshake, encrypted notification, replay rejection, encrypted Roadstr
    navigation) against the ASan+UBSan-instrumented `kernel/crypto.c` +
    `kernel/secure_link.c` + `kernel/proto.c` watch binary.

# 2026-11-22 — SpellboundFit signed Android APK packaging and BLE scan/connect UI

- **Offline Android APK builder (`android/SpellboundFit/build_apk.py`, `make android-apk`)**:
  compiles resources (`aapt2 compile`/`link`), Java 17 bytecode (`javac -Xlint:all -Werror`),
  Dalvik `classes.dex` (`d8 --min-api 26`), aligns (`zipalign -p 4`) and signs
  (`apksigner sign` + `apksigner verify --verbose`) an installable
  `build/android/SpellboundFit-debug.apk` (`dev.spellboundfit`, minSdk 26,
  targetSdk 35) directly against Android SDK 35 and build-tools 36.0.0.
- **Companion UI BLE scan & PSK persistence (`MainActivity.java`)**: added
  `BluetoothLeScanner` discovery for Spellbound/Bip devices, `SharedPreferences`
  persistence for target BLE MAC and 32-byte hex PSK, encrypted connect/disconnect
  controls and incoming-call test sender.
- **Verification**:
  - `make android-apk` and `python3 -m unittest tests.test_android_companion -v`:
    **2/2 pass** (full `javac` compile + JVM unit suite + live Java ↔ C
    encrypted session + signed APK packaging & `apksigner verify` + `aapt2 dump badging`).
  - Note: `/usr/bin/qemu-riscv32-static` (user-mode) is present on this host,
    while system `qemu-system-riscv32` is not installed; full RV32 runtime
    execution of the 17 compiled ELFs remains pending a host with
    `qemu-system-riscv32`.

# 2026-11-22 — Physical Bip 6 backup, recovery and signed boot feasibility

- Observed the existing encrypted Bip 6 LE connection and Gadgetbridge GATT
  channel through Android diagnostics. USB and ADB enumerated the phone. The
  USB device list was identical while the watch was charging on its puck.
- Reproduced the stock OTA 4.6.0.3 inventory and all six archive/image signature
  checks. All 85 targeted audit, signature, boot/recovery and OTA tests passed.
- Found Zepp's generic reinstall procedure for failed startup. Applicability
  to A2435 and preservation of its device-specific data remain unverified.
  The [feasibility record](analysis/RECOVERY_INPUTS.md) tracks the missing
  physical backup, stock restore rehearsal and accepted standalone boot path.
  No watch recovery, reset, install or flash write was performed.

# 2026-11-22 — Root of trust: boot-chain anchor located in the bootloader

- Established where the signed boot chain is anchored. The verifier
  `0x80c0e144` copies a fixed 64-byte constant from the bootloader body
  (offset `0x37094` in `META/bootloader_sign.bin`) and runs ECDSA secp256k1
  against it; the embedded key is on-curve and verifies the bootloader, main
  firmware, recovery, factory-test and sensor-hub signatures. The anchor is a
  constant inside the mutable bootloader image, **not** read from eFuse/OTP, so
  controlling the bootloader controls every downstream check. The standalone-boot
  obstacle reduces to one fact absent from the OTA: whether the on-die mask ROM
  (stage 0) enforces a signature on the bootloader itself.
- Recorded the on-chip secure-boot surface present in the bootloader (eFuse power
  domain, unique die id, good-die check, write-protected boot partition) as
  byte-scan evidence; presence is not proof of enforcement. Boot image sits on
  `nandraw` offset 0, size 1 MiB; the device has no wired debug port, so any
  write stays over-the-air.
- Public review (2026-11-22) found no teardown, chip id, mask-ROM dump or boot
  mode for Bip 6 / A2435 / `mhs003` / `AX861`; legacy Amazfit Pace/Stratos
  unlock/unbrick target a different U-Boot/fastboot ARM platform and do not apply.
- New: `analysis_scripts/bootloader_root_key.py`,
  `analysis/ROOT_OF_TRUST_AND_BOOTLOADER_KEY.md`,
  `analysis/root-of-trust-key.json`, `tests/test_bootloader_root_key.py`.
- Verification: `python3 -m unittest tests.test_bootloader_root_key -v` **8/8
  pass**; JSON regenerates byte-for-byte from the archive. No device was accessed.
- Next work: identify the exact silicon from A2435 FCC internal photos to learn
  whether the mask ROM's secure-boot policy is documented or derivable.

# 2026-11-22 — A2435 silicon confirmed; fault-injection feasibility documented

- Read the A2435 FCC internal photos (exhibit 8066732, FCC ID 2AC8UA2435;
  public, long-term confidentiality No). Main board with shield removed shows the
  application SoC branded **ZEPP** (faint sub-marking consistent with `mhs0xx`),
  no third-party main SoC; board codename `MH301_MB_PCB_P1`; `2450` RF module;
  separate memory package; `PL362332` 340 mAh battery. Recorded the corroboration
  in `HARDWARE_PROFILE.md` and updated the root-of-trust note. Images kept local
  in `firmware/fcc/` (gitignored); not committed. Commit 20dbb3d.
- Confirmed consequence: the AP is captive Zepp silicon, so its mask-ROM boot
  policy and secure-boot fuse state are undocumented and cannot be read from
  public sources. A custom bootloader therefore depends on a hardware attack.
- Documented fault-injection feasibility in `FAULT_INJECTION_FEASIBILITY.md`:
  the target (glitch the mask-ROM signature check to accept a project-signed
  bootloader), voltage FI vs EMFI, the A2435-specific prerequisite chain (NAND
  chip-off backup and rewrite, shield removal, core-rail/reset/trigger access,
  boot-timed trigger, automated sweep), equipment, and an honest verdict: the
  only lever that could admit a custom bootloader, but expert-level, destructive,
  low-probability on undocumented captive silicon with one unit and no wired port
  — out of scope for the project's goals. Grounded in NCC Group (MediaTek
  bootROM), Synacktiv VFI and FI survey literature.
- No device was opened, probed or written.

## 2026-12-05 — Pixel Watch 3 foundation

- Made the Pixel Watch 3 the active target and paused the Bip 6 work. Recorded
  the four board variants, recovery and OEM unlock, stock restoration
  references, and the difference between a temporary boot and an installation.
  The watch did not enumerate via ADB or Fastboot on this host during the
  session. The hardware, unlock and flash stages are pending.
- Built a 3.3 MiB ARM64 initramfs with the SpellboundOS console as PID 1.
  Booted it under QEMU 11.1.2 with Alpine Linux 6.18.60 for ARM64 virt,
  ran the signed offline demo, and shut down from the guest. Tested the
  relay request/filter/verification path and Roadstr votes with a local
  WebSocket server on Linux and under ARM64 user-mode emulation.
- Inspected the public WOA Luna v0 image with AOSP `unpack_bootimg`. It
  has an Android v4 header, an empty ramdisk and a 4096-byte GKI signature
  field. Verified that the offline packaging target preserves the supplied
  test kernel byte for byte. The wrapper's acceptance by the real
  bootloader remains unknown. [Pixel Watch 3 guide](pixel-watch3/README.md)

## 2026-12-05 — Pixel Watch 3 first-boot preparation

- Mapped Google's four regulatory model codes to board and firmware family.
  The supplied front photo leaves the exact variant open. The read-only ADB
  report also captures the kernel release, build and security patch when the
  device arrives.
- Staged the two factory images and two full OTAs for build
  `CP3A.260905.002`. All four match the published SHA-256 values. Both
  OTA payloads contain the same raw ARM64 4K Linux 6.12.69 kernel
  (`8348ff4d333b`). The stock boot header is v4 with its generic ramdisk
  in `init_boot`, and the two `vendor_kernel_boot` DTBs are byte-identical.
  The vendor ramdisk contains the Qualcomm USB controller module.
- Prepared a temporary-boot build for Android Common 6.12.69 and an MSM
  5.15.164 build with the Monaco USB dependencies built in. The trial init
  writes `SPELLBOUND_PID1_READY` to the console and kernel log, repeats it on
  CDC ACM if the gadget is available, and performs a normal reboot at 45
  seconds. Both builds reached PID 1 and rebooted under QEMU with their own
  built-in initramfs. AOSP `unpack_bootimg` recovered both compiled kernels
  byte for byte from the v4 images. The actual bootloader, device-tree
  handoff and USB enumeration require the watch.
- Staged the public WOA `luna` and `selene` UEFI images as control images for
  the two LTE variants. [First-boot procedure](pixel-watch3/README.md#prima-prova-sul-watch)

## 2026-12-05 — Android companion and Linux BLE service

- Built SpellboundFit 0.2.0 with a Material dashboard, device and sensor
  controls, an adaptive squircle icon and a signed debug APK. Verified in
  the Android emulator that the new pairing persists across a process
  restart, its preference record contains an encrypted envelope, and the
  sensor controls stay disabled while disconnected. Verified that a
  legacy custom key migrates and that forgetting the pairing removes
  the persisted credentials.
- Removed the default pairing secret. Android uses a non-exportable
  Android Keystore wrapping key. The watch service provisions a random
  secret into an AES-GCM archive protected with scrypt and a passphrase.
  The BLE client waits for the watch proof and an encrypted ping/pong
  before sending commands. GATT writes are serialized and the new GATT
  service accepts application records split at the default ATT capacity.
- Built the ARM64 BlueZ service. Tested Java ↔ Go status and control,
  replay rejection, the protected archive, and GATT registration and
  notifications against a private D-Bus instance. The existing Java ↔ C
  interoperability and APK signature checks pass. The physical Bluetooth
  path and the Pixel Watch sensor and GPS drivers remain unverified.
  [Companion guide](android/SpellboundFit/README.md)

## 2026-12-05 — Nostr interactions: multiplexed reader and animated cards

- Added a Nostr notifications reader to the Pixel Watch 3 userspace. The
  `notifications` command watches incoming comments (kind 1 `#p` mentions),
  likes (kind 7 reactions) and zaps (kind 9735 receipts) for one or more
  tracked identities — the focus is Outkast and Mialuna, each given as a
  `Label=npub` pair. All three filters travel over a single `wss`
  subscription multiplexed into one `REQ` instead of a connection per
  author, and remote relays now require TLS 1.2 or later. Zap amounts are
  read from the NIP-57 zap-request `description` tag. Verified with a mock
  relay that the three filters arrive in one subscription, that forged or
  off-target events are dropped, and that a zap's satoshi amount is parsed.
- Gave the watch UI animated reaction cards. Notifications carry a category
  (comment/like/zap) and a satoshi amount over a backward-compatible
  protocol trailer, and the compositor plays a distinct entrance animation
  per category: a bouncing red heart with a pulse ring for likes, a
  flashing lightning bolt with a satoshi counter that climbs to the total
  for zaps, and a growing speech bubble with typing dots for comments.
  Verified in the desktop simulator that each card animates between frames,
  renders its expected colour, and that generic notifications stay static;
  the C host UI suite and the companion wire-format tests still pass.
  Settled cards are captured as `07_nostr_like`, `08_nostr_zap` and
  `09_nostr_comment` under `build/sim-screenshots/`, and `--nostr-dir`
  renders the full frame sequences. [Pixel Watch 3 guide](pixel-watch3/README.md)

## 2026-12-05 — SpellboundFx: lightning zaps, heart likes and Android classification

- Added `fx/`, a dependency-free JavaScript effects engine. A zap is a
  stepped leader tearing down through the black upper screen, a return stroke
  slamming into the lower screen, ground arcs and sparks, and an energy
  wavefront that ignites the received amount one font cell at a time, so the
  number is built from the lightning. Bigger zaps get a branchier bolt, more
  re-strikes and a harder shake. A like is a comet tracing a heart that
  blooms, bursts and beats. Both use the real Outkast (orange) and Mialuna
  (rose, lavender, cream) palettes. `frame(t)` is a pure function of time and
  one software renderer serves Node proofs, the browser and the Android
  WebView, so the tests check what is shown. The 5x7 font is generated from
  `kernel/fb.c` and checked for drift. `make fx-test` and `make fx-demo`.
  [Effects guide](fx/README.md)
- The Android companion now classifies Nostr notifications. Mialuna's
  localized phrases (six languages) and Outkast's "liked / replied to /
  zapped your note for N sats" map to comment, like or zap with the amount
  extracted; private messages, follows and other apps stay generic. The
  phone sends the category and amount in the optional notification trailer
  (the Java and Python encoders are pinned to the same literal frames), and
  a new **Effetti** tab plays the effects in a locked-down WebView (no network
  permission, navigation blocked) and can send the same notification to the
  watch. The APK stages the shared `fx/` scripts at build time, so there is
  one copy of the engine.
- Verified: the Node suite (renderer, PNG, canvas player, font parity, the
  WebView page against the real engine in a fake DOM), the JVM self-test and
  the signed-APK build, including the asset list and the absence of the
  INTERNET permission. That page test caught a real bug, a stale `root`
  reference that would have broken the player in any browser. Not verified:
  the effects in a real WebView on a device (no emulator or phone here), the
  Gradle `stageFxAssets` task (only `build_apk.py` was run), and the C watch
  UI still draws its simpler bolt rather than this engine's output.

## 2026-12-05 — App debug pass

- Notification text is untrusted input, and several paths mishandled it.
  `RoadstrParser` threw on oversized numbers inside the notification listener,
  which would crash the whole app; ETA, roundabout exit and distance now
  saturate at their wire field sizes (an ETA of 70000 min used to wrap to
  4464). "12 min left" is no longer read as a left turn. Zap amounts in msats
  were read as mega-sats ("21000 msats" became the u32 maximum); they are now
  divided by 1000.
- The listener now catches any parsing failure instead of crashing, skips its
  own notifications, group summaries and ongoing ones (media, downloads,
  foreground services) that flooded the watch on every update, keeps incoming
  calls, and drops reply actions that need typed text the watch cannot give.
  Guidance from Google Maps is now cleared from the watch when its
  notification goes away, and a navigation card that fell back to a plain
  notification is dismissed too.
- Rotating the phone recreated the activity and tore down the watch link and
  the notification bridge; the activity now handles rotation and resizing
  itself.
- The effects engine treats infinite amounts as unknown, compacts very large
  ones (4.3B, 1000T), and no longer crashes for client names such as
  `constructor` or `__proto__`.
- Verified with JVM regression checks (each failed before its fix), the fx
  suite, the Android compile with `-Werror`, the Java ↔ C interop and the
  signed APK build. Not verified on a device.

## 2026-12-05 — Pixel Watch 3 OS infrastructure and Day-1 safety pass

- Built out the standalone ARM64 userspace under `pixel-watch3/` from a
  minimal REPL into a modular smartwatch OS runtime running as PID 1 with 10
  supervised services (`ipc-bus`, `power-mgr`, `input-mgr`, `ui-shell`,
  `nostr-sync`, `net-mgr`, `sensor-mgr`, `thermal-mgr`, `watchdog-mgr` and
  `sys-health`):
  - **Bootstrap & supervisor** (`init_sys.go`, `supervisor.go`,
    `build_initramfs.py`): mounts `/proc`, `/sys`, `/dev`, `/dev/pts`, `/run`,
    `/tmp` and optional `pstore`/`configfs`; brings up `lo`, sets hostname
    `spellbound`, reaps zombies on `SIGCHLD`, keeps a bounded ring log with
    `/dev/kmsg` mirroring, and shuts down cleanly with `sync()`. Expanded
    reproducible initramfs layout with `/etc/os-release`, `/etc/hostname` and
    optional `--ca-bundle` support.
  - **Power, thermal, watchdog & clock** (`power.go`, `thermal.go`,
    `watchdog.go`, `clock.go`): sysfs battery/charger telemetry, backlight
    control, TTL wake locks and `active → dim → screen-off → suspended`
    lifecycle; wrist/SoC thermal zone throttling with OLED brightness caps;
    `/dev/watchdog0` keepalive, boot-health counter with safe-mode detection
    and `/sys/fs/pstore` crash archiving; RFC 4330 SNTP client and `/dev/rtc0`
    time restore/sync.
  - **Display, input, haptics, sensors & USB** (`display.go`, `display_drm.go`,
    `ui_shell.go`, `input.go`, `haptics.go`, `sensors.go`, `usb_gadget.go`):
    pure-Go DRM/KMS dumb-buffer backend (`/dev/dri/card0` with `DIRTYFB`) with
    fallback to `/dev/fb0` and a `408×408` memory canvas; 4-screen circular
    OLED UI shell (`home`, `alerts`, `road`, `settings`) with Nostr/call
    overlays and tap/crown/swipe actions; 64-bit `evdev` decoder (touch,
    hi-res crown, buttons); QTI sysfs / `ff-memless` / software haptics scaled
    by zap sats; Linux IIO sensors (steps, heart rate, lux auto-brightness,
    wrist-raise wake); ConfigFS USB gadget bring-up (`acm`, `ecm`, `composite`).
  - **Nostr, NIP-46, companion bridge & networking** (`bus.go`, `storage.go`,
    `watch_bridge.go`, `nip46.go`, `nostr_sync.go`, `outbox.go`,
    `relay_pool.go`, `net.go`): atomic JSON state/config store with RAM
    fallback; non-blocking event bus and NDJSON Unix IPC socket
    (`/run/spellbound/bus.sock`); companion protocol bridge decoding Android
    `PROTO_NOTIFY_POST` (including Nostr category + satoshi trailer),
    `PROTO_NAV_UPDATE`/`CLEAR` and `PROTO_CALL_STATE` while reporting live
    battery/steps/HR telemetry; NIP-46 remote signer client (`bunker://` over
    NIP-44, keeping user `nsec` off the watch), persistent offline action
    outbox with NIP-20 `OK` publishing, multi-relay pool with per-relay
    backoff, and native `wpa_supplicant` unixgram Wi-Fi client.
  - **Host & Day-1 tooling** (`diag.go`, `preflight.py`, `watchctl.py`,
    `qemu_os_smoke.py`, `test_python_tools.py`): read-only hardware and A/B
    partition inventory, Day-1 preflight verifier (host tools, ARM64 ELF
    initramfs, Android v4 boot headers and stock SHA-256 checksums), Unix IPC
    and raw-`termios` USB serial capture client, and full QEMU ARM64 PID 1
    smoke test.
- Debug and Day-1 safety pass: fixed `StateStore` concurrent directory access
  and a mock `wpa_supplicant` test race caught by `go test -race`; sealed
  `runBootTrial` so timed trial boots never fall through into full init; made
  hardware `/dev/watchdog0` arming opt-in (`spellbound.watchdog=1` or
  `boot arm`); defaulted `auto_suspend` to `false` and blocked auto-suspend
  when battery/charger sysfs telemetry is absent so USB bring-up sessions
  cannot sleep unexpectedly. Rebuilt both `trial-boot.img` (6.12.69) and
  `trial-boot-msm.img` (5.15.164) with the hardened initramfs.
- Verified: `go vet` and `go test -race -count=1 ./...` (52 tests passing,
  zero data races, including Java ↔ Go companion interop, BlueZ, NIP-46/NIP-44
  bunker, multi-relay pool, outbox, SNTP UDP, DRM/RTC/FF ABI sizes, IIO
  sensors and thermal/power/watchdog lifecycles); Python tooling suite (3/3
  tests including PTY serial capture); `preflight.py` (`Overall ready: YES`,
  all four `CP3A.260905.002` stock SHA-256s verified); full 10-service ARM64
  QEMU PID 1 smoke test (`qemu_os_smoke.py`); and QEMU `SPELLBOUND_PID1_READY`
  boot verification on both rebuilt `trial-boot.img` (6.12.69) and
  `trial-boot-msm.img` (5.15.164). Not verified: real Pixel Watch 3 hardware
  (fastboot acceptance, physical DRM/fbdev panel, Monaco USB gadget, touch,
  crown, vibrator, Wi-Fi/BLE radios and battery/IIO drivers); public `wss://`
  relays inside the initramfs will also need `--ca-bundle` passed to
  `build_initramfs.py`. [Pixel Watch 3 guide](pixel-watch3/README.md)


## 2026-12-08 — Pixel Watch 3 (`sol`) M0 Audit & M1 First Physical RAM Boot Verified

- **What was implemented & verified:**
  - Branched `pixel-watch3-bringup` cleanly from `main` (`e92943f`) and completed full read-only repository audit, license verification (MIT userspace, permissive Go deps, zero Google Play Services / `INTERNET` permission in `android/SpellboundFit/`), and upstream review (`WOA-Project`, `GlieseOS`, `AsteroidOS`, Google watch images/OTA).
  - Identified the connected physical hardware via read-only ADB & Fastboot: Pixel Watch 3 **45 mm Wi-Fi/Bluetooth** (`sol`, SKU `GGE4J`, family `solios`, HW `MP1.0`, SoC `sw5100`/`monaco`, 456×456 OLED via `/dev/dri/card0`, 1.70 GiB RAM, 21.42 GiB `userdata`), stock firmware `CP2A.260603.001.S1` (Android 17, patch `2026-06-05`, stock kernel `6.6.118-android15-8-ge6d21220be73-ab15042318-4k`, bootloader `seluna-5.28-15165501`, active slot `_b`, `slot-unbootable:a=yes`). Confirmed local SHA-256-verified `solios` `CP3A.260905.002` archives (`2026-08-05`, `seluna-6.08`) are strictly forward-compatible (no downgrade).
  - Completed Gate B (physical Fastboot → Stock Recovery → Wear OS boot loop verified) and owner-approved Gate C (OEM bootloader unlock).
  - Diagnosed why the prebuilt `5.15.164` MSM RAM candidate failed to enumerate USB (missing `QCOM_APCS_IPC`/`RPMSG_QCOM_SMD`/`QCOM_SPMI_ADC5_GEN3`/`QTI_QBG` built-in + `solios` DTBO `fragment@17` `google,extcon-usb-shim` blocking `dwc3-msm` under `fw_devlink.strict=1`, and 5.15 early panic against stock 6.6.118 DTB).
  - Built hybrid RAM trial image `build/pixel-watch3/trial-boot-6.6.img` from official AOSP `android15-6.6` commit `e6d21220be73` (`CONFIG_INITRAMFS_FORCE=n`, `rdinit=/spellbound_init`, `CONFIG_RD_LZ4=y`, `CONFIG_MODULE_FORCE_LOAD=y`, built-in GPL-2.0 pass-through `extcon-google-shim.c`, `USB_G_SERIAL=y`, `USB_CONFIGFS_ACM=y`) plus selective topological `finit_module` loader in `pixel-watch3/first_boot.go` (skipping `google-extcon-shim.ko`).
- **Files added/changed:** `docs/{REPOSITORY_AUDIT,ARCHITECTURE,HARDWARE_SUPPORT_MATRIX,TECHNICAL_DEBT,IMPLEMENTATION_ROADMAP,RECOVERY_PLAYBOOK,BOOT_CHAIN,PARTITION_MAP,DEVICE_PROFILE,FLASH_RISK_REGISTER}.md`, `pixel-watch3/{first_boot.go,first_boot_syscall_arm64.go,first_boot_syscall_other.go,first_boot_test.go,build_initramfs.py,first-boot.config,build-first-boot.sh,first-boot-6.6.config,build-first-boot-6.6.sh}`, `pixel-watch3/patches/msm-5.15-google-extcon-shim.patch`, `Makefile`, `PROGRESS.md`.
- **Exact test commands & results:**
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -race -mod=readonly ./... && mise x go@1.27.4 -- go vet -mod=readonly ./...` → **PASS** (0 races)
  - `python3 -m unittest pixel-watch3/test_python_tools.py -v` → **3/3 PASS**
  - `python3 -m unittest discover -s tests` → **2,462/2,462 PASS**
  - `make fx-test` → **36/36 PASS** (`font5x7.js` parity verified)
  - `make test-host` → **14/14 PASS** (ASan + UBSan)
  - `python3 pixel-watch3/preflight.py` → **`Overall ready: YES`**
  - QEMU ARM64: full 10-service `qemu_os_smoke.py` **PASS**, 6.12.69 45s smoke **PASS**, 5.15.164 45s smoke **PASS**, 6.6.118 hybrid-ramdisk (`-initrd` + `init=/init` + `rdinit=/spellbound_init`) 45s smoke **PASS**.
- **Physical hardware evidence (Gate D, RAM-only, zero persistent partition writes):**
  - Image: `build/pixel-watch3/trial-boot-6.6.img`, SHA-256 `cb8f2ff19b074e7262a2ce8b90ea0d0f1da59f479b448a5abb3dd945fffe7bd2`.
  - Fastboot: `Sending 'boot.img' (34020 KB) OKAY [0.897s]`, `Booting OKAY [12.103s]`.
  - Host USB enumeration (~2.2s after handoff): `ID 0525:a4a7 Netchip Technology, Inc. Linux-USB Serial Gadget (CDC ACM mode)` → `/dev/ttyACM0`.
  - Live serial output (44 consecutive 1-second heartbeats):
    `SPELLBOUND_PID1_READY kernel=6.6.118-android15-8-ge6d21220be73-ab15042318-4k dt="Google Sol DVT 1.0" mods=45/0 udc=4e00000.dwc3`
  - Clean 45-second timed reboot and verified return to stock Wear OS at normal temperature.
- **Known limitations & next steps (M2 — Stages H1–H3):**
  - Persistent flashing remains strictly unauthorized (`PERSISTENT_FLASH_AUTHORIZED: NO`).
  - Next: fix PID 1 early mount-ordering bug (`pixel-watch3/main.go:228`), add an interactive RAM-only diagnostic shell over `/dev/ttyGS0` (`watchctl.py capture`), validate real battery/charger/thermal/RTC/eMMC read-only telemetry (Stages H1–H2), and bring up the 456×456 OLED (`msm_drm.ko` + `display_drm.go`), Novatek touch (`touch_nt383x0.ko`), and crown (`petc_pixart_pat9xxx`) in RAM (Stage H3).


## 2026-12-08 — Pixel Watch 3 (`sol`) M2 Hardware Bring-Up Verified (Stages H1–H3)

- **What was implemented & verified:**
  - Fixed PID 1 early mount ordering in `pixel-watch3/main.go` (`bootstrapPID1` now runs before `newOSRuntimeWithLogs`), armed `spellbound.safety_reboot=N` prior to dynamic module loading, moved `haptics-router` to a bounded async channel, and disabled automatic `clock-net-sync` SNTP / `outbox.Flush` unless `SPELLBOUND_DEVNET=1`.
  - Added interactive USB CDC-ACM diagnostic console (`serveUSBSerialConsole` on `/dev/ttyGS0` with panic recovery), `finit_module` parameter support (`loadVendorTargetsWithParams`), `diag cmdline`, `diag pstore`, `diag sysfs`, `diag insmod`, `diag load-stage`, `diag dmesg`, and read-only `/sys/block/mmcblk*/mmcblk*p*/uevent` (`PARTNAME=`) partition discovery in `pixel-watch3/{first_boot.go,diag.go}`.
  - Hardened DRM/KMS display stack in `pixel-watch3/{display_drm.go,display.go,power.go}`: added `runtime.KeepAlive` around ioctl pointer slices, DSI/preferred-mode selection, read-only `display probe`, runtime `display reinit` with dynamic backlight discovery (`BacklightController.Rediscover`), naturally aligned 32-bit framebuffer stores (`writeAligned32`) for ARM64 write-combined DRM dumb buffers, valid `drmClipRect` for `DRM_IOCTL_MODE_DIRTYFB`, missing `'J'`/`'Q'` glyphs, deterministic event bus hook ordering (`bus.go`), and `evdevFFBackend.Vibrate` duration sleep (`haptics.go`).
  - Added optional 5th `[CMDLINE]` argument to `pixel-watch3/build-first-boot-6.6.sh` and built `build/pixel-watch3/m2-boot-6.6.img` (SHA-256 `79b488f6d043db0c7522c5359bba63ce574da7226a9a3b3a5d879df616d5167f`, cmdline `rdinit=/spellbound_init spellbound.m2=h1 spellbound.safety_reboot=300 msm_drm.dsi_display0=qcom,mdss_dsi_wj014sgm_amoled_14_cmd:`).
- **Exact test commands & results:**
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -race -mod=readonly ./... && mise x go@1.27.4 -- go vet -mod=readonly ./...` → **PASS** (0 races)
  - `python3 -m unittest pixel-watch3/test_python_tools.py -v` → **3/3 PASS**
  - QEMU ARM64 PTY interactive smoke (`diag cmdline`, `diag pstore`, `diag sysfs`, `display probe`, `display reinit`, `display test-card`, `sys status`, `poweroff`) → **PASS**
- **Physical hardware evidence (Gate D, RAM-only, zero persistent writes):**
  - Full SpellboundOS PID 1 booted on physical `Google Sol DVT 1.0` (`6.6.118-android15-8-ge6d21220be73-ab15042318-4k`): **10/10 services running** (`restarts=0`, RAM `109.1 / 1729.3 MiB`).
  - **Stage H1 (Thermal & pstore):** `xo-therm 28.9°C`, `audio-therm 27.5°C`, `sdm-skin-therm 27.5°C` (`nominal`); `/sys/fs/pstore/console-ramoops-0` readable.
  - **Stage H2 (RTC, Read-Only eMMC, Battery):** `rtc-pm8xxx.ko` → `/dev/rtc0` active; `cqhci.ko + sdhci-msm.ko` → all **20** eMMC boot/system/userdata partitions discovered read-only via sysfs (`boot_a/b`, `init_boot_a/b`, `vendor_*`, `dtbo_*`, `vbmeta*`, `modem_a/b`, `super`, `userdata`); `sw5100_bms.ko + google-bms.ko + google-battery.ko` → live battery telemetry **`Battery (battery): 98% 4453mV 26-27°C`**.
  - **Stage H3 (456×456 OLED DRM/KMS, Backlight, Touch, Buttons):**
    - `msm_drm.ko` with `dsi_display0=qcom,mdss_dsi_wj014sgm_amoled_14_cmd:` → `/dev/dri/card0` `conn[32]` DSI-1 `456x456@60Hz` (`456x456x60cmd`, `stride=1920`, `panel0-backlight` discovered & set to `60%`/`70%`).
    - Owner visually confirmed live circular OLED SpellboundOS watchface & screens rendering cleanly on real hardware (`frames=25+`, zero crash/reset).
    - `pm8941-pwrkey.ko + qcom-pon.ko + wear_touch_interface.ko + touch_nt383x0.ko` → `/dev/input/event0 (qpnp_pon)`, `/dev/input/event1 (gpio-keys)`, `/dev/input/event2 (NVTCapacitiveTouchScreen, IRQ 133)` active and monitored by `input-mgr`.
- **Known limitations & next steps (M3 — Privacy & Network Isolation + Offline Core):**
  - Rotary crown (`petc_pixart_pat9xxx`) and haptics IC (`cs40l26`) modules live in `/vendor/lib/modules` (not `vendor_kernel_boot`) and will be probed once read-only vendor module staging is tested; persistent flashing remains strictly unauthorized (`PERSISTENT_FLASH_AUTHORIZED: NO`).
  - Next (M3): enforce strict `devnet` build-tag isolation for all watch-originated networking so default production builds have zero Internet/Wi-Fi/SNTP/relay code active, fix protocol feature bit 2 collision (`Protocol.java` vs `sensors.go`), route `TIME_SYNC` through `ClockManager`, fix `Outbox.Flush()` race, and harden offline clock/storage.


## 2026-12-08 — Milestone M3: Privacy Network Isolation, Offline Alarms/Timer/Stopwatch & Core Fixes

- **What was implemented & verified:**
  - **Hard Production Privacy Isolation (`privacy_policy.go`, `privacy_profile_prod.go`, `privacy_profile_devnet.go`):** Default builds compile under `production-offline` (`!devnet`), enforcing default-deny `PrivacyPolicy` across `ClockManager.SyncSNTP`, `NostrSyncService.SyncOnce`, `ActionOutbox.Flush`, `net wifi scan|connect`, and CLI `feed`/`road`/`notifications` (`ErrProductionOfflineMode`) with blocked-attempt telemetry via `privacy status`. Direct diagnostic networking requires building with `-tags devnet` AND setting `SPELLBOUND_DEVNET=1`.
  - **Standalone Offline Timekeeping (`alarms.go`, `clock.go`, `haptics.go`, `main.go`):** Added supervised `alarm-mgr` service (11th core service) with atomically persisted daily alarms (`alarms.json`), standalone countdown timer, and stopwatch with laps (`alarm`, `timer`, `stopwatch` CLI) firing `clock:alarm`/`clock:timer` events to wake the display and play haptics with the phone completely off.
  - **Core Reliability & Interop Fixes:**
    - Resolved protocol feature bit 2 collision: aligned `sensorFeatureGNSS = 1<<2` with `Protocol.FEATURE_GNSS = 4` and moved `sensorFeatureAutoBright = 1<<3` (`Protocol.FEATURE_AUTO_BRIGHTNESS = 8`, `featureMask = 0x0F`).
    - Routed companion `TIME_SYNC` (`uint64 unixSec` + `int16 tzOffsetMin`) in `watch_device.go`/`watch_bridge.go` through `ClockManager.ApplyCompanionTime` (updating system clock, `/dev/rtc0`, and local timezone offset).
    - Fixed `ActionOutbox.Flush()` lost-update & double-send concurrency race (`ErrOutboxFlushInProgress` guard + ID-based merge preserving concurrently enqueued entries).
    - Fixed `Makefile` `pixel-watch3-first-boot-smoke` non-TTY hang (`-monitor none < /dev/null`).
- **Exact test commands & results:**
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -race -mod=readonly ./... && go vet -mod=readonly ./...` (`production-offline`) → **PASS** (0 races)
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -tags devnet -mod=readonly ./... && go vet -tags devnet -mod=readonly ./...` (`devnet`) → **PASS**
  - `python3 -m unittest tests/test_android_companion.py tests/test_companion_proto.py tests/test_companion_secure.py tests/test_notification_protocol.py -v` → **16/16 PASS** (incl. signed Android APK build & Java↔C encrypted interop)
  - QEMU ARM64 M3 interactive PTY smoke (`alarm-mgr`, `privacy status`, `clock sync` blocked, `alarm`/`timer`/`stopwatch`) → **PASS**
- **Next steps (M4 — Companion Protocol v2, Foreground BLE Service & Universal Notifications):**
  - Upgrade encrypted companion link to protocol `v2` (ephemeral X25519 forward secrecy, fragmentation/resume), move Android `BleWatchClient` into a resilient foreground `Service`, implement universal per-app notification filtering & action forwarding, and investigate BlueZ/HCI BLE bring-up on Pixel Watch 3 (`Stage H4`).


## 2026-12-08 — Milestone M4 (Part 1): Protocol v2 X25519 + Chunks, Android Foreground BLE Service & Per-App Notifications Installed on Pixel 10

- **What was implemented & verified:**
  - **Protocol v2 Ephemeral X25519 Forward Secrecy (`X25519.java`, `SecureLink.java`, `watch_link.go`):** Implemented pure-Java RFC 7748 X25519 matching Go `crypto/ecdh.X25519()` byte-for-byte (`wireHelloV2 = 0x11`, `wireProofV2 = 0x12`), combining static 32-byte PSK authentication with ephemeral X25519 DH + transcript-bound HKDF-SHA256 & HMAC proof (rejecting low-order all-zero shared secrets). Legacy `v1` preserved for RV32 UART compatibility.
  - **Resumable Chunked Transfer Framing (`Protocol.java`, `watch_chunks.go`, `watch_device.go`, `watch_bridge.go`):** Added `MSG_CHUNK (0x70)` / `MSG_CHUNK_ACK (0x71)` supporting up to 256 KiB transfers with whole-payload CRC32 verification and idempotent chunk resume (`companion:chunk_transfer_complete` bus event).
  - **Android Companion Upgrades (`CompanionForegroundService.java`, `NotificationFilterStore.java`, `BleWatchClient.java`, `WatchNotificationListener.java`, `MainActivity.java`, `AndroidManifest.xml`, `PairingStore.java`):**
    - Moved `BleWatchClient` into resilient `CompanionForegroundService` (`foregroundServiceType="connectedDevice"`, zero `INTERNET` permission, exponential backoff auto-reconnect, automatic `TIME_SYNC` + `DEVICE_QUERY` on `READY`).
    - Added universal per-app notification filtering (`NotificationFilterStore`) with Settings UI toggles for recently seen apps + one-tap test notification button + `FEATURE_AUTO_BRIGHTNESS` sensor switch.
  - **Watch Diagnostics (`pairing_vault.go`, `diag.go`):** Added `companion status` and read-only `diag bt-probe` (`/sys/class/bluetooth`, `/sys/class/rfkill`, `/dev/ttyHS*`, `/sys/bus/serial/devices`) for Stage H4 Broadcom `btbcm` (`goog,nitrous` / QUPv3 SE5 UART) bring-up.
- **Exact test commands & results:**
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -race -mod=readonly ./... && go vet -mod=readonly ./...` (incl. live Java↔Go `TestAndroidWatchProtocolV2X25519AndChunks` & `TestAndroidWatchControl`) → **PASS** (0 races)
  - `python3 -m unittest tests/test_android_companion.py -v` (RFC 7748 X25519 test vector, Java↔C encrypted interop, `javac -Xlint:all -Werror`, signed APK build) → **3/3 PASS**
  - Installed & launched signed `SpellboundFit-debug.apk` (`dev.spellboundfit`, zero `INTERNET` permission) directly on connected Pixel 10 (`frankel`) via `adb install -r` → **Success**.
- **Next step (M4 Part 2 — Stage H4 Watch BLE Radio Bring-Up):**
  - Enable Linux Bluetooth/HCI UART + Broadcom `btbcm` (`goog,nitrous` / `rfkill` / `msm_geni_serial` / stock Broadcom `.hcd` firmware from read-only `/vendor/firmware`) in the Pixel Watch 3 6.6.118 RAM image and implement a zero-bloat native Linux HCI/ATT GATT peripheral (or BlueZ) so the Pixel Watch 3 advertises `8d53a401-52c0-4b71-9e2f-aee7cfde4800` and completes a **live physical BLE v2 X25519 connection** with `SpellboundFit` on the Pixel 10!

## 2026-12-08 — SpellboundFit 0.3.0

- Reworked the Android app around Watch, Studio, Nostr and Settings. The
  graphite, orange and warm light palette follows OUTKAST. The app has a
  new adaptive squircle launcher mark and a monochrome Android icon.
- Added phone-side Nostr identity through Amber (NIP-55), bunker
  (NIP-46/NIP-44), local nsec and read-only npub. The app verifies the
  signed content of its local signing challenge. Android Keystore encrypts
  the imported private key and bunker client session.
- Added a no-code Studio with six presets, draggable widgets and shapes,
  layer controls, color and graphical effects, undo/redo, a local library,
  and Android document-provider import/export. The Linux Home renderer
  validates the bounded JSON package, confirms authenticated BLE v2
  installation after atomic storage, and supports restoring the built-in
  face from the watch settings. See [the format](docs/SPELLFACE.md).
- Verified `make android-apk`, Gradle `:app:assembleDebug` offline,
  `python3 -m unittest tests.test_android_companion -v`,
  `make fx-test` (36 tests), `go test -race -mod=readonly ./...` and
  `go vet -mod=readonly ./...` in `pixel-watch3`, and the host and Linux
  ARM64 watch userspace builds. The test relay exercised the Bunker
  handshake and signing over TLS with real NIP-44 ciphertext and verified
  NIP-01 events. The encrypted Java↔Go test installed a real face.
- On an AOSP Android 16 emulator, exercised light/dark mode, Studio
  templates, dragging, undo/redo, draft recovery and document-provider
  export/import. Verified npub and nsec login, nsec signing after an app
  restart, and login plus approved NIP-55 signing with the official Amber
  Offline 6.6.9 build and a disposable test identity.
- No physical watch boot or BLE radio session was used for this milestone.

## 2026-12-08 — Milestone M4 (Part 2): Stage H3b/H4 LIVE Over-the-Air Encrypted BLE v2 X25519, Crown & CS40L26 Haptics on Physical Pixel Watch 3

- **What was implemented & verified LIVE on physical `Google Sol DVT 1.0` (`sol`, RAM-only `fastboot boot`, zero persistent flash writes):**
  - **Read-only Android `super` (`liblp` v10) + multi-extent `dm-linear` (`DM_READONLY_FLAG`) mount (`pixel-watch3/super_ro.go`, `diag mount-vendor-ro`, `diag insmod-vendor`):** Mounted `vendor_dlkm_b` (`/dev/dm-0`, 4 extents, 251 kernel modules) at `/vendor_dlkm` RO and `vendor_b` (`/dev/dm-1`, 6 extents, including `/vendor/firmware/BCM4381A1_SIP.hcd` & `cs40l26_7.2.93.wmfw`) at `/vendor` RO.
  - **Rotary Crown & Cirrus Logic Haptics (`pixel-watch3/haptics.go`):** Loaded `pat9xxx.ko` (`/dev/input/event3` `pixart_pat9xxx`) and `cs40l26-i2c.ko` (`/dev/input/event4` `cs40l26_input`, `evdev-ff:event4`). Added `FF_GAIN` + `FF_PERIODIC`/`FF_SINE` fallback in `evdevFFBackend.Vibrate` matching CS40L26's `capabilities/ff = 124020000 0` and verified live `tick` and `zap` tactile playback.
  - **Broadcom BCM4381A1 UART H4 Firmware Loader (`pixel-watch3/ble_bcm_uart.go`):** Powered `rfkill0` (`nitrous_bluetooth`), switched BCM4381A1 + Qualcomm `msm_geni_serial` `/dev/ttyHS0` to 3 Mbps, streamed all 1,987 records of `BCM4381A1_SIP.hcd` (`322,063` bytes, `Launch_RAM 0xFC4E`), cleanly reset GENI SE5 across close/reopen with `power/control=auto`, confirmed post-firmware `HCI_Reset` at 115200 bps (`rts=true`), set `BD_ADDR`, and locked `/sys/class/tty/ttyHS0/device/power/control` to `on` (`runtime_status=active`) so Qualcomm runtime PM never autosuspends and drops incoming BLE HCI/ATT frames.
  - **Zero-Bloat Pure-Go BLE GATT Peripheral (`pixel-watch3/ble_gatt_hci.go`, `ble_gatt_hci_test.go`):** Implemented HCI H4 + L2CAP + ATT/GATT directly in static Go (zero BlueZ, zero D-Bus, zero glibc), including `HCI_LE_Read_Buffer_Size` dynamic ACL fragmentation (`pktLen=251`), `HCI_Write_LE_Host_Support`, `LE Enhanced Connection Complete` (`0x0A`/`0x1D`), and immediate `HCI_LE_Remote_Connection_Parameter_Request_Reply` (`0x2020`) to prevent 40s `HCI_ERR_LMP_RESPONSE_TIMEOUT (0x22)`.
  - **Live Physical RF BLE v2 X25519 Session (Pixel 10 `SpellboundFit` ↔ Pixel Watch 3 `SpellboundOS`):**
    - `BLE advertising active (name="SB Watch" service=8d53a401-52c0-4b71-9e2f-aee7cfde4800)`
    - `BLE peer connected (sub=0x0a handle=0x0040)`
    - `ATT MTU exchanged: client=517 server=247 eff=247`
    - `ATT CCCD notifications=true`
    - **`BLE companion session AUTHENTICATED (protocol v2 X25519)`**
    - **`clock: synced from companion` → `Clock: 2026-12-08T21:31:09Z synced=true source=companion`**
- **Exact test commands & results:**
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -race ./...` → **PASS** (0 races, incl. `TestHCIGATTServerEndToEndV2X25519` & `TestHaptics*`)
  - `mise x go@1.27.4 -- python3 -m unittest tests/test_android_companion.py` → **3/3 PASS** (signed APK + native Nostr JNI + Java↔Go encrypted v2 X25519 + `.spellface` install)
  - Live physical hardware RAM-boot sessions (`m4-ble-session10.log`, `m4-ble-session11.log`) → **PASS** (11/11 services, `restarts=0`, live OLED + crown + CS40L26 haptics + encrypted BLE v2 X25519 + clock sync).

## 2026-12-09 — Milestone M5: Universal Nostr Client Registry, NIP-57 BOLT11 Verification & Native Go ARM64 SpellboundFx

- **What was implemented:**
  - **Bug Fixes (`bc1824e`):** Fixed local timezone display on watch Home / `.spellface` / status card (`ClockManager.LocalTime`, `clock:synced` bus event + immediate UI redraw) and disabled automatic `HapticTick` vibration on rotary crown input events.
  - **Client-Agnostic Nostr Adapter Registry & Cross-Client Deduplication (`NostrEventModel.java`, `NostrClientRegistry.java`, `NostrNotificationClassifier.java`, `WatchNotificationListener.java`, `docs/NOSTR_INTEGRATION.md`):**
    - Added pluggable Level 1/2/3 adapter registry supporting **OUTKAST**, **Mialuna**, **Amethyst**, **Primal**, **Firewisp / T-BONE**, and generic Nostr clients (`Pokey`, `Damus`/`Notedeck` bridges, `Nostur`, `Coracle`), plus structured Level 3 cooperating-client reports (`fromClientReport`).
    - Added normalized event schema with integer millisatoshis (`amountMsat`) and explicit verification discipline (`VERIFIED_PROTOCOL_EVENT`, `TRUSTED_CLIENT_REPORT`, `PARSED_NOTIFICATION`, `UNKNOWN`) — parsed notification text is never labeled as a cryptographically verified payment.
    - Added 120s sliding-window cross-client deduplication on both Android (`NostrEventModel.Deduplicator`) and watch (`alertDeduplicator` in `pixel-watch3/watch_bridge.go`) so identical zaps/likes/replies arriving from OUTKAST, Amethyst, and Primal emit one normalized event and one animation.
  - **NIP-57 BOLT11 Zap Verification (`pixel-watch3/notifications.go`, `notifications_test.go`, Technical Debt #6 fixed):**
    - Implemented pure-Go BOLT #11 amount decoder (`parseBolt11AmountMsat`) and `verifyZapReceipt` validating NIP-01 ID/Schnorr signature, BOLT11 vs embedded kind `9734` `description` amount and recipient `p` tag match, and optional expected LNURL zapper pubkey. Mismatched or invoice-less receipts are rejected as `unverified`.
  - **Native Go ARM64 Procedural SpellboundFx (`pixel-watch3/spellbound_fx.go`, `spellbound_fx_test.go`, `ui_shell.go`, `storage.go`, `main.go`):**
    - Built pure-Go procedural renderer (zero JS runtime, zero WebView, zero video/GIF assets) with reusable preallocated HDR accumulation buffer (`fxSurface`), LUT-accelerated Gaussian bloom & tone mapping, circular OLED clipping (`408×408` & `456×456`), and deterministic `mulberry32` PRNG matching `fx/spellbound-fx.js`.
    - Implemented all four Nostr effects (`zap` with stepped leader, return stroke, ground arcs, sparks & progressive electricity-written sats digits; `like` energy-traced heart; `comment` speech bubble outline; `mention` rim pulse), per-client palettes, adaptive 60 FPS `WatchUIShell` scheduling (`fxWakeCh`, reverting to 1s idle with zero screen-off rendering), low-battery particle reduction, `fx status|play` CLI, and persistent accessibility/privacy settings (`fx_disabled`, `fx_reduced_motion`, `fx_no_flash`, `fx_disable_sats_scaling`, `fx_hide_zap_amount`).
- **Exact test commands & results:**
  - `make fx-test` → **36/36 PASS** (JS reference SpellboundFx & font parity)
  - `cd pixel-watch3 && mise x go@1.27.4 -- go test -race -count=1 -mod=readonly ./... && mise x go@1.27.4 -- go vet -mod=readonly ./...` → **PASS** (0 races, incl. `TestNIP57Bolt11AndZapVerification`, `TestNativeSpellboundFx*`, `TestWatchCrossClientZapDeduplicationAndUIShellFxLifecycle`, `TestAndroidWatchControl`, `TestAndroidWatchProtocolV2X25519AndChunks`)
  - `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 mise x go@1.27.4 -- go build -mod=readonly -trimpath -ldflags="-s -w" -o ../build/pixel-watch3/spellbound-arm64 .` → **PASS** (`11 MiB` static ARM64 binary)
  - `mise x go@1.27.4 -- python3 -m unittest tests/test_android_companion.py -v` → **3/3 PASS** (`javac -Xlint:all -Werror`, JVM self-test with M5 Nostr adapters/dedup, Java↔C encrypted interop, offline signed APK build with 4-ABI JNI Nostr libs, WebView fx page test).
- **Known limitations:** Live 60 FPS OLED frame timing on physical Pixel Watch 3 hardware has not yet been profiled in this milestone (ready for RAM-boot verification).

## 2026-12-09 — Milestones M6–M10: Watch Face AOD/Burn-In, Media Mode A/B, Offline Health & Workouts, RUNSTR Local Bridge & Roadstr Lite Offline Routing

- **M6 — Watch Faces Safe AOD, Burn-In Mitigation & Rollback (`01e4755`):**
  - Added low-OPR (<15% lit) Always-On Display rendering (`renderWatchFaceAOD`, `renderHomeScreenAOD`), minute-by-minute ±3px OLED burn-in pixel shift (`aodBurnInShift`), staged dry-run render validation before activation, panic-safe fallback (`renderWatchFaceSafe`), `previous.spellface` rollback (`rollbackWatchFace`), and `face status|reset|rollback` CLI in `pixel-watch3/watch_face.go`, `ui_shell.go`, `watch_face_test.go`.
- **M7 — Music, Podcasts & Audiobooks (`84d9796`):**
  - **Mode A (Smartphone Controller):** Extended wire protocol (`MSG_MEDIA_STATE 0x52`, `MSG_MEDIA_CMD 0x53`) across `Protocol.java`, `BleWatchClient.java`, `CompanionForegroundService.java`, `watch_device.go`, and `watch_bridge.go`; implemented `MediaSessionSelector.java` & `MediaSessionBridge.java` with AUXIO (`org.oxycblt.auxio`) preferred default for idle music without interrupting active Fountain/AntennaPod/Clio podcast or audiobook sessions and strict capability enforcement.
  - **Mode B (Native Offline Player):** Added `pixel-watch3/media.go` & `media_test.go` with pure-Go WAV/FLAC/ID3v2/Ogg-Opus metadata parsers, offline music/podcast/audiobook library, atomic resume positions, bookmarks, playback speed (`0.5x–3.0x`), sleep timer, SHA-256 verified transfer staging, storage quota enforcement, honest `/dev/snd` ALSA probe, and `media` CLI.
- **M8 — Offline Health & Crash-Safe Native Workouts (`2322431`):**
  - Added `pixel-watch3/workouts.go` & `workouts_test.go` with 9 workout profiles, monotonic elapsed/moving duration, atomic `active_workout.json` crash-recovery checkpointing, automatic 1 km splits, stable RFC 4122 UUIDv4, GPX 1.1 / TCX / CSV / versioned JSON exporters, real-only `HealthSample` store (resting HR, 5 HR zones, daily/weekly/monthly aggregation, `delete-all`), and `workout`/`health` CLI.
- **M9 — RUNSTR Local-First Integration (`c6462af`):**
  - Added `pixel-watch3/runstr.go`, `runstr_test.go`, `RunstrImportBridge.java`, and `docs/RUNSTR_INTEGRATION.md`: versioned `spellbound.runstr.workout.v1` checksummed bundle with GPX and local-only consent defaults (`publish_to_nostr: false`, `upload_gps_route: false`, `join_competition: false`), UUID deduplication ledger (`ImportLedger`), unsigned local NIP-101e (`kind 1301`) draft generator, and full de-Googled Android support with zero watch network calls.
- **M10 — Roadstr Lite Offline Navigation:**
  - Added distinct turn-by-turn haptics (`nav-left`, `nav-right`, `nav-arrive`, `nav-off-route`) in `pixel-watch3/haptics.go` and standalone native ARM64 offline routing engine in `pixel-watch3/roadstr_lite.go`, `roadstr_lite_test.go`, and `docs/ROADSTR_LITE.md`: verified `.sbmap` region packages (bbox/license/attribution/SHA-256/quota), A* router (`walking`/`cycling`/`hiking`), bearing-based maneuvers, local POI search, automatic offline rerouting (>35 m), explicit `gnss`/`unavailable` location source reporting, 2D circular OLED vector map renderer, and `nav` CLI.
- **Known hardware stages remaining:** Physical Pixel Watch 3 ADSP/MCU fitness sensor hub (Stage H5), physical GNSS & ALSA speaker/BT audio bring-up (Stage H6), and live OLED RAM-boot profiling of M5–M10 features.

## 2026-12-09 — Milestone M12 Commit, Live M5–M12 Physical Verification & Stage H5/H6 Hardware Bring-Up Progress

- **Commits landed (all code verified with `go test -race`, `go vet`, `make fx-test`, Android companion suite):**
  - `cc234f3` — **M12:** 6 power profiles (`ultra-low-power`..`development`), `StorageQuotaManager` (8 categories + reserved free space), Go fuzz targets & rendering/routing benchmarks, 18-class `docs/THREAT_MODEL.md`, and CycloneDX 1.5 `docs/SBOM.json`.
  - `4191803` — **Stage H5/H6 Bring-Up Stack:**
    - `pixel-watch3/hw_h5_h6.go` & `hw_h5_h6_test.go`: strictly read-only `modem_b` (`vfat`) mount at `/vendor/firmware_mnt`, strictly read-only loopback mount of `/vendor/apex/com.google.pixelwatchambient.apex` (`apex_payload.img`, 32.9 MiB uncompressed) at `/run/spellbound/ambient-apex`, RAM `/lib/firmware` symlink aggregator for `firmware_class`, `remoteproc0` (ADSP) & `remoteproc1` (MSS) boot helpers, pure-Go `AF_QIPCRTR` (`42`) QRTR service discovery & `QMI_LOC (16)` GNSS session client wired into `RoadstrLiteEngine.UpdateGNSSFix`, and `diag h5-sensors [--stream] | h6-audio | h6-gnss [sec] | qrtr | modstrings` CLI commands.
    - `pixel-watch3/qmi_ssc.go` & `qmi_ssc_pd_test.go`: pure-Go Qualcomm `QMI_SNS_CLIENT_SVC (400)` protobuf client (`sns_client_api_v01` / `sns_suid_req` / `sns_std_sensor_config` / `sns_std_sensor_event`) wired into `SensorManager.IngestSSCSample`.
    - `pixel-watch3/pd_mapper.go`: pure-Go Qualcomm `pd-mapper` (`QMI_SERVREG_LOC`, `svc=66 inst=1`) serving `/vendor/firmware/*.jsn` (`adspr.jsn`, `adsps.jsn`, `adspua.jsn`, `modemr.jsn`) over `AF_QIPCRTR` with symlink deduplication.
    - `pixel-watch3/media.go` (`RefreshAudioBackend`), `pixel-watch3/diag.go` (expanded read-only `diag sysfs` paths & runtime dispatch), `pixel-watch3/sensors.go` (`IngestSSCSample`).

- **Live physical hardware verification on Pixel Watch 3 (`sol`, `<watch-serial>`) + Pixel 10 (`frankel`, `<phone-serial>`) — RAM-only, ZERO persistent writes (`persistent_flash_authorized=false`):**
  - **M5–M12 Live Session (`build/pixel-watch3/local-diagnostics/m12-live-session1.log`):**
    - Updated `SpellboundFit` (`0.3.0`, signed with `~/.config/.android/debug.keystore`) installed in-place on Pixel 10 (`build/android/SpellboundFit-pixel10.apk`), preserving all permissions and pairing key.
    - Booted `build/pixel-watch3/m12-live-boot-6.6.img` (SHA-256 `d25f48abf4271ed63d8615e70a03d8197d051d80baa554075de028f79c709a18`): **11/11 services running** (`restarts=0`, RAM `142.5 / 1744.3 MiB`), `Privacy: profile=production-offline direct_net=false blocked=0`, radios disabled `[wifi cellular nfc uwb]`, `Battery: 89% 4401mV 25°C`, thermal `25.8–27.8°C` (`nominal`).
    - **Live Pixel 10 ↔ Pixel Watch 3 BLE v2 X25519 link:** Auto-connected (`SB Watch`, `02:53:42:57:03:01`), live battery `89%` displayed in `SpellboundFit`, real Android notification received (`last_wake=notification:generic`), and **local timezone fix verified live**: `Clock: 2026-12-09T12:45:38Z local=13:45:38 tz_min=60 synced=true source=companion offset=28ms`.
    - **Live native Go SpellboundFx on 456×456 OLED:** `fx play zap Outkast 21000` (`frames 2 → 26`, +24 live procedural frames, ~7 FPS full-res software HDR+bloom on Cortex-A53) and `fx play like Mialuna` (`frames 26 → 37`, +11 frames), zero crashes.
    - Verified live status of `face` (AOD + burn-in shift), `media`, `workout`, `nav`, `update` (`persistent_flash_authorized=false`), and `storage` (8 quota categories).
  - **Stage H5/H6 Hardware Sessions (`h5h6-session1.log` + v2/v3 runs):**
    - **RO firmware & remoteproc:** `modem_b` (`/dev/mmcblk0p44`, `vfat`) mounted RO at `/vendor/firmware_mnt`; `/lib/firmware` populated with 129 symlinks; **`remoteproc0` (`ab00000.remoteproc-adsp`)** and **`remoteproc1` (`6080000.remoteproc-mss`)** both booted to `state=running` in RAM.
    - **Live `AF_QIPCRTR` + `pd-mapper` + `QMI_SNS_CLIENT_SVC (400)`:**
      - `pd-mapper` registered live on QRTR (`svc=66 inst=1 node=1 port=16386 SERVREG_LOC(PDR)`), resolving `adspr.jsn`, `adsps.jsn`, `adspua.jsn` (`msm/adsp/audio_pd`), `modemr.jsn`.
      - Pure-Go `QMI_SNS_CLIENT_SVC (svc=400 node=5 port=18)` communicated live with ADSP and discovered **5 real WAC sensor SUIDs**: `wac.accel`, `wac.gyro`, `wac.mag`, `wac.pressure`, `wac.wrist_tilt`.
    - **Cortex-M33 Nanohub MCU (`spi1.0` / `autobahn_frame_1032b.ko`):**
      - Probed all 16 `/dev/nanohub*` device nodes and registered `mcu_display_callback` on `msm_drm` (eliminating retry log spam).
      - Mounted `/vendor/apex/com.google.pixelwatchambient.apex` (`apex_payload.img`, 32.9 MiB) strictly RO via loopback and located the exact 6.32 MiB Cortex-M33 firmware requested by `nanohub_comms/firmware_name`: **`mcu_luna_evt1_5.bin`** (`6,324,798 bytes`).
    - **Root causes identified during v2/v3:**
      - Streaming `wac.*` sensors via `SNS_STD_SENSOR_CONFIG` *before* the Cortex-M33 MCU completes firmware download triggers ADSP SSR reset; fixed in v4 by gating streaming behind explicit `--stream`.
      - Writing `"1"` to `/sys/devices/virtual/nanohub/nanohub_comms/download_firmware` returned `-ENOENT`; v4 adds symlinks in `/lib/firmware/mcu/` and `/data/vendor/mcu_firmware/current/`, tests `download_firmware(fwName)`, and adds `diag modstrings` to inspect `autobahn_frame_1032b.ko` directly.

- **Ready-to-boot RAM image on disk (for next session — zero rebuild needed):**
  - `build/pixel-watch3/h5h6-v4-boot-6.6.img` (`34 MiB`, SHA-256 `25e48983d6c728b52b120e651e3e99274986d6e876f97f60c21975077efb7aac`)
  - Helper script: `~/.gemini/antigravity-cli/brain/2266098c-c188-4183-a0a3-33fb577ab638/scratch/live_h5_h6_session.py`

- **Next steps / TODO:**
  1. **Boot `h5h6-v4-boot-6.6.img` in RAM (`fastboot boot`):**
     - Verify Cortex-M33 MCU firmware download (`mcu_luna_evt1_5.bin`) via `download_firmware` (or inspect exact expected path/protocol via `diag modstrings autobahn_frame_1032b.ko` + `dmesg`).
     - Once Cortex-M33 Autobahn LLC connects, run `diag h5-sensors --stream` to capture real live `wac.accel`, `wac.gyro`, `wac.mag`, `wac.pressure`, `ambient_light`, `step_counter`, and PPG `heart_rate` samples into `SensorManager` and verify live steps/HR on Pixel 10 `SpellboundFit`.
  2. **Complete Stage H6a (ADSP LPASS ALSA Speaker/Audio):**
     - Inspect `pd-mapper` logs (`sys logs`) and `/vendor/etc/init/vendor.qti.audio-adsprpc-service.rc` in v4 session to check whether `audio_pd` requires a minimal FastRPC (`/dev/adsprpc-smd`) user-PD spawn or `SERVREG_NOTIF` (`svc=67`) handshake so `gpr_dlkm` / `spf_core_platform` / `machine_dlkm` register `/dev/snd/pcmC0D*p` for M7 Mode B offline playback.
  3. **Complete Stage H6b (MSS Standalone GNSS `QMI_LOC`):**
     - Determine minimal read-only `rmt_storage` (`QMI_RFS_ACCESS`, serving `modemst1`/`modemst2`/`fsg` read-only) or TFTP responder needed so `remoteproc1` (`6080000.remoteproc-mss`) brings up `QMI_LOC (svc=16)` without triggering an EFS timeout SSR (strictly keeping cellular WWAN disabled), then validate real GNSS fixes feeding Roadstr Lite (`M10`) and Workouts (`M8`).
  4. **End-to-end UX & performance polish (Pixel 10 ↔ Pixel Watch 3):**
     - Test live Nostr Zap/Like forwarding (M5), `.spellface` Studio install & AOD burn-in shift (M6), and Mode A AUXIO/podcast media controls (M7) over BLE v2 X25519.
     - Optimize native Go `SpellboundFx` internal render resolution on Cortex-A53 (e.g., 228×228 internal buffer upscaled 2× cleanly to 456×456) to lift live OLED animation rate from ~7 FPS to ~20–30 FPS.
     - Fix wakelock `ExpiresAt` display/handling across large initial `TIME_SYNC` wall-clock jumps (1972 → 2026) in `pixel-watch3/power.go`.
  5. **Update `docs/HARDWARE_SUPPORT_MATRIX.md` & `docs/IMPLEMENTATION_ROADMAP.md`** once Stage H5/H6 live samples are confirmed. Persistent flashing remains strictly **LOCKED (`PERSISTENT_FLASH_AUTHORIZED: NO`)** until independent owner Gate E approval.

## 2026-12-09 (Session 2) — Stage H5/H6 Breakthroughs Verified Live (Cortex-M33 MCU + Autobahn LLC, LPASS SPF/SoundWire, Zero-Write `rmtfs-ro` + Live `QMI_LOC` GNSS), SpellboundFx 2× FPS & Monotonic Clock-Jump Fixes

- **What was implemented & verified on physical Pixel Watch 3 (`sol`, `<watch-serial>`) + Pixel 10 (`frankel`, `<phone-serial>`) — strictly RAM-only (`fastboot boot`, ZERO persistent partition writes, `persistent_flash_authorized=false`):**
  - **Stage H5 — Cortex-M33 MCU Firmware Download & Autobahn LLC (`pixel-watch3/hw_h5_h6.go`, `rmtfs_ro_test.go`):**
    - Offline disassembly of stock `autobahn_frame_1032b.ko` (`autobahn_download_firmware_request` / `autobahn_bl_download_firmware`) revealed `download_firmware` parses `"<filename> <decimal_offset>"` and `mcu_luna_evt1_5.bin` starts with 16-byte TLV container chunks (`TKDB` + `MNFT`) ahead of the ARMv8-M vector table (`SP=0x20010800`, `Reset=0x00475F35`).
    - Added pure-Go `findMCUFirmwarePayloadOffset()` + non-blocking `diag h5-sensors --mcu-fw auto`.
    - **Physical hardware evidence (`h5h6-session6.log`, `h5h6-session7.log`):** Auto-parsed `mcu_luna_evt1_5.bin` (`6,324,798 B`, `chunks=[TKDB(v1,1239750B) MNFT(v1,1084B)]`, `payload_offset=1240866`), `download_firmware("mcu_luna_evt1_5.bin 1240866") OK`, Cortex-M33 booted in RAM and completed Autobahn LLC handshake (`ABN_LLC_APPLICATION_CALLBACK_EVENT_INIT_RECEIVED`, channels `[26]` & `[31]` open `state 1`), alongside live ADSP SSC SUID discovery (`wac.accel/gyro/mag/pressure/wrist_tilt`).
  - **Stage H6a — LPASS Audio `pd-mapper`, SPF APM & SoundWire (`pixel-watch3/pd_mapper.go`, `hw_h5_h6.go`):**
    - Verified from kernel `6.6` `pdr_internal.h` & `pdr_interface.c` that `SERVREG_LOCATOR_SERVICE` is **`svc=64` (`0x40`) with QRTR instance `257` (`(1<<8)|1`)**, while `svc=66` (`0x42`) is ADSP's already-online `SERVREG_NOTIF`.
    - Fixed `pd_mapper.go` registration (`svc=64 inst=257`) and added `pmw5100-spmi_dlkm.ko`, `cc_dlkm.ko`, `stub_dlkm.ko`, `besbev-slave_dlkm.ko`, `besbev_dlkm.ko`, `cs40l26-i2c.ko`, and `mcu_mic_codec.ko` before `machine_dlkm.ko`.
    - **Physical hardware evidence (`h5h6-session6.log`, `h5h6-session7.log`):** `pd-mapper` answered live kernel PDR queries (`tms/servreg -> 4 domains`, `avs/audio -> 1 domains`), `va_macro`/`tx_macro`/`rx_macro` registered, **`qcom-spf_core gprsvc:spf_core:2:3: spf_core_callback: sucess response received`**, **`prm_gpr_send_pkt: apm ready check done`**, `cs40l26-codec` & `cs40l26-codec.1` probed, and SoundWire codec **`besbev-slave.302170223`** enumerated on `swr0`.
  - **Stage H6b — Zero-eMMC-Write `rmtfs-ro` & Live `QMI_LOC (svc=16)` GNSS (`pixel-watch3/rmtfs_ro.go`, `rmtfs_ro_test.go`, `hw_h5_h6.go`):**
    - Enabled `remoteproc*/recovery=enabled` before starting coprocessors and implemented pure-Go `QMI_RMTFS_SVC (svc=14 inst=1)` server (`rmtfs_ro.go`) opening `modemst1`/`modemst2`/`fsg`/`fsc` strictly `O_RDONLY` with RAM copy-on-write over `msm_sharedmem.ko` (`/dev/uio0`, `phys=0xb0901000`, `2.5 MiB`) — **ZERO bytes ever written to eMMC**.
    - **Physical hardware evidence (`h5h6-session7.log` + live follow-up):** `rmtfs-ro` served `OPEN "/boot/modem_fs1"`, `OPEN "/boot/modem_fs2"`, and `ALLOC_BUFF -> 0xb0901000`; `6080000.remoteproc-mss` booted cleanly with **53 QMI services** (cellular WWAN disabled) and zero reboots; live `QMI_LOC (svc=16 inst=2 node=0 port=65)` responded over QRTR and emitted `QMI_LOC_EVENT_POSITION_REPORT_IND`. Fixed `QMI_LOC` client revision (`0x0020`) + `QMI_LOC_START` TLV IDs (`0x11/0x12/0x13`) + 4s QRTR discovery wait in `hw_h5_h6.go`.
  - **SpellboundFx 2× Optimization & Monotonic Clock-Jump Safety (`pixel-watch3/spellbound_fx.go`, `power.go`, `workouts.go`, `supervisor.go`, `diag.go`):**
    - Fixed `diag.go` `args[2:] -> args[1:]` slice bug for `h5-sensors`/`h6-gnss`/`modstrings`.
    - Added 2× internal HDR render resolution (`228×228` with integer bilinear 2× upscale + full-res 456×456 circular OLED AA clip) in `spellbound_fx.go`: `BenchmarkSpellboundFxZap456` dropped **9.35 ms/op → 3.64 ms/op (2.57×)**; physical Cortex-A53 live OLED frame rate jumped **6.8 FPS → ~15.4 FPS** (Zap, +37 frames in 2.4s) and **4.8 FPS → ~11.0 FPS** (Like, +23 frames in 2.1s).
    - Fixed `WakeLock.ExpiresAt` wall-clock re-anchoring + `Remaining` in `power.go` — verified live across a 478,032-hour (`1972 → 2026`) BLE v2 X25519 `TIME_SYNC` jump (`expires=2026-12-09T18:49:07Z (in 5m27s)`).
    - Caught live on hardware and fixed monotonic-clock stripping (`time.Now().UTC()`) in `workouts.go` (`startedMono`/`resumeMono`) and `supervisor.go` (`start := time.Now()`).
  - **Updated documentation:** `docs/HARDWARE_SUPPORT_MATRIX.md` & `docs/IMPLEMENTATION_ROADMAP.md` updated to reflect live hardware evidence.
- **Exact test commands & results:**
  - `go test -C pixel-watch3 -race -mod=readonly ./... && go vet -C pixel-watch3 -mod=readonly ./...` → **PASS**
  - `go test -C pixel-watch3 -run=^$ -bench=BenchmarkSpellboundFxZap456 -benchmem .` → **`3,636,287 ns/op`** (2.57× faster than 9.35 ms baseline)
  - `python3 -m unittest pixel-watch3/test_python_tools.py -v` → **3/3 PASS**
  - `node fx/bin/gen-font.js --check && node --test fx/test/` → **36/36 PASS**
- **Remaining hardware polish (next session):**
  1. Verify live outdoor sky-view GNSS fix via updated `QMI_LOC` (`0x0020` + TLV `0x13`) feeding Roadstr Lite (`M10`) and Workouts (`M8`).
  2. Resolve deferred probe on `soc:spf_core_platform:sound` (`monaco-asoc-snd`) so `/dev/snd/pcmC0D*p` binds for M7 Mode B speaker playback.
  3. Add direct Nanohub RPC (`/dev/nanohub_rpc0` / `/dev/nanohub_rpc1`) or `sscrpcd` registry reader to stream live PPG heart-rate / step-counter samples from the now-running Cortex-M33 MCU.
  4. Persistent flashing remains strictly **LOCKED (`PERSISTENT_FLASH_AUTHORIZED: NO`)** until independent owner Gate E approval.

## 2026-12-09 (Session 3) — Stage H6a Full ALSA Soundcard ONLINE (`monaco-idp-google-snd-card`), All 7 Watch Sensors Enabled by Default with Per-Sensor Companion Toggles, & `QMI_LOC` Engine-Unlock

- **What was implemented & verified live on physical Pixel Watch 3 (`sol`, `<watch-serial>`) + Pixel 10 (`frankel`, `<phone-serial>`) — strictly RAM-only (`fastboot boot`, ZERO persistent partition writes, `persistent_flash_authorized=false`):**
  - **Stage H6a — FULL LPASS ALSA Soundcard ONLINE (`pixel-watch3/hw_h5_h6.go`, `h5h6-session8.log`):**
    - Diagnosed `waiting_for_supplier=1` on `soc:spf_core_platform:sound` directly on live hardware: loading `spi-msm-geni.ko` + `autobahn_frame_1032b.ko` BEFORE `mcu_mic_codec.ko` opened Autobahn channel `[16]` (`state 1`), and inspecting `of_node/nvmem-cell-names` (`adsp_variant`) revealed the single missing `fw_devlink` supplier **`nvmem_qfprom.ko`**.
    - Loading `nvmem_qfprom.ko` + `nvmem_qcom-spmi-sdam.ko` immediately bound `monaco-asoc-snd` (`Sound card monaco-idp-google-snd-card registered`, `Sound card is in ONLINE`) with **all 13 ALSA DAI links** (`CODEC_DMA-LPAIF_RXTX`, `MI2S-LPAIF_VA`, `TDM`), `/dev/snd/controlC0`, `/dev/snd/pcmC0D0p..pcmC0D12c`, and **`MediaManager audio=alsa:pcmC0D0p`**!
    - Added `nvmem_qfprom.ko` + `nvmem_qcom-spmi-sdam.ko` and Autobahn-first loading directly into `runDiagH6Audio` (`stageH6AudioModules`).
  - **All 7 Watch Sensors Enabled by Default + Optional Per-Sensor Toggles in Android Companion (`pixel-watch3/watch_device.go`, `sensors.go`, `sensors_test.go`, `android/SpellboundFit/.../Protocol.java`, `MainActivity.java`, `SpellboundFitSelfTest.java`):**
    - Expanded wire-compatible 1-byte sensor bitmask (`featureMask = 0xEF`, preserving bit 4 `0x10` for `CAPABILITY_WATCH_FACE`): `HR (0x01)`, `Steps (0x02)`, `GNSS (0x04)`, `Auto-Brightness (0x08)`, `IMU (0x20)`, `Barometer (0x40)`, `Magnetometer (0x80)`.
    - Defaulted `SensorManager.enabled = sensorFeatureAll (0xEF)` (all hardware-present sensors active by default), separated `hwSupported` from IIO scans so Cortex-M33/ADSP-SSC/GNSS capabilities persist across polling, wired `sensors set <name|all> <on|off>` CLI + BLE `MSG_DEVICE_SET`, and added Italian per-sensor switches in `SpellboundFit` (built, signed, and installed on Pixel 10).
    - Verified live on physical `sol`: `supported=0xef (hr,steps,gnss,autobright,imu,baro,mag) enabled=0xef (hr,steps,gnss,autobright,imu,baro,mag)` plus live monotonic workout duration (`Finished workout ... (running, 0.0m, 2s)`).
  - **Stage H5 Nanohub Probe & Stage H6b `QMI_LOC` GNSS Diagnostics (`pixel-watch3/hw_h5_h6.go`, `diag.go`):**
    - Added safe non-blocking `diag nanohub-probe` (verified live `nanohub_comms/time_sync = "ap time: 73516449502 mcu time: 3379974365"` and all 16 `/dev/nanohub*` nodes; fixed `/dev` double-prefix in v9).
    - Verified live `QMI_LOC_INFORM_CLIENT_REV (0x0020)` → `result=0 err=0` and observed `QMI_LOC_EVENT_POSITION_REPORT_IND` `status=7` (`eQMI_LOC_SESS_STATUS_ENGINE_LOCKED_V02`); added `QMI_LOC_SET_ENGINE_LOCK_REQ (0x003D, eQMI_LOC_LOCK_NONE_V02=1)` before `REG_EVENTS`/`START` in v9.
- **Exact test commands & results:**
  - `go test -C pixel-watch3 -race -mod=readonly ./... && go vet -C pixel-watch3 -mod=readonly ./...` → **PASS**
  - `python3 -m unittest pixel-watch3/test_python_tools.py -v` → **3/3 PASS**
  - `node fx/bin/gen-font.js --check && node --test fx/test/` → **36/36 PASS**
  - `python3 android/SpellboundFit/build_apk.py --out build/android/SpellboundFit-debug.apk` → **BUILT AND VERIFIED** (re-signed & installed on Pixel 10)
- **Next steps:**
  1. Boot `build/pixel-watch3/h5h6-v9-boot-6.6.img` in RAM (`fastboot boot`) to test `QMI_LOC_SET_ENGINE_LOCK_REQ (0x003D)` unlock + `/dev/nanohub*` live endpoint reads + live speaker PCM tone test over `/dev/snd/pcmC0D0p`.
  2. Implement direct Nanohub RPC (`/dev/nanohub_rpc0`) frame parser to stream real-time PPG HR & step counts from Cortex-M33 into `SensorManager`.
  3. Optional user decision: add a FIPS-algorithm BLE cipher option (`ECDH P-256 + HKDF-SHA256 + AES-256-GCM`) alongside current `X25519 + HKDF-SHA256 + ChaCha20-Poly1305` if desired.
  4. Persistent flashing remains strictly **LOCKED (`PERSISTENT_FLASH_AUTHORIZED: NO`)** until independent owner Gate E approval.

## 2026-12-09 (Session 4) — Live BLE Protocol v3 FIPS 140-3 (`ECDH P-256 + HKDF-SHA256 + AES-256-GCM`, `GOFIPS140=v1.0.0`), Live 7-Sensor Companion Toggle & ALSA PCM Ioctl Verification

- **What was implemented & verified live on physical Pixel Watch 3 (`sol`, `<watch-serial>`) ↔ Pixel 10 (`frankel`, `<phone-serial>`) — strictly RAM-only (`fastboot boot`, ZERO persistent partition writes, `persistent_flash_authorized=false`):**
  - **BLE Protocol v3 FIPS 140-3 (`pixel-watch3/watch_link.go`, `watch_link_test.go`, `ble_gatt_hci.go`, `pairing_vault.go`, `android/SpellboundFit/.../SecureLink.java`, `BleWatchClient.java`, `CompanionForegroundService.java`, `MainActivity.java`, `SpellboundFitSelfTest.java`):**
    - Implemented wire-compatible Protocol v3 (`wireHelloV3=0x21` 82 B, `wireProofV3=0x22` 114 B) using exclusively NIST/FIPS 140-3 approved primitives: **ECDH P-256 (`secp256r1`, SP 800-56A)** + PSK + **HKDF-SHA256 (SP 800-56C)** + **AES-256-GCM (FIPS 197 / SP 800-38D)** + **HMAC-SHA256 (FIPS 198-1)**.
    - Added power-on Known-Answer Self-Tests (NIST SP 800-38D AES-256-GCM + RFC 4231 HMAC-SHA256 + P-256 ECDH pairwise consistency) on both watch and Android companion, enforced strict anti-downgrade (`fipsOnly=true`) in `companion ble-start`, and compiled the ARM64 watch binary with **`GOFIPS140=v1.0.0`** (Go Cryptographic Module FIPS 140-3).
    - **Physical hardware evidence (`h5h6-session10.log` + live Pixel 10 UI E2E):**
      - Watch logged: `BLE GATT peripheral started (..., proto=v3-FIPS-140-3, go_fips140: enabled=true (Go Cryptographic Module FIPS 140-3))`.
      - Live OTA handshake with Pixel 10 (`SpellboundFit` / Conscrypt BoringCrypto): `BLE companion session AUTHENTICATED (v3-FIPS-140-3 (ECDH-P256+HKDF-SHA256+AES-256-GCM), go_fips140: enabled=true)`, `clock: synced from companion (offset=3ms tz_min=60 local=20:24:25)`, wakelock re-anchored (`expires=2026-12-09T19:26:53Z`).
      - Live UI verification on Pixel 10 `Sensori`: all 7 switches (`Frequenza cardiaca`, `Conteggio passi`, `Movimento (IMU / Polso)`, `Luminosità automatica`, `Barometro / Altimetro`, `Bussola / Magnetometro`, `GPS dell’orologio`) displayed **`Attivo`**; tapping `Barometro / Altimetro` OFF→ON toggled live watch state **`enabled=0xef → 0xaf → 0xef`** over AES-256-GCM!
  - **Stage H6a ALSA Audio One-Shot & PCM Ioctl (`pixel-watch3/hw_h5_h6.go`, `diag.go`):**
    - Verified single-command `diag h6-audio` brings up `monaco-idp-google-snd-card` (`46` modules, `0` failed, 13 DAI links, `MediaManager audio=alsa:pcmC0D0p`), and new `diag audio-pcm /dev/snd/pcmC0D0p` succeeded live: `ALSA PCM /dev/snd/pcmC0D0p OPEN OK: protocol=2.0.15 card=0 dev=0 id="CODEC_DMA-LPAIF_RXTX-RX-0 multicodec-0"`.
  - **Stage H5 Nanohub & Stage H6b GNSS Observations (`h5h6-session10.log`):**
    - All 16 `/dev/nanohub*` char devices returned `-EINVAL` on plain `read()` (they require Autobahns's structured packet/ioctl framing rather than raw byte reads); `nanohub_comms/time_sync` confirmed active (`ap time: 35342885611 mcu time: 3384490966`).
    - `QMI_LOC_SET_ENGINE_LOCK_REQ (0x003D)` returned `err=58` (`QMI_ERR_ACCESS_DENIED` / `QMI_ERR_INVALID_OPERATION`), and `POS_REPORT_IND` remained `status=7 (ENGINE_LOCKED)` — stock MSS requires Qualcomm `loc_launcher`/NV unlock credentials or `QMI_LOC_SET_OPERATION_MODE` sequence to unlock the modem GNSS engine.
- **Exact test commands & results:**
  - `GOFIPS140=v1.0.0 go test -C pixel-watch3 -race -mod=readonly ./... && go vet` → **PASS** (including live Java↔Go `TestAndroidWatchProtocolV3FIPSP256AESGCM`)
  - `python3 -m unittest pixel-watch3/test_python_tools.py -v` → **3/3 PASS**
  - `node fx/bin/gen-font.js --check && node --test fx/test/` → **36/36 PASS**
  - `SpellboundFitSelfTest` (JVM) + `build_apk.py` (signed & installed on Pixel 10) → **PASS**
- **Next steps:**
  1. Reverse-engineer `/dev/nanohub_rpc0` ioctl/packet header from `autobahn_frame_1032b.ko` (`mcu_mgmtd`) to stream live PPG HR & step counts from Cortex-M33 into `SensorManager`.
  2. Inspect stock `loc_launcher` / `libloc_api_v02` init sequence in RO `/vendor` to resolve `QMI_LOC` `status=7 (ENGINE_LOCKED)` for standalone outdoor GNSS fixes.
  3. Wire ALSA mixer controls (`/dev/snd/controlC0`) + `SNDRV_PCM_IOCTL_HW_PARAMS`/`WRITEI_FRAMES` in `media.go` for audible speaker playback via `besbev` amplifier.
  4. Persistent flashing remains strictly **LOCKED (`PERSISTENT_FLASH_AUTHORIZED: NO`)** until independent owner Gate E approval.

## 2026-12-09 (Session 5) — Live 255B Cortex-M33 Nanohub Datagrams, Pure-Go ALSA Control/PCM Driver (`besbev` Mixer Routed), & Live `QMI_LOC` Engine Unlock (`0x003A` + `0x004A` SUCCESS)

- **What was implemented & verified live on physical Pixel Watch 3 (`sol`, `<watch-serial>`) — strictly RAM-only (`fastboot boot`, ZERO persistent partition writes, `persistent_flash_authorized=false`, `h5h6-session11.log`):**
  - **Stage H5 — Live 255-Byte Cortex-M33 Nanohub Datagrams (`pixel-watch3/hw_h5_h6.go`):**
    - Verified directly in `autobahn_frame_1032b.ko` (`nanohub_adapter_read`) that reads enforce `1 <= count <= 255` (`uint8` datagram length; larger buffers return `-EINVAL`).
    - Updated `diag nanohub-probe` to 255-byte non-blocking reads: all 16 `/dev/nanohub*` nodes opened with zero `-EINVAL` and **5 channels emitted live 6-byte `0xf1 ...` Cortex-M33 datagrams** (`/dev/nanohub_bt`, `/dev/nanohub_debug_log_data_link`, `/dev/nanohub_logs`, `/dev/nanohub_rpc0`, `/dev/nanohub_rpc1`).
  - **Stage H6a — Pure-Go ALSA Control & PCM Driver (`pixel-watch3/audio_alsa.go`, `audio_alsa_test.go`, `diag.go`):**
    - Extracted exact Pixel Watch 3 speaker routing from stock `/vendor/etc/audio/sku_monaco/mixer_paths_monaco_idp_google.xml` and `resourcemanager_monaco_idp_google.xml` (`CODEC_DMA-LPAIF_RXTX-RX-0`, `48kHz S16_LE mono`).
    - Implemented pure-Go 64-bit Linux ALSA UAPI control & PCM driver (`diag audio-mixer`, `diag audio-tone`).
    - Verified live on physical `sol`: enumerated all **175** mixer controls on `/dev/snd/controlC0`, successfully applied all 4 `besbev` speaker routing controls (`RX_MACRO RX0 MUX=AIF1_PB`, `RX INT2_1 MIX1 INP0=RX0`, `SWR DAC_Port Switch=1`, `VISENSE Switch=1`), and passed `HW_PARAMS`/`SW_PARAMS`/`PREPARE` on `/dev/snd/pcmC0D0p`; confirmed `CODEC_DMA` is an AudioReach SPF hostless backend DAI (`WRITEI_FRAMES` returns `-EINVAL`, as PCM graphs stream via `/dev/aud_pasthru_adsp` + `/dev/msm_audio_ion`).
  - **Stage H6b — Live `QMI_LOC` Engine Unlock & Standalone Mode (`pixel-watch3/hw_h5_h6.go`):**
    - Fixed `QMI_LOC_SET_ENGINE_LOCK_REQ` (`0x003A`), added `QMI_LOC_GET_ENGINE_LOCK` (`0x003B`), `QMI_LOC_SET_OPERATION_MODE` (`0x004A`, `STANDALONE=2`), and read-only `QMI_DMS_GET_OPERATING_MODE` (`0x002D`).
    - Verified live on physical `sol`: **`0x0020`, `0x003B` (`lock=3`), `0x003A` (`SET_ENGINE_LOCK=NONE` → `IND 0x01:00000000 SUCCESS`), and `0x004A` (`STANDALONE` → `IND 0x01:00000000 SUCCESS`) ALL SUCCEEDED**!
    - Read-only `QMI_DMS` revealed **`operating_mode=5` (PERSISTENT_LOW_POWER / OFFLINE)** on stock MSS boot, explaining why `START` still reported `status=7`.
- **Exact test commands & results:**
  - `GOFIPS140=v1.0.0 go test -C pixel-watch3 -race -mod=readonly ./... && go vet` → **PASS**
  - `python3 -m unittest pixel-watch3/test_python_tools.py -v` → **3/3 PASS**
  - `node fx/bin/gen-font.js --check && node --test fx/test/` → **36/36 PASS**
- **Next steps:**
  1. Decode Pigweed `pw_rpc` / `0xf1` frames on `/dev/nanohub_rpc0` to query live Cortex-M33 PPG HR and step counts into `SensorManager`.
  2. Wire AudioReach SPF GPR PCM graph open/write over `/dev/aud_pasthru_adsp` + `/dev/msm_audio_ion` to stream audio into the already-routed `CODEC_DMA` + `besbev` speaker path.
  3. Investigate safe GNSS-only transition out of `QMI_DMS operating_mode=5` (keeping cellular WWAN strictly disabled) to test outdoor sky-view GNSS fixes.
  4. Persistent flashing remains strictly **LOCKED (`PERSISTENT_FLASH_AUTHORIZED: NO`)** until independent owner Gate E approval.

## 2026-12-09 (Session 6) — Live Cortex-M33 Autobahn DataLink `0xf1`/`0xf2` Handshake, AudioReach GPR Write, & `QMI_DMS` RAM-Only Online Transition

- **What was implemented & verified live on physical Pixel Watch 3 (`sol`, `<watch-serial>`) — strictly RAM-only (`fastboot boot`, ZERO persistent partition writes, `persistent_flash_authorized=false`, `h5h6-session12.log`):**
  - **Cortex-M33 Autobahn DataLink Protocol (`pixel-watch3/hw_h5_h6.go`, `diag nanohub-link`):**
    - Decoded the exact 6-byte `0xf1` INIT (`0xf1 || session_id_le16 || grant_u8 || max_pkt_le16`) and 3-byte `0xf2` SYNC (`0xf2 || peer_session_id_le16`) handshake used between `mcu_mgmtd` and Cortex-M33.
    - Verified live on physical `sol`: sending `0xf1 37 13 08 ee 02` (`sid=0x1337`) on `/dev/nanohub_logs` and `/dev/nanohub_rpc0` caused Cortex-M33 to reply with **`0xf2 37 13`** (acknowledging our exact session ID `0x1337`!) alongside `remote_sid=0x6a9a` (`logs`) and `remote_sid=0x2490 grant=5 max_pkt=750B` (`rpc0`); added the symmetric `0xf2 <remote_sid>` SYNC completion for full open session streaming.
  - **AudioReach SPF GPR Transport (`pixel-watch3/audio_alsa.go`, `audio_alsa_test.go`, `diag audio-gpr`):**
    - Implemented exact 24-byte kernel 6.6 `struct gpr_hdr` encoder/decoder (`buildGPRPacket`/`parseGPRPacket`) and verified live 24-byte `write()` to `/dev/aud_pasthru_adsp` (`audio_pkt_dlkm` → `gpr_send_pkt`).
  - **GNSS `QMI_DMS` RAM-Only Online Transition (`pixel-watch3/hw_h5_h6.go`):**
    - Verified live on physical `sol`: `QMI_DMS_SET_OPERATING_MODE_REQ (0x002E, ONLINE=0)` succeeded (`result=0 err=0`, `post-set operating_mode=0`) strictly in RAM via `rmtfs-ro` (zero eMMC NV writes, cellular WWAN disabled), alongside `QMI_LOC` `0x0020`/`0x003B`/`0x003A`/`0x004A` all returning `SUCCESS`.
    - Narrowing `QMI_LOC_REG_EVENTS` (`0x0021`) across `0x07`/`0x03`/`0x01` still returned `err=48` (`INVALID_ARG`), pinpointing the remaining check to a QMI_LOC TLV/client-ID nuance on SW5100 MSS.
  - **Hands-free `reboot bootloader`:** Verified clean console-driven `reboot bootloader` from SpellboundOS straight to Pixel Watch 3 fastboot.
- **Exact test commands & results:**
  - `GOFIPS140=v1.0.0 go test -C pixel-watch3 -race -mod=readonly ./... && go vet` → **PASS**
- **Next steps:**
  1. Complete live `0xf2` SYNC on `/dev/nanohub_logs` & `/dev/nanohub_rpc0` and add Pigweed `pw_rpc` HR/steps decoder.
  2. Wire exact `audio_pkt` GPR `src_port` + `APM_CMD_GRAPH_OPEN` to stream audible PCM out of `besbev` speaker.
  3. Inspect `libloc_api_v02` TLV layout for `QMI_LOC_REG_EVENTS` (`0x0021`) to clear `err=48` and receive live SV/position reports.
  4. Persistent flashing remains strictly **LOCKED (`PERSISTENT_FLASH_AUTHORIZED: NO`)** until independent owner Gate E approval.

## 2026-12-09 — Gate D continuation on Pixel Watch 3 and Pixel 10

- The Pixel Watch 3 RAM image rendered at 456×456 over DRM/KMS. Injected gestures traversed the new Workout and Phone Media screens and the existing alert, Roadstr and settings screens. The workout screen started, paused and saved a local test session. The Novatek touch device was present during the test.
- SpellboundFit was updated in place on the Pixel 10 with its existing debug signer. A physical encrypted v3 BLE connection reported 94% battery and synced local time. The app now refreshes watch status while visible and sends changed Android media state over the active link. The Go HCI test verified the encrypted watch-originated media command.
- The Cortex-M33 acknowledged the new session on `/dev/nanohub_rpc0`. The capture contained zero application messages. The stock firmware contains USF heart-rate and step-counter implementations. It still needs a verified sensor subscription and sample format before SpellboundOS can display live readings.
- The Qualcomm modem accepted `QMI_LOC` standalone mode (`0x004A`), event registration (`0x0021`) and start (`0x0022`). The 135-second session received position-search and NMEA reports and ended with zero satellites and no fix.
- AudioReach returned `SPF_STATE=READY` over `/dev/aud_pasthru_adsp`. The ALSA test applied the four speaker mixer routes and failed at `WRITEI_FRAMES` with `EINVAL` on the hostless `CODEC_DMA` endpoint. The AudioReach playback graph and shared PCM buffer transport are still required for audible output.
- All watch boots in this trial used `fastboot boot`. The watch's stock partitions were mounted read-only and the modem used the RAM-backed RMTFS server. Gate D remains open.

## 2026-12-09 (evening) — Gate D: stock USF steps, AudioReach AGM init, HR/speaker still open

- **Step counter verified on the wrist.** The stock USF registry (`motion_state.reg`, `power.reg`) loaded over `/dev/nanohub` exposes 37 MCU sensors. A Step Counter subscription (on-change mode) streamed 105 samples (24 → 128) while the owner walked (`gate-d-fitness-wrist.log`).
- **Heart rate not yet verified.** The HeartRate subscription (handle 34, type 41) is accepted but the Cortex-M33 emitted zero frames: on the cradle, and in a 120 s cradle-free wrist run (background stream, `diag nanohub-usf --background … / --last`). The Pixel 10 app (encrypted v3 BLE, 89% battery) showed `Battito —`. Next image (`gate-d-hr2-boot.img`) subscribes HR in on-change mode (2) instead of continuous (1); unparsed USF frames are now hex-dumped.
- **AudioReach stack initialises.** A liblog→stderr `LD_PRELOAD` shim (`tools/stock_log_shim.c`) exposed `audioadsprpcd` and AGM logs. The audio static PD and FastRPC listener come up on `/dev/fastrpc-adsp-secure`. `agm_init=0` (13 AIFs, speaker = `CODEC_DMA-LPAIF_RXTX-RX-0` per `resourcemanager_monaco_idp_google.xml`) once the modem is online and the audio PD is warm; the first `gsl_init` after boot fails (`AMDB register` EBADPARAM, then EALREADY on retries).
- **Speaker still silent.** The stock-key AGM session (DEVICERX=SPEAKER, DEVICEPP=MBDRC, STREAMRX=DEEP_BUFFER or LL, INSTANCE=1) passes media config, metadata and AIF connect; SPF rejects `GRAPH_OPEN` (EBADPARAM for deep buffer, EFAILED for low latency). Without DEVICEPP the ACDB has no matching graph (ENOTEXIST).
- **Known limitation:** after unplugging the cradle, the RAM image does not re-enumerate the USB CDC-ACM gadget on replug, so cradle-free tests must report over BLE or the display.
- GNSS still needs an open-sky run (indoor sessions end with 0 satellites). All boots used `fastboot boot`; no persistent writes. Gate D remains open: HR sample, audible speaker, GNSS fix.

## 2026-12-10 (morning) — Gate D: AudioReach graph now streams; speaker still inaudible

- **AudioReach out-of-band GPR fixed.** Stock `/vendor/build.prop` sets `vendor.audio.gsl.shmem.dmaheap.uncached=true`. Without `property_service`, `liblx-osal.so` fell back to the cached `system` DMA heap, so the ADSP read unflushed GPR payloads. The liblog shim (`tools/stock_log_shim.c`) now also answers `property_get`/`property_get_bool` for that key; `SPELLBOUND_LOG_MIN_PRIO=3` (`diag stock-runtime … --verbose`) additionally enables ARGS/GPR debug logs.
- **AGM speaker session runs end to end.** `diag stock-runtime tone <variant>` selects a stock key set. LL-bypass-vol15, LL-MBDRC and DEEP_BUF-MBDRC all returned `agm_session_open/prepare/start/stop/close=0` and wrote 125 of 125 periods (2.5 s, 48 kHz, `CODEC_DMA-LPAIF_RXTX-RX-0`) (`gate-d-v5-ll.log`). The owner heard nothing.
- **Likely cause of the silence (untested).** The speaker mixer path left the virtual DAPM mux `RX INT2_1 INTERP` on `ZERO`, so the INT2 interpolator and the BESBEV SoundWire port never power up. It also tried a non-existent `RX0 Digital Volume` control and skipped it silently. Live readback: `RX_RX2 Digital Volume`=84 (0 dB), `BESBEV PA Gain`=G_18_DB, `BESBEV PA Mute`=0. The path now sets `RX INT2_1 INTERP`=`RX INT2_1 MIX1`, `RX_RX2 Digital Volume`=84, `BESBEV MODE`=speaker and PA unmute, and logs missing controls. `diag audio-mixer set <value> <control name>` sets a control live (enum values by index when they contain spaces). Image `gate-d-v6-boot.img` is built but not yet booted.
- **USF sensors.** The registry loader also reads factory calibration from `persist`, mounted strictly read-only at `/mnt/vendor/persist`; long USF messages are fragmented into 255-byte datagrams. The PPG sensor streams samples (~25 Hz); a heart-rate value has not been verified on the wrist yet.
- All boots used `fastboot boot`; no persistent writes. Gate D remains open: audible speaker (v6 test), HR on the wrist, GNSS fix with sky view.

## 2026-12-10 (afternoon) — Gate D: Pixel Watch 3 speaker audible

- **The speaker plays.** `diag stock-runtime tone 2 --amp 16000 --seconds 3 --vol-level 0` played a 1 kHz tone through the stock AGM speaker graph (LL playback, DEVICEPP bypass, `CODEC_DMA-LPAIF_RXTX-RX-0`). The owner heard it (`gate-d-v14-vol-level.log`, image `gate-d-v15-boot.img`).
- **Root cause of the silence.** The probe sent the stream volume CKV `KEY_VOLUME` (`0xA4000000`) = `LEVEL_15`, which is the quietest PAL step. `LEVEL_0` is full scale. The INT2 DAPM fix from the morning was also needed, because the path stays unpowered without it.
- **Checks that ruled out other causes.** The kernel path was verified while the tone played:
  - DAPM powered `RX AIF1 PB → RX0 MUX → INT2_1 MIX1 → INTERP → AUX_OUT → SWR DAC_Port → SPKR`.
  - The RX SoundWire master ports were enabled.
  - `tracefs` kprobes recorded `besbev_spkr_event` POST_PMU in full: supply `ret=0`, `PDM_WD_CTL`, `PA_FSM_CTL`=1, RX2 unmute (`gate-d-v13-kprobe.log`).
  - Higher digital gain, `External VDD_SPK`, the handset graph (`DEVICERX=0xA2000004`) and a tone played off the cradle were all still silent with `LEVEL_15`.
  - Regmap debugfs dumps taken with `cache_bypass` were misleading. SoundWire reads underflowed and returned zeros.
- **New diagnostics on `diag stock-runtime tone`:** `--amp`, `--gain`, `--seconds`, `--delay` (for tests off the cradle), `--vol-level`, `--dapm` (powered widgets plus RX SoundWire, BESBEV and bolero-RX register snapshots) and `--kprobe` (RAM-only tracefs probes on the speaker power-up path). There are also three handset tone variants (7–9).
- **Console:** commands are sent one at a time over a single persistent session, and `reboot bootloader` is used between images. All boots used `fastboot boot`; there were no persistent writes. Gate D remains open for HR on the wrist and a GNSS fix with sky view.

## 2026-12-10 (evening) — Gate D closed: heart rate on the wrist and GNSS fix outdoors

- **Field test.** New `diag field-test start [--seconds] [--utc-ms]` (`pixel-watch3/fieldtest.go`) runs the USF fitness stream and a `QMI_LOC` session in the background and draws live values on the display, so the watch can leave the cradle (the USB console does not come back after an unplug). `status` and `stop` read and release it from the console. It keeps the panel lit while it runs.
- **Heart rate on the wrist.** The stock USF `HeartRate` sensor still emitted no samples. SpellboundOS now estimates pulse rate from the raw `PPG Sensor` stream: 25 Hz, 12 channels, first difference plus normalized autocorrelation in the 40–200 bpm band, best channel, median of the last five estimates. On the owner's wrist it showed **88 bpm** at quality 0.83 (channel 6, 3848 samples). The estimate has not been compared against a reference monitor.
- **GNSS fix outdoors.** With a RAM-only UTC hint passed from the host console, the modem knew GPS time (week 2448, previously 65535). Outdoors the standalone session reached a **fix after 143 s**, with horizontal uncertainty 5 m and session status 0, over 157 position reports. The coordinates are not recorded here. `QMI_LOC` SV-info indications still never arrive, so the panel's satellite count reads 0.
- The step counter also counted on the wrist during the walk.
- Image `gate-d-v16-boot.img`. The build-only kernel command line raised `spellbound.safety_reboot` to 1500 s for the walk.
- All boots used `fastboot boot`. There were no persistent writes: no RTC, NV or partition writes. Persistent flashing remains locked until owner Gate E approval.
- **Gate D criteria met.** Speaker audible, heart-rate value on the wrist, GNSS fix with sky view.
- **Still open, outside Gate D:**
  - the stock MCU `HeartRate` output;
  - SV-info and satellite counts;
  - native media playback over AGM;
  - BT audio.

## 2026-12-10 (night) — Gate E: SpellboundOS installed on `boot_b`

- The owner approved Gate E and confirmed the flash. Only `boot_b` was written.
- **Restore image.** The CP3A factory `boot.img` does not match this watch (bootloader `seluna-5.28`; CP3A requires `seluna-6.08`). A RAM-booted SpellboundOS therefore read the live slot-b boot chain read-only:
  - `diag part-hash` hashed the partitions on the watch;
  - `diag part-dump` sent base64 ranges over the USB console;
  - `pixel-watch3/tools/rebuild_part_dump.py` rebuilt the images and checked every range plus the whole-partition SHA-256.

  The bit-exact `boot_b` backup is `c7444438…`. `init_boot_b`, `vendor_boot_b`, `vendor_kernel_boot_b`, `dtbo_b` and `vbmeta_b` were saved as well, in two host locations outside the repo.
- **Console reader.** The first dump attempt stalled because the scratch console server rescanned its whole receive buffer on every read. A dedicated reader moves 8 MiB in about 0.6 s.
- **Autostart.** With `spellbound.autostart=1` (`pixel-watch3/autostart.go`), init runs the console bring-up without a host: stock modules, battery, DRM display, input and the Cortex-M33 MCU.
  - Run at about 1 s after boot, `display reinit` never returned (cause not identified). Starting 20 s after boot, as the console sessions did, it completes.
  - Each step is time-bounded, so a stuck step cannot hold back the rest.
  - `diag goroutines` dumps all init stacks.
- **Flash.** `gate-e-v19-boot.img` (`f95870c3…`) was RAM-tested with `fastboot boot`, then written with `fastboot flash boot_b`. From flash, SpellboundOS booted with the console up in about 21 s and the autostart complete about 18 s later. On-device `boot_b` hashes to the image followed by the untouched stock tail (`0fd4b31d…`).
- **Limits:**
  - the clock starts at the RTC value (1972) until a companion sync;
  - BLE is not autostarted, because there is no pairing key in the image;
  - nothing persists across reboots.
- The restore procedure is in `docs/PERSISTENT_INSTALL_MANIFEST.md` §3a.
- **Touch and crown fixed (v21).**
  - The owner could not swipe between screens. `input-mgr` enumerated `/dev/input` once at boot, before the autostart loaded the Novatek touch driver.
  - It now rescans every 2 s and watches devices that appear later.
  - The PixArt crown (`pat9xxx.ko`) is loaded from the read-only stock `vendor_dlkm` after `h5-sensors` mounts it.
  - On hardware, the touch decoded swipes and the crown was registered as `event3`. The owner confirmed that switching screens works.
  - `gate-e-v21-boot.img` (`e926b17b…`) was RAM-tested, then flashed to `boot_b`. The on-device hash `08226838…` was verified.

## 2026-12-10 (late night) — Persistent state on `userdata`, automatic BLE and correct clock at boot

- **Approval.** The owner approved using `userdata` for SpellboundOS state. The Wear OS user data was erased.
- **Format (once, from the host).** The host formatted `userdata` as ext4 with label `spellbound-data`: Android platform-tools `mke2fs -E android_sparse`, full partition, with a journal. It was sent with `fastboot flash userdata`.
- **Mount (`pixel-watch3/data_mount.go`).** Before the runtime reads its state, init loads the eMMC/RTC modules and mounts `userdata` on `/var/lib/spellbound` (`nosuid,nodev,noexec,noatime,errors=remount-ro`). It mounts only when the superblock carries that label. Init never formats.
- **BLE.** The pairing key is generated once and stored with mode 0600 (`companion pairing-key [--rotate]`). The autostart now loads the Broadcom BT and crown drivers from the read-only stock `vendor_dlkm` and starts the BLE companion link with the stored key.
  - The key was moved to the Pixel 10 app with `adb shell input text` straight from the console reader. It never went through chat or log files.
  - A first attempt lost keystrokes to the Autofill popup, which had window focus. That key was rotated.
- **Clock.** The PMIC RTC rejects writes; it stayed at 1972. Like Android, SpellboundOS stores the wall-clock offset from the RTC (`clock/rtc_offset.json`) on every companion sync and applies it at boot.
- **Verified from flash** (v24 on `boot_b`, hash `335629b2…`):
  - correct time immediately at boot (`restored … from rtc+offset`, within 282 ms of the phone);
  - the Pixel 10 reconnected automatically with an authenticated v3 session about 1 s after BLE started;
  - the key and state persisted across reboots.
- **Restore to Wear OS** now also needs `fastboot -w` (`docs/PERSISTENT_INSTALL_MANIFEST.md`).

## 2026-12-10 (late night) — Automatic heart rate

- **Why not the stock sensor.** The stock USF HeartRate sensor emits no samples under SpellboundOS. `pixel-watch3/hr_monitor.go` therefore reuses the PPG pulse estimator validated for Gate D.
- **Schedule.** After the autostart, a 45 s window streams the raw PPG, then repeats every 5 minutes. The LEDs are off in between, to save battery as Wear OS does at rest.
- **Acceptance.** A window counts only with at least 3 estimates above quality 0.4, and the median is used. Off the wrist, nothing is reported.
- **Reporting.** The value feeds the SensorManager and stays valid for 6 minutes, so it reaches the watch face and the BLE telemetry.
- **Pauses.** The monitor stops while a `diag field-test` runs, or while the user's HR toggle is off.
- **Status.** `sensors hr` shows the last value, window count and misses.
- **Verified from flash** (v25 on `boot_b`, hash `4828a671…`): off the cradle and on the wrist, the Pixel 10 app showed 58 bpm with no console attached.
- **Steps are not live yet.** The stock step counter also emits nothing under SpellboundOS, so the app shows "—" for steps.

## 2026-12-10 (night) — Steps from the sensor hub's step counter

- **Why steps showed "—".** The USF Step Counter works; it was only subscribed during the 45 s heart-rate windows, and it counts only while subscribed.
- **One fitness session.** `pixel-watch3/fitness_service.go` keeps one USF session open. The Step Counter is subscribed continuously; it is the hub's low-power algorithm, with no LEDs. The PPG is added for the heart-rate window every 5 minutes. `/dev/nanohub` is a single channel, and request IDs restart per session, so `diag nanohub-usf` and the field test take the session over (`usfAcquireExclusive`) and the service yields.
- **Daily total.** The hub counter restarts with every subscription and every boot. The first value after a subscription is only a baseline, and implausible jumps are ignored. The total is kept at `/var/lib/spellbound/steps/today.json` and reset at local midnight; without a valid clock, the current day is kept.
- **Bug found on hardware.** `request()` dropped sample frames that arrived while it waited for a reply, so the counter's baseline was lost. Long-lived sessions now queue them.
- **Heart rate on the cradle.** The PPG produced false pulses on the charging cradle (100 and 50 bpm, from a stepping channel). As on Wear OS, no window now runs on USB power (`power_supply/usb/online`). Each window's per-channel PPG statistics are kept in `fitness/hr_windows.log` on userdata, readable with `sensors hr-log` after a reboot, since the console does not return after unplugging the cradle.
- **Verified from flash:**
  - v26: walking off the cradle, the watch counted 157 steps against 157 counted by the owner, and the total survived a reboot;
  - v27 (hash `4d26a1c4…`): on the cradle, heart-rate windows are skipped and the 157 steps are restored at boot.

## 2026-12-10 (night) — Battery charging under SpellboundOS

- **Symptom.** On the cradle the battery went from 89% to 85% instead of charging. The USB supply was online, drawing about 125 mA, but `sw5100_bms` reported "Not charging", 0 mA, `bat_chg_status=0x80`.
- **Cause.** The stock charging policy `google-charger.ko` was not loaded. Its dependencies (`gvotable`, `google-bms`, `logbuffer`) and the PM5100 `qpnp-smblite-main` charger driver already were. Without its votes the charger stays disabled.
- **Fix.** Loaded from the read-only stock `vendor_dlkm`, the module votes `disable_charging=0` with a 200 mA current limit, and charging starts at once. The autostart now loads it in the `insmod-vendor` step, after `h5-sensors` mounts `vendor_dlkm`.
  - A first attempt placed it before that mount, and it silently loaded nothing.
  - `diag insmod-vendor` now returns an error when nothing loads or a module fails, so the autostart log shows it.
- **Verified from flash** (v28 on `boot_b`, hash `bd520f92…`): `Charging` at boot. Over 10 minutes on a PC USB port, the current tapered from 150 to 92 mA once the voltage reached the 4.48 V float, in CV.
- **Not verified yet.** The reported capacity stayed at 89% during the test, and `charge_counter` reads 0. Charging over a wall charger (DCP) is not verified yet.

## 2026-12-10 (late night) — Suspend bring-up: first measurements

- **New tools** (RAM-tested as gate-e-v29; not flashed, `boot_b` stays on v28):
  - `power suspend-test <s>` arms the RTC alarm, writes `mem` to `/sys/power/state`, and reports:
    - how long the SoC slept (boottime minus monotonic);
    - the wake reason, from `/sys/kernel/wakeup_reasons`;
    - the kernel's `suspend_stats`.
  - `--unplugged <cycles>` waits for the cable to be removed and logs each cycle.
  - A battery log is written every 5 minutes to `/var/lib/spellbound/power/battery.log` (`power log`), so drain off the cradle can be read after a reboot.
  - `diag sysfs` gives up on blocking reads after 3 s, and refuses `/sys/power/wakeup_count`: reading it blocks while wakeup events are pending, and it hung the console once.
- **Kernel support present:** `mem_sleep` is `[deep]`; the RTC `wakealarm`, `suspend_stats` and `wakeup_reasons` are available.
- **Result:** no suspend yet. Every attempt, on the cradle and off it, aborted in the `prepare` step:
  `Device 4e00000.dwc3 not prepared for power transition: code -16`.
  The USB controller stays busy even with the cable removed. It probably never learns that VBUS has gone: the stock `google-extcon-shim.ko` is not loaded, and the gadget stays configured.
- **Awake drain** with the screen off and no USB: 57–96 mA. That is far too much for a full day, so working suspend is the next step.
- **Owner observation** (off the cradle, during the test): the crown, side button and double tap wake the screen, which turns off again after about 20 s. The phone stayed connected over BLE.
- **Next:**
  1. Make `dwc3` release when unplugged: load `google-extcon-shim`, or detach the USB gadget (UDC) when VBUS drops.
  2. Repeat the unplugged cycles.
  3. Check wake by RTC alarm, button and BLE, and that the display comes back on resume.
  4. Only then enable `auto_suspend` by default, with an RTC wake for the heart-rate windows.

## 2026-12-11 — Suspend works; BLE wakes the watch

- **Overnight baseline** (v29, from the battery log): 51–73 mA, mean 58 mA, with the SoC never asleep; empty about 6 h after unplugging. The battery percentage stayed at 98% down to 2.97 V: the gauge only updates at boot (`charge_counter` and `charge_full` read 0).
- **Suspend blockers fixed:**
  - `4e00000.dwc3` (-16, `peripheral mode still active`): our extcon shim always reports the cable as connected. The port role now follows the charger through `/sys/bus/platform/devices/4e00000.hsusb/mode` (`usb_power.go`).
  - `4a94000.qcom,qup_uart` (-16, `Active userspace vote`): the Bluetooth UART was pinned with `power/control=on`. It is released only around suspend (`bt_suspend.go`).
- **CPU:** `qcom-cpufreq-hw.ko` is now loaded, with `schedutil` (614 MHz idle; its default governor pinned 1.7 GHz).
- **Timed wakes** (`sleep_schedule.go`): the RTC is armed for the next alarm, timer or heart-rate window, at most 5 min ahead. Timed wakes keep the screen dark. The heart-rate schedule uses boot time and holds a wake lock during the window.
- **BLE wake:** the stock `hci_setup_low_power_mode` command (0xFC27) is sent to the controller, and the `nitrous` LPM is enabled once with its device pinned `on`. Do not toggle the LPM around suspend: disabling it leaves `DEV_WAKE` low and the controller stops answering.
- **Tested on the cradle with USB switched off in software** (v34, RAM boot; `power sleep-test <s>`): wakes by `bt_host_wake`, four of four test notifications turned the screen on, no BLE disconnect. The other wake sources seen there (`wdog-bark`, `usbin-icl-change`, `qbg-sdam`) are charger or gauge interrupts.
- **Not verified yet:** off the cradle — button/touch/crown wake, display after resume, heart rate with auto sleep, real drain, USB console after a physical replug. v34 is not flashed; `boot_b` stays on v28.

## 2026-12-11 (afternoon) — Suspend gate closed: boot votes released, verified off the cradle

- **Suspending saved almost nothing.** Worn with v34, the watch died after about 3 h. It was suspended 74% of the time between 08:45 and 11:25, yet the voltage fell from 3.81 V to 3.40 V in 175 min, against 160 min the night before with no suspend at all.
- **Cause: boot votes never released.** The kernel keeps every clock and bus the bootloader left on until all their consumers have a driver (`sync_state`). SpellboundOS loads only what it uses, so `gcc`, the interconnects and several GDSCs stayed at `state_synced=0`. 48 clocks were still on at suspend, including the USB controller, eMMC, a UART, I²C and two PLLs.
- **Fix** (`sync_state.go`): after bring-up the autostart runs `power sync-state apply all`. Off the cradle, 18 clocks remain at suspend, all active-only or voting 0 Hz, and the USB PHY powers down. `soc:psci` is left held: releasing it made every suspend end at once on the `mpm` interrupt.
- **On the cradle the oscillator stays on** whatever we do: the charger driver holds the PHY's `dpdm` regulator while VBUS is present.
- **Shorter wakes:** after a gauge (`qbg-sdam`) or sensor-hub (`autobahn-irq`) wake the watch sleeps again after 0.5 s instead of 2 s. The gauge driver enables its wake unconditionally.
- **`auto_suspend` is now on by default**; it stays inhibited on external power.
- **Crown:** rotation no longer does anything in the UI (the owner found it far too sensitive; half a turn took 70% off the brightness). Lists scroll with a swipe up or down, and on the settings screen the same swipe changes the brightness by 10%.
- **Diagnostics** (RAM only): `diag debugfs`, `diag sleep-stats`, `diag suspend-debug` (the kernel lists clocks and regulators left on at each suspend), `diag sysfs <path> [offset]`, `power sync-state`. Battery log lines now carry the SoC sleep counters.
- **Owner check off the cradle** (v38, RAM boot, about 9 min): the notification arrived at once, steps were counted and the screen came back. The log shows wakes from suspend by touch, gauge and sensor hub; the USB console returned by itself on replug; two heart-rate windows, no misses. The morning run had also shown RTC, side-button, crown and Bluetooth wakes.
- **Bluetooth wake with the votes released** (v41, on the cradle with USB off in software): three of three test notifications woke the watch from suspend (`bt_host_wake`) within about a second.
- **Awake current** off the cradle read 34 and 25 mA, against 53–65 mA in the morning. Only two samples; the drain over a long run is not measured yet.
- **Not reached yet: SoC deep sleep** (`vlow` count 0). The RPM is told it may stop the oscillator only when the CPU cluster power domain turns off (`rpm_smd_power_cb` in `rpm-smd.c`), which needs `soc:psci` released. Likely reason for the instant wake: that happens before `system_state` is `SYSTEM_SUSPEND`, so `msm_mpm_timer_write` programs the next timer tick as the wake time. Not verified. Next experiment: `soc:psci` released and `freeze` (s2idle) instead of `mem`.
- **Not re-tested** with the boot votes released: speaker and GNSS.

## 2026-12-11 (later) — Deep idle the way stock does it (s2idle); v42 on boot_b

- **Stock suspends with s2idle:** its post-boot script in `vendor.img` writes `s2idle` to `/sys/power/mem_sleep`. We were using the kernel default, `deep`.
- **`deep_idle.go`:** the autostart step `power deep-idle boot` selects s2idle and only then releases `soc:psci`, the CPU cluster power domain. The instant wake seen with `deep` does not happen.
- **Safety net:** a marker file on userdata exists during every suspend (the kernel syncs disks before suspending). If a boot finds it, and the battery was not flat (≥ 3450 mV), deep idle stays off until `power deep-idle on`. So a forced reboot during sleep also turns it off. `power deep-idle off` disables it by hand.
- **Bench** (v42, RAM boot, on the cradle with USB off in software): wakes by RTC alarm (2 of 2), battery gauge and Bluetooth. The `apss` sleep counter now climbs by thousands in a few minutes.
- **Flashed to `boot_b`** with the owner's approval. On-device SHA-256 `dcf655ee…` equals the image followed by the stock tail. Booted from flash: autostart complete, Bluetooth authenticated, deep idle on.
- **Not verified yet:** `vlow` (only possible off the cradle), wake by button, crown and touch in s2idle, and battery drain. The owner tests this on the wrist next.

## 2026-12-11 (evening) — Wrist test of v42 read from the battery log; v43 adds `power log all`

- **Test:** v42 from `boot_b`, unplugged 14:32–18:46 (4 h 14 min), worn, screen mostly off, heart-rate windows on, phone connected. Read over the USB console (`/dev/ttyACM0`, one persistent open, `help` first).
- **Suspend holds up:** 225 suspends, no failure after the cable came off, asleep 63% of the time (157 of 250 min). Wakes seen in s2idle: side button (4), touch (`NVT-ts`, 1), RTC alarm (34), sensor hub `autobahn-irq` (143), gauge `qbg-sdam` (6), and 36 with no resolved source (only `17 mpm`; most likely Bluetooth, not confirmed). **Crown wake not seen** (not necessarily tried).
- **Drain:** about 16 mA on average (estimate: the voltage fell from 4327 to 4142 mV; the same fall took 62 min at the constant 58 mA of last night's run without suspend, `battery.log`, boot at 22:40). The gauge still counts no charge, so this is not a measurement. At that rate the battery would last roughly 20 h.
- **Where the awake time goes** (254 min, from the time between wakes minus the sleep): heart-rate windows 32 min (RTC wakes, 34 × 54 s; 45 s PPG window every 5 min with the AP awake streaming the samples under a wake lock), side-button wakes 23 min (the owner using the watch), unresolved wakes 20 min (about 35 s each when the screen came on, 4 s otherwise), sensor-hub wakes 15 min (143 × about 4 s). So the sensor-hub bursts that looked costly are minor; the PPG window is the largest single item.
- **Deep sleep still not reached:** `vlow=0/0s` after 4 h off the cradle with `soc:psci` released and s2idle. All suspend time counts as `vmin` (equal to the `asleep` time). Something still holds the oscillator.
- **v43** (RAM boot, `boot_b` stays on v42): `power log all` also prints `battery.log.1` (`power log` showed only the file after the last rotation, here from 17:40), and each wake line now says how long the SoC was awake before it (`woke after 1s (awake 3.98s before): …`).
- **Next:**
  1. Heart-rate window without the AP awake: let the hub batch the PPG samples and wake the AP once at the end. Needs the USF batching parameters and the hub FIFO size.
  2. Cheaper policy: no window when the PPG says the watch is off the wrist (the 18:37 window found nothing and still cost 45 s), longer interval when the wrist is moving (the 148 and 151 bpm readings have q below 0.5).
  3. Find what holds the oscillator (`vlow`), then the 36 unresolved wakes.

## 2026-12-11 (night) — Heart-rate window without the processor awake (v46, RAM boot)

- **Found the batching knob.** The stock USF client (`libusf.so`, `UsfApiImpl::StartSampling(type, name, long long, long long, mode, …)`) and `UsfSampleReporter::Reconfig` read two 64-bit fields of the request: slot 1 (period, already sent) and slot 2. `diag usf-batch <slot> <s> <duration>` starts the PPG with a 64-bit value in a slot and prints when the frames arrive. Reference: 5 samples every 200 ms (25 Hz, stamps 40 ms apart). Slot 2 = 1 s: one flush per second; 2 s: one per 2 s; 10 s and 60 s: one per 3.78 s. So slot 2 is the **maximum report latency**, and the hub FIFO holds 95 samples (3.8 s at 25 Hz), which caps the batch.
- **Window now sleeps** (`fitness_service.go`, `hr_monitor.go`): the PPG is started with slot 2 = 30 s (falls back to the stock request if refused), the window holds no wake lock, and the RTC is armed for its end (`hrEndAt`, `hrWindowDues`). Samples are timed with the hub stamps (`addStamped`); the arrival time of a burst says nothing, and a stamp jump or step back starts a new time base. A test checks that 95-sample bursts give the same pulse and 25 Hz rate as streaming.
- **Shorter wakes** (`power.go`): after a timed wake the power manager steps every 100 ms instead of 1 s while the grace runs, so a sensor-data wake stays up about 0.75 s (was 1.0 s) and a background wake 2.3 s (was 3.0 s).
- **Bench** (v45/v46, on the cradle with USB off in software, `sensors hr-window 45 force` then `power sleep-test 150`): the hub's flushes wake the suspended watch (`autobahn-irq` every ~3.8 s), the window ends with 1047–1092 samples (a full window is 1125; the last burst is still in the FIFO when the PPG is stopped), and the watch slept about 80% of the window instead of none. `wdog-bark` and `usbin-*` wakes in these logs come from the cradle's charger.
- **Not verified yet:** the pulse accuracy on the wrist with the bursts (the cradle gives no pulse), and the real drain. The estimate for the gain is about 2–3 mA of the 16 mA average. A bigger one is the sleep floor: `vlow` is still 0, and by the same arithmetic the suspended watch draws around 9 mA, which is more than the heart-rate windows ever cost.
- **Still polling:** `nanohubUSF.receiveRaw` reads a non-blocking descriptor every 15 ms whenever the watch is awake. Whether `/dev/nanohub` supports `poll` is untested.

## 2026-12-11 (late evening) — Wrist test of v46 and what it showed; v48 (RAM boot)

- **Test:** v46 from RAM, unplugged 20:24–20:54 (30 min), worn, phone connected. Read over the USB console.
- **Pulse:** four windows on the wrist, 59 (q 0.48), 60 (0.50), 58 (0.54) and 70 bpm (0.86, right after the owner used the watch); 1056–1105 samples each (a full window is 1125). The quality is in the same range as v42's daytime windows (0.47 at 18:42). There is no reference measurement, so accuracy is still not checked, but the batched bursts did not break the estimator.
- **Sleep:** 53 wakes in the 30 min, 45 of them `autobahn-irq` (the hub's flushes), 3 RTC, 3 with no source named (one was the notification), 1 touch, 1 gauge. Asleep 80% of the time (22 min 50 s of 28 min 24 s). The gauge voltage fell 4441 → 4409 mV, too short a run to turn into a drain figure.
- **Bug 1, the window end was reported late** (one 8 minutes late; `hr-log` stamps are the time of the report, not of the window): the hub never answers `StopSampling`, so each of the three stops (PPG, controller, off-body detect) waited its full 2.5 s. With no wake lock that is 7.5 s of work, and the watch went back to sleep halfway, so the stop finished over the next few wakes. The bench on v47 printed `stop of sampling 31 took 2.514s (USF request 9: connection timed out)` three times. Until v45 the window's wake lock hid this.
- **Bug 2, the short wake never applied:** the battery log writes the wake reason over several lines (`woke after …: 17 mpm`, then `146 autobahn-irq` below it). `mpm` is the parent interrupt controller and is listed on every wake from deep idle, and `wakeGrace` took it for a non-data source, so the 0.5 s grace for `autobahn-irq`/`qbg-sdam` was never used: the 45 hub wakes stayed up 2.2 s each (100 s of the 30 min). This also means the earlier count of "36 wakes with only `17 mpm`" counted every wake, not the unresolved ones; the unresolved ones are those with no line below.
- **v48:** `stop` waits 150 ms (`requestWithin`), a missing reply is not an error; `wakeGrace` skips the `mpm` line; a 5 s wake lock covers the closing of a window; a running window whose end has passed makes the RTC wake the watch in 5 s (`hrWindowDues`), instead of being left out. New tests for each.
- **Bench v48** (on the cradle): awake, the window ends 45.001 s after its start and stopping takes 488 ms (was 7.5 s). With `power sleep-test 150`, it ended 45.014 s after its start, at a hub wake, and was reported at once. The grace itself can only be seen off the cradle.
- **Next:** wrist test of v48 (look at the `awake … before` of the `autobahn-irq` wakes, expected under 1 s, and at the time between the window start and its `hr-log` line), then the drain over a longer run. Still open: `vlow` stays 0, the crown wake, and `poll` instead of the 15 ms read loop.

## 2026-12-11 (late night) — Roadmap, README and progress brought up to date; v48 ready for the wrist

- **Docs:** `docs/IMPLEMENTATION_ROADMAP.md` now has a gate table (A–E and the suspend gate all closed) and an open-work list, and its M7, M8, M10, M11 and M12 rows match what was measured: speaker audible, steps and pulse live on the hub, GNSS fix outdoors, Gate E done from the host on `boot_b` and `userdata`, battery life still being optimized (M12 is `PARTIAL` now). The root `README.md` status paragraph says the same.
- **Pushed:** `fedc8c2` is on `pixel-watch3-bringup` and `main` (fast-forward, owner's identity).
- **Owner decisions:** the next test is the wrist test of v48 (RAM boot, 30–60 min, no reboot). The owner authorized the flash of `gate-e-v48-boot.img` (`2d25c941…`) to `boot_b` after that test comes out well; the same flow as v42 (RAM test, flash, check the on-device `part-hash`). The multi-hour drain run needs no exercise: the watch can be worn normally or lie on a desk off the cradle, and the log is kept on `userdata`.

## 2026-12-11 (night) — Wake the screen when the wrist is raised (v49, RAM only, not yet tried)

- **Owner request:** the screen must wake on a wrist rotation, a core feature.
- **What the hub has:** the 37 USF sensors of the Cortex-M33 (list in `build/pixel-watch3/local-diagnostics/gate-d-hr-audio-live.log`) include `TiltToWake` (type 43), `GazeSensor` (62), `RaiseToTalk` (64), `On desk` (60) and `One Handed Gestures` (80). The stock stack uses `TiltToWake`, so the detector runs in the hub at no cost to the SoC. The old `detectWristRaise` over IIO accelerometer files does nothing on this hardware (no IIO).
- **v49 (`gate-e-v49-boot.img`, `5c04203c…`, RAM boot only):** `wrist_wake.go` and the fitness session subscribe to `TiltToWake` (reporting mode 2, then 3 if refused; never continuous). An event calls `SensorManager.WristRaised`, which counts it, wakes the screen through the power manager and publishes `wrist_raise` on the bus. Toggle: `sensors set imu on|off`; status: `sensors wrist`.
- **Unknown, to read from the first wrist run:** the event payload. Until it is known the first 100 events per boot are written raw to the battery log (`wrist raise event: stamp=… words=[…] wake=…`), a first word of 0 is treated as "lowered", repeats within 0.7 s are dropped, and a detector that reports more than 20 events in 10 s is switched off for 10 minutes so a wrong mode cannot keep the SoC awake.
- **To check:** does the hub wake the suspended SoC for the event (`autobahn-irq`)? Does the screen come up fast enough (the data-wake grace is 0.5 s)? Does lowering the wrist also send an event? How often does it fire during normal wear, and what does it cost?
- **Release plan:** the owner's flash approval covers `gate-e-v48-boot.img`. v49 stays a RAM image until it has been tried on the wrist and the owner approves flashing it.

## 2026-12-11 (late night) — v48 on the wrist: windows on time, short wakes; v48 flashed to `boot_b`

- **Test:** v48 from RAM, unplugged 21:29–22:02 (33 min), worn, phone connected, read over the console afterwards.
- **Windows:** seven in a row, every 5 min, each reported 45–46 s after its start (the old code reported minutes late). Pulse 58, 68, 59, 58, 58, 59 and 66 bpm, q 0.43–0.88, 1049–1088 samples. Frames after the stop (`stray_frames`) are about 6 per window: the last burst still in the hub FIFO.
- **Wakes:** 68 in 33 min, 57 of them `autobahn-irq`. 50 of those 57 stayed up 0.7–0.8 s (was 2.2 s on v46); the longer ones are the owner using the watch. Asleep 1713 s of 1980 s (86%) over the whole run, window time included. Only 3 wakes had no source named.
- **Not decided by this run:** drain. The voltage read 4423 → 4414 mV over the last 25 min, too flat to turn into a current. `vlow` is still 0.
- **Flash (owner approval, v48 only):** device checks `product=sol`, serial, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`, then `fastboot flash boot_b gate-e-v48-boot.img` (`2d25c941…`, 35,426,304 bytes, larger than v42, so the rest of the partition is still the stock tail). On-device `diag part-hash boot_b` = `6ea7ccc3160629d27fb7f42717d70ab9633a441fbacafc1aa10979fa71dbcbc1`, equal to the image followed by the stock tail. Booted from flash: bring-up complete, 11 services, deep idle on (`[s2idle]`, domain released), step total 2558 kept. Backups and the restore path are unchanged.

## 2026-12-11 (late night) — Wrist raise on the wrist: tilt plus gaze (v50); screen off after 5 s (v51)

- **v49 on the wrist** (owner): the screen woke, also after 6 min of suspension, but on the smallest movement. The raw events (`wrist raise event`) are a float: 1.0 on a raise, 0.0 about 1–2 s later when the wrist goes back (only some of the time).
- **What the stock firmware has** (`mcu_luna_evt1_5.bin` in `/vendor/apex/com.google.pixelwatchambient.apex`, strings only): next to `TiltToWake` (accelerometer, `tilt_to_wake_algorithm.cc`) there is a second stage, `ttw_wrapper_ml.cc` ("[TTW]: Gaze ON Threshold", "Ambient Gaze ON"), a gaze nanoapp and the USF sensor `GazeSensor` (type 62). Also `OnDesk` (60) and `Low latency off body detect` (50). The Wear OS side that combines them was not read.
- **v50 (RAM):** subscribes to both. A gaze report lights the screen; a tilt alone holds the SoC awake for 3 s (wake lock) waiting for it, and lights the screen only if the gaze sensor was not subscribed. `sensors wrist policy tilt` brings back the v49 rule.
- **v50 on the wrist** (owner, 22:35–22:38): gesticulating, no wake; gesticulating with a wrist rotation, wake; tapping the table, no wake; walking with wide arm swings, wake; a twist to look at the watch, wake. The log has 14 gaze and 6 tilt events, and no event at all while tapping or gesticulating. Every tilt event came together with a gaze event (same hub stamp or up to 0.5 s after it) and 8 gaze events came alone, so this run cannot say whether the gaze stage filters out anything the tilt stage lets through. What it shows is the behaviour the owner wanted in the cases tried. A day of wear (false wakes per hour) is still to be read.
- **Screen timeouts:** the owner asked for the screen off after 5 s, not 20–30. Stored config on the watch set with `config set dim_sec 3`, `off_sec 5`, `suspend_sec 20` (it was 10/20/35; the stored file wins over the defaults). Code defaults and the `normal` power profile are 3/5/20 as well (v51); the tests that assumed 25 s idle now use 10 s.
- **v51 (`gate-e-v51-boot.img`, `f08cf738…`, RAM-tested):** v50 plus the new defaults. Flash to `boot_b` needs the owner's approval (the earlier one covered v48 only).
- **Flash (owner approval, v51 only):** same device checks as for v48 (`product=sol`, serial, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`), then `fastboot flash boot_b gate-e-v51-boot.img` (`f08cf738…`). On-device `diag part-hash boot_b` = `de979ba037906944d4d140fcdeb4937a61fa46a101c563859bed2caddfb43e67`, equal to the image followed by the stock tail. Booted from flash: 11 services, deep idle on, `sensors wrist` shows both sensors on (mode 2), stored timeouts 3/5/20 s. Restore path unchanged.


## 2026-12-11 (night) — Security, privacy and robustness audit (host-side, nothing flashed)

- **Owner request:** hunt bugs, vulnerabilities, attack surface, privacy leaks and denial-of-service problems before the UI work. Full report: `docs/SECURITY_AUDIT_2026-12-11.md`.
- **Method:** read the BLE link, companion dispatcher, console, storage and network paths; `go vet`; full suite under `-race` (passes, also `-tags devnet`); `govulncheck`; a one-minute fuzz of the new `FuzzBLEServerInput` (1.1 M executions, no crash).
- **Dependencies:** Go 1.27.4 had four reachable standard-library vulnerabilities (`net/http`, `encoding/json`), fixed in 1.27.5, which is now the build toolchain (`REPOSITORY_AUDIT.md`, SBOM updated). `x/crypto` v0.61.0, `x/sys` v0.51.0, `x/term` v0.49.0 clear 20 more advisories. `govulncheck`: none left.
- **BLE (reachable by a stranger in range):** L2CAP reassembly is bounded; a peer that does not authenticate within 30 s, or sends 5 bad packets, is disconnected; a second central cannot displace the paired phone. An authenticated phone is never dropped by these rules.
- **Crash isolation:** nothing recovered panics, so any one would have rebooted the watch (the init is PID 1). `executeService` and the BLE packet handlers now recover; the secure-link dispatcher cannot leave `stateMu` locked.
- **USB console:** the flashed image gives a root shell to any USB host, including the pairing key. Added an opt-in passphrase lock (`console pin set <passphrase>`, Argon2id, shared lockout). **Off by default**, so the console works as before until the owner sets one.
- **Smaller fixes:** at most 4 chunked transfers at once; notification rate limit (burst 60, 2/s); IPC directory 0700 and 16 clients; companion time limited to 2025–2100; relay dials refused off loopback in production at the dial site.
- **Found, not changed (needs the owner):** the Bluetooth address is the same on every unit (`02:53:42:57:03:01`) and advertised with a fixed UUID and name, so a wearer can be recognised and followed. The phone reconnects by saved address, so a fix needs a coordinated companion change and a hardware test. Also: the unlocked bootloader and plain `userdata` mean physical possession exposes the pairing key, the NIP-46 secret, cached notifications and health data. `THREAT_MODEL.md` corrected (it claimed an encrypted vault protected a stolen watch) and extended with classes 19–23.
- **Not done:** no new image built or flashed; the Android interoperability tests were not rerun (the wire protocol is unchanged, the end-to-end HCI test passes).

## 2026-12-12 — Per-watch Bluetooth address and a first-boot question for the console passphrase (host-side, nothing flashed)

- **Owner request:** give every watch its own random Bluetooth address, and offer to set the console passphrase at first boot, optionally.
- **Address (`ble_address.go`):** drawn once with `crypto/rand` (locally administered unicast, so it never poses as an IEEE-assigned public address), stored at `ble/addr` (0600) beside `ble/psk`, written to the BCM4381 with the existing vendor command. A missing or damaged record is redrawn; `companion ble-address [--rotate]`, and `companion ble-start --addr`. It stays fixed per watch because the companion reconnects by saved address; a rotating address would need the app to scan for the service UUID. The phone must be paired again once: the scan screen already fills the address, only the key is pasted again.
- **First-boot question (`ui_setup.go`, `console_lock.go`):** the watch has no keyboard, so PROTECT draws a random passphrase (25-character alphabet without look-alikes, 12 characters, about 55 bits), shows it up to 3 minutes with the screen held lit, and stores the Argon2id hash only after two taps on "I WROTE IT DOWN" (a touch that merely wakes the screen cannot lose it). SKIP leaves the console open; the side button postpones without recording an answer; a passphrase on screen is not discarded by the side button. Asked only when `userdata` is mounted (otherwise the answer would be lost and asked on every boot). `console setup` asks again. Layout is shared by drawing and hit testing; checked inside the circle at 456 and 408 px.
- **Tests:** `ble_address_test.go`, `ui_setup_test.go` (flow, geometry, drawing/tap coupling, expiry, stray input). Full suite under `-race` and `-tags devnet` pass.
- **Not done:** no image built for the watch or flashed; the question and the new address have not been seen on the hardware yet.
- **Candidate image:** `build/pixel-watch3/gate-e-v52-boot.img`, 35,426,304 bytes, SHA-256 `cbd67365925a75c36ee2a153a32c8ec4e2430bf8a3266c964224c5ff76de906c` (v51 plus everything from the audit, the per-watch address and the first-boot question; built with Go 1.27.5). Not RAM-tested yet. A RAM boot already writes `ble/addr` to `userdata`, so the phone has to be paired again after it, and again if the watch then goes back to v51 (v51 uses the old fixed address); flashing v52 after a good RAM test makes it a single re-pairing.

## 2026-12-12 — Native UI overhaul: design system, navigation, Quick Settings, Settings (host-side, nothing flashed)

- **Owner request:** replace the bitmap UI with a native design system and a new navigation model (watch face, Quick Settings shade from the top, notification centre from the bottom, tiles, launcher), a real Settings app, an accent picker (default Outkast orange `#FF7A18`), crown rehabilitation, scrolling and animation engines, accessibility, a screenshot gallery and regression tests. Work is on branch `ui/native-design-system`, in small commits (`dbe8eca` design system, `0008cb1` interaction layer, `02514d3` shell, then display/input and shell fixes).
- **What exists now** (`pixel-watch3/ui_*.go`): immutable theme tokens with 16 accent presets and a hue slider, Inter 4.0 subset in four weights with the 5×7 font as fallback, an anti-aliased painter with circular clipping, a vector icon set, components that share one rectangle for drawing and hit-testing, a layered compositor, a gesture arena over continuous pointer events (`down/move/up`), fling/rubber-band scrolling, a monotonic-clock animator that honours reduced motion, and a central navigation controller. Details in `docs/UI_DESIGN_SYSTEM.md`, `UI_NAVIGATION.md`, `UI_GESTURES.md`, `UI_THEME.md`, `UI_ACCESSIBILITY.md`, `UI_PERFORMANCE.md`, `UI_TEST_MATRIX.md`.
- **Quick Settings** toggles read their state back from the service they control (haptics, Do Not Disturb, auto-brightness, battery saver, auto sleep, GPS, touch lock, flashlight, power with confirmation). Pending, unavailable and error states exist and are never colour-only. A brightness slider replaces swipe-brightness; battery saver caps it without overwriting the stored value.
- **Settings** pages only for real features: display, appearance, sound, notifications and SpellboundFx, battery, buttons & crown, tiles, location/sensors, storage, privacy, about. Theme fields in the config are versioned and migrate; invalid or newer values fall back to defaults. English and Italian string tables.
- **Notifications:** the centre keeps Nostr zap/like/comment semantics; NIP-57 verification and de-duplication code is unchanged. Do Not Disturb keeps alerts but silences wake, buzz and overlay. Swipe or Dismiss removes a card; Clear all asks first. `RemoveAlert` and `ClearAlerts` were added to storage.
- **Crown:** rotation is **off by default** (it was far too sensitive). When the owner enables Low/Normal/High it only scrolls the list under it, with a dead zone, direction-change reset and per-event and per-second caps. It never changes brightness or navigates. The numbers are guesses and **have not been tried on a wrist**.
- **Buttons:** side/power = back, long = Home; crown press = Home, from Home the launcher. Touch lock is unlocked by a long button press and cleared when the screen turns off. The flashlight screen holds full brightness (never written to the stored config), restores it on every way out, and turns itself off after five minutes.
- **Bugs found and fixed on the way:** the new always-on face was brighter (peak 155/255) than the project's 35 % always-on policy and redrew on every heart-rate tick (caught by `TestAlwaysOnDimStateIsDarkAndHidesChrome` and `TestRunLoopIsQuietInTheAlwaysOnState`; now capped with `dimColorForAOD` and quiet); `FillRoundRect` drew only half of a full circle (visible as half-moon swatches and toggles); two data races found by the new concurrency test (power cache read outside the lock, live scroll state read while painting; scenes now carry a frozen scroll position); a synchronous-mode fling that stopped dead where it was released.
- **Performance (host, amd64, not the watch):** `Canvas.Clear` 300 µs → 17 µs; the three display backends reuse one conversion buffer, so a Home frame produces 54 KB of garbage instead of 887 KB; Home renders in 0.9 ms (was 2.4 ms). The frame loop draws nothing while the screen is off (tested). The arm64 binary grew from 12.1 MB to 13.6 MB (fonts, `x/image`, the UI itself). Estimates for the A53 are in `docs/UI_PERFORMANCE.md` and are labelled as guesses.
- **Removed:** the old bitmap renderers (`ui_legacy.go`), two tests of them and the baseline capture test. The baseline PNGs and numbers stay in `docs/ui/baseline`. The first-boot console-passphrase screen (`ui_setup.go`) keeps its older look on purpose: it handles a secret and its tests pass unchanged.
- **Tools:** `input inject down|move|up <x> <y>` and `drag <x0> <y0> <x1> <y1> [ms]` inject a full pointer lifecycle; `ui status|screen|render` still work. Gallery: `docs/ui/gallery/{456,408}` (43 screenshots each, generated by `TestUIGallery`). `docs/SBOM.json` regenerated (adds `x/image`, `x/text`, the Inter subset under OFL-1.1).
- **Verification:** `go vet`, `go test ./...`, `go test -tags devnet ./...` and `go test -race ./...` pass (260 tests in the main package); `GOARCH=arm64` vet and build pass. Screenshots reviewed at both sizes.
- **Not done / not verified:** no image was built for the watch and nothing was flashed or RAM-booted, so none of this has been seen on the OLED or touched with a finger. Not implemented because the hardware path does not exist yet: Bluetooth toggle, wrist-raise and always-on-display switches, sound volume, find-my-phone. Kerning is not applied. Shade and notification centre open only by edge swipe (no button). Painting repaints the whole frame; damage rectangles and a glyph cache are the next performance steps. The Android companion was not re-run against the new shell.
- **Next work:** (1) with the owner's approval, build a candidate image from this branch and RAM-boot it (the known-good boot image and its SHA-256 stay untouched; the v52 candidate is also still untried); (2) on the wrist: edge-zone and fling feel, crown profiles, frame rate of the shade; (3) only then consider flashing, which needs the owner's explicit approval.

## 2026-12-12 — Heart-rate sensor stops searching when there is no wrist (v54 candidate, RAM-booted on the cradle)

- **Owner report:** the watch spent the whole night with the rear sensor lit, looking for a wrist. Wanted: if no wrist is found within 5 s, switch the sensor off and rest; as soon as a motion sensor fires, start the heart-rate sensor again.
- **What the watch log shows** (`sensors hr` and `sensors hr-log` over the console, read 07:2x, v51 on `boot_b`, watch off the wrist all night by the owner's account): 93 windows since boot, 69 of them misses, and in the log one 45 s window every 5 min from 01:37 to 07:17 (69 lines), the LEDs on for each. Worse, 16 of those 69 windows reported a **phantom pulse of 50 or 100 bpm** (q 0.41–0.71) that went to the sensor manager as a measurement. The estimator picked channel 0 or 4 in almost all of them; the per-channel spread of those two jumps from about 45 counts to 1000–5000 in many windows (the cause is not established; room light or contact are the guesses). The old plan only skipped the charger. The roadmap item "no window when the PPG says the watch is off the wrist" (2026-12-11 evening) had not been done.
- **Why the hub's own off-body detector is not enough:** `diag nanohub-usf --all-ppg 12` on the cradle printed no off-body event at all in 12 s (it seems to report on change only, and the v16 field test shows none after 47 s either). It is still read and counts as a wrist when it says 1, and its value goes into the log.
- **Search for a wrist** (`hr_monitor.go`, `fitness_service.go`): at `hrProbe` = 5 s after the start (`hrProbeLate` = 8 s if the first burst has not come) the window looks at the raw PPG taken so far (at least 60 samples). The slow part is taken off first (a 1 s moving average, `highPass`), then a wrist is found when a contact channel (every channel except 0 and 4) has a lag-1 autocorrelation of 0.5 or more. White sensor noise (about 45 counts on every channel) and drifts stay near 0, a pulse sampled at 25 Hz is smooth (0.6–0.8 for 100 counts over the noise, 0.9 when clean). The test needs no reading of the LED level. A constant channel is not a wrist. With a wrist the window runs its full 45 s as before; without one the three sensors are stopped, the log gets `no wrist within 5s (samples=… smooth=… ch=… raw=… offbody=…); sensor off until motion`, and `hrRestMiss` parks the next window (`hrNever`), so the RTC no longer wakes the watch for heart-rate windows either. A window that found a wrist carries the same evidence at the end of its log line (`| wrist search: …`), so the first wrist test can be read afterwards.
- **First version was wrong (v53):** it used the smoothness of the raw signal. Its first window on the cradle (about 1.5 min after boot, LED levels 2.9e5 and 4.9e5 with a spread of 240–410, and channel 10 at 3.0e4 instead of 850) ran the full 45 s: the search had taken something for a wrist, and the verdict was not logged, so the cause is inferred. A simulation of 200 windows each shows why it fits: a ramp of 400 counts or an LED settling of 800–2000 counts has a raw smoothness of 0.84–0.96, but after the high-pass 0.0 (never above 0.37). v54 uses the high-passed signal; the tests include ramps, settling, a 0.2 Hz swell, and 100-count pulses over a settling level.
- **Restart by motion:** any report of the step counter (a changed count), the tilt sensor or the gaze sensor calls `hrMotion`; if the sensor rests and the hold has passed, the next loop starts a search at once. The hold after a miss is 10 s, doubling to 1 min with every further miss, and is dropped when a wrist is found, so a watch carried in a bag does not search at every step and a watch put on after a miss waits at most a minute. With no motion sensor subscribed the old 5 min schedule stays, each window then costing 5 s when there is no wrist. On the charger the sensor also rests until motion (before: a check every minute).
- **Bench:** `sensors hr-window <s> probe` runs one window on the cradle with the search; `force` still means a full-length window on the cradle without the search. `sensors hr` shows `no_wrist=N` and `[sensor off: no wrist found, waits for motion]`.
- **On the cradle (RAM boot of v53, then v54, owner's go-ahead):** v54, four probes in a row: each ended 5.003 s after its start (stopping the three sensors took 479 ms) with `no wrist within 5s`, smooth 0.17, 0.11, 0.08 and 0.20 (raw 0.06–0.26), 91–94 samples, `offbody=none`; `sensors hr` then reads `no_wrist=4 [sensor off: no wrist found, waits for motion]`, and in the next two minutes there was no window, no charger skip and no motion event. The lines are in `sensors hr-log` (persisted).
- **Tests:** noise-only frames shaped like the night log, a flickering room (channels 0 and 4 swinging by 2500 counts), drifts, a 72 bpm pulse of 300 and of 100 counts, a pulse on a settling level, too few samples, a constant signal; the off-body reading; the rest, hold, doubling, reset, charger and bench paths of the state machine; the status line; the evidence in the window log line. Putting the raw signal back makes the drift test fail. `go vet`, `go test ./...`, `-race` on the related tests and the arm64 vet pass. The loop wiring has no unit test (it needs the hub).
- **Not verified:** (1) **nothing on a wrist**: the 0.5 bar comes from simulated noise and from the clean pulses of earlier wrist windows (q 0.43–0.88), not from raw samples taken on a wrist; a pulse below about 70 counts over the noise would be missed, and a false "no wrist" leaves the sensor off until the next motion. (2) **The restart by motion has not been seen on the watch:** it sat still on the cradle (events=0 for tilt and gaze); the state machine is unit-tested but the three `hrMotion` calls in the loop have never fired. On the cradle a motion would end in a charger skip (`skipped_on_charger` +1), which is how to see it. (3) The search on a bench with the watch face down on a desk was not run (the cradle is not a desk: its LED levels are other than the night's).
- **Next work:** nudge or tilt the watch on the cradle and read `sensors wrist` and `sensors hr` (events up, `skipped_on_charger` +1 once the hold has passed); wear it for a few minutes and read `sensors hr-log` (a window that found a wrist ends with `| wrist search: … smooth=…`, which gives the first real wrist values to tune the bar); then a night off the wrist (a handful of searches, not one window every 5 min). Flashing needs the owner's explicit approval.

## 2026-12-12 (morning) — v55 with the native UI and the wrist search flashed to `boot_b` (owner approval)

- **Owner request:** flash the build with the new UI, including the heart-rate changes of the morning. Built from `ui/native-design-system` at `e4c2905` (UI work plus the two heart-rate commits), `gate-e-v55-boot.img`, 35,885,056 bytes, SHA-256 `b3d070753001f16ccf88f7f48936a0fc39b665b68dd6192a02c08c67da59a720`. The v51, v52, v53 and v54 images are untouched.
- **Before flashing:** RAM boot from the cradle (`fastboot boot`): 11 services, `bring-up complete`, DRM display 456×456, `ui screen settings|home` and `ui status` answered, no `warn` or `error` line in the last 400 log lines (the early `info` about the memory-backend fallback before the display driver loads is as in earlier images). Then the usual device checks (`product=sol`, serial <watch-serial>, `current-slot=b`, `unlocked=yes`, `partition-size:boot_b=0x4000000`) and `fastboot flash boot_b gate-e-v55-boot.img`.
- **After:** on-device `diag part-hash boot_b` = `b8b1c0efa1955c5c786e6665beb545224301ba328e7e5b29d736930908a8c4e2`, equal to the image followed by the stock tail (`boot_b-stock.img` from the image's length on, 0x4000000 bytes in all). Booted from flash: 11 services up, boot count 56 healthy, no safe mode, deep idle on (`[s2idle]`, domain released), `sensors hr` shows the sensor resting (parked on the cradle), tilt and gaze subscribed.
- **What this means:** the new UI has now run on the OLED only as far as the console can tell (screens switch, the display opens); **no touch, swipe, crown or brightness-slider behaviour was seen on the glass**, and the wrist side of the search and the restart by motion are still untried (see the previous entry). The phone has to be paired again (the per-watch Bluetooth address was drawn at the first RAM boot of v53), and the first-boot console-passphrase question may show.
- **Restore:** flash `gate-e-v51-boot.img` (`f08cf738…`) to `boot_b` from fastboot (`reboot bootloader` on the console, or crown plus side button for 15–20 s), or `boot_b-stock.img` for the stock image. Note that v55 is longer than v51: after going back to v51 the bytes between 35,426,304 and 35,885,056 hold the end of v55 instead of the stock tail, so the on-device hash will not equal the v51 one recorded on 2026-12-11.
- **Next work:** the owner wears it for a day; the next session starts by re-checking the sensors (`sensors hr`, `sensors hr-log`, `sensors wrist`, `power log all`) and asks what felt wrong in the UI.

## 2026-12-12 (midday) — UI smoothness, ring pager, crown exercise menu, phone finds the watch again (v62 candidate, RAM-booted)

- **Owner report after a morning on v55:** the UI is liked but janky between pages, the phone does not see the watch although Bluetooth is on and the app open, swiping past the last page ends the menu, the crown should open the fitness menu with every exercise type, and scrolling the notifications is very janky.
- **Measured first** with the new `ui perf [reset]` console command (stage times, gaps, late frames, GC, paint time by phase; `ui_perf.go`) on the watch, RAM-booted: Home swipes 29 fps, notification scroll 12.7 fps. Causes and fixes, with numbers, are in `docs/UI_PERFORMANCE.md` ("Measured on the watch"): the loop slept 16 ms after a vsync-blocking flush (30 fps ceiling); the scroll bar scanned a 220 k-pixel square with `sqrt`/`atan2` (11.4 ms → 0.15 ms); text measuring, ellipsizing and wrapping were redone each frame (layout 12 ms → 0.2 ms); a sheet at rest repainted and dimmed the face under it; conversion now writes straight into the scan-out buffer with 64-bit stores and skips unchanged rows; the CPU minimum clock is raised while something moves (`cpu_boost.go`). **Result on the watch (v62): Home swipe 57 fps, notification scroll 57 fps, exercise menu scroll steady, GC worst pause 0.25 ms.**
- **The real jerk between pages was a bug, not speed:** `movePageLocked` applied the page shift with the wrong sign, so at the end of every swipe the content jumped a full page width (−250 → −706 px) and slid in again. Fixed; `TestPagerReleaseKeepsWhatIsOnScreenWhereItIs` fails by 912 px on the old code and also checks that the glide never reverses.
- **Ring pager:** past the last page comes the first, and back from the first the last (`ringPage`, layers `page-prev`/`page-next` wrap). On the watch: 8 swipes from the face go 1…7 then 0; one swipe back from 0 reaches 7. The old test that said "stops at the last tile / right on the face goes nowhere" now says the opposite.
- **Crown:** a press on the face opens Workouts (`app/workout`), now a menu of 44 exercise types in seven sections (`workout_catalog.go`: outdoor, indoor, gym and studio, water, snow and ice, ball and racket sports, other), English and Italian names, one tap starts the session, the same route then shows timer, pause and finish. A held crown (or the first row, "All apps") opens the launcher; a press elsewhere still goes Home. The nine old profile ids are unchanged; TCX and RUNSTR map the new ones to the nearest sport, else "other". **Interpretation to confirm:** the owner's sentence read as a request for this behaviour, not a bug report on an existing one; before, the crown opened the launcher.
- **Phone does not see the watch:** the per-watch Bluetooth address of v52 (for example `2E:11:22:33:44:55`) is not the fixed one the app saved when it was paired, and the app only ever reconnected with `getRemoteDevice(savedAddress)`. The watch itself advertises correctly ("SB Watch", service `8d53a401…`, pairing key persistent). Fix in the app (`WatchLocator`, `CompanionForegroundService`, `PairingStore.rebind`): after two failed connections it listens for the service UUID, tries what it hears (the saved address first, at most three strangers per search) and saves the new address only once the encrypted handshake with the pairing key succeeds (the sealed key is unsealed and sealed again, because its AAD is the address). Self-test covers the selection; the APK builds (`build/android/SpellboundFit-debug.apk`, `5ef8c621…`). **Not tested with a phone** (none was connected over adb). Without installing the new APK the old workaround works: Associa orologio → Cerca via Bluetooth → pick the watch, paste the key again.
- **Verification:** `go vet` (host, arm64, devnet), `go test -race ./...` and 2462 Python tests pass. New tests: differential tests against the old code for `Ellipsize` and `StrokeRing`, fused conversion against the reference, culling gives identical images on every gallery screen, CPU boost, pager continuity and ring, exercise catalogue and menu. Mutation checks (wrong sign, too tight ring box) fail as they should.
- **Image:** `build/pixel-watch3/gate-e-v62-boot.img`, 35,885,056 bytes, SHA-256 `5ca7faa17bedd292cc2dae5cb343289342c14355b5c0674b1186aa96ee0f0ec0`, RAM-booted (not flashed); `boot_b` still holds v55. Crown, ring and perf were checked on the watch over the console with injected input.
- **Not verified:** nothing was felt on a finger; the injected drags are straight lines at fixed speed. The always-on face and the effect animations were not timed. A 50–60 ms outlier on the very first scroll after boot (cold glyph cache) is still there. The phone fix needs a phone.

## 2026-12-12 (afternoon) — pairing by comparing a six-digit number instead of the 64-hex key (v63 candidate, built, not booted)

- **Request:** "sistemiamo sta storia della connessione con la chiave esadecimale da 64 caratteri, un protocollo sicuro ma semplice". The key was read from the USB console and pasted into the app.
- **Design (`docs/PAIRING.md`):** the owner opens Settings → Pair phone on the watch (two-minute window) and Associa orologio in the app; both make the 32-byte key together with ECDH P-256 and commit-and-reveal (Bluetooth LE numeric comparison), both show the same six digits, the owner taps Same on the watch and Corrisponde on the phone, each side proves the key with an HMAC over the transcript, and only then does the watch write `ble/psk`. The key is the one the v3 link already mixes into its handshake, so the link itself is unchanged. QR (no camera or decoder in the offline build) and a passkey PAKE (more code, a typed secret again) were considered and left out. The old key printed by the console and the manual entry in the app still work.
- **Watch:** `pairing_protocol.go` (`pairSession`, `pairingHub`: window, three tries, owner's answer, atomic key write, DONE only after the write), messages `0x31`–`0x37` routed in `watchLink.reply` only while the link is not authenticated, `attachPairing`/`setPSK` swap the running server's key, the 30 s unauthenticated-peer timer waits while a window is open, DONE/ABORT pushed from a goroutine (found by a test: a tap must not wait for the radio). `ui_pair.go`: the screen (idle, waiting with the time left, number with Same/Different, done, stopped with the reason) in English and Italian; the number brings the screen up by itself and wakes the display. Console: `companion pair [open|status|cancel|accept|reject]`.
- **Phone:** `PairingHandshake.java` (no Android dependencies), `BleWatchClient.forPairing` with its own 135 s timer, `MainActivity.showPairing` (search, tap the watch, number, Corrisponde), `showPairingKey` kept as "Chiave manuale". The companion service is stopped while pairing because the watch talks to one phone at a time, and restarted afterwards.
- **Verification:** `go vet`, the whole watch suite (30 s) and the APK build pass. New tests: independent phone model against the watch (happy path in both orders, closed and expired window, rejection, phone abort, man in the middle over 60 runs, commitment, tries, link drop, storage failure, six-digit spread), the key file, the swap on a running server, the whole exchange through the HCI/GATT server (phone quicker than the owner, DONE leaves on its own), the unauthenticated-peer timer, the Java phone against the Go watch (same number, then a v3 link opens with the new key; a tampered nonce is refused by the phone), and the screen (whole exchange, Different, comes up by itself, row in Settings, strings, window running out). Mutation checks: skipping the proof check, keeping the key without the owner, no tries limit, no window limit, answering while closed, a number from half the transcript, and (Java) skipping the commitment check each fail a test.
- **Gallery:** `pair-start|waiting|compare|done|failed` at 456 and 408; the first draft cut the two buttons at the round edge and hid the start button under the back pill, both fixed after looking at the images.
- **Image:** `build/pixel-watch3/gate-e-v63-boot.img`, 35,885,056 bytes, SHA-256 `67ccce0c454d318d1e00f8ca4891c9d2d786e1a70e334fa87ebcf0f66b455536`, **built only**: the watch was off the cradle (no console, no fastboot), so nothing ran on the hardware. `boot_b` still holds v55.
- **Not verified:** the exchange over the real radio and the real phone; the screen on the watch; the app dialog on a phone (it compiles, nobody has tapped it). The installed app on the Pixel 10 is signed with another key than the project keystore, so the new APK cannot be installed over it (`INSTALL_FAILED_UPDATE_INCOMPATIBLE`): installing needs an uninstall, which loses the stored pairing, and waits for the owner's OK. Pairing replaces the key, so a phone paired earlier has to pair again; the Python companion has no BLE client and is not changed.

## 2026-12-12 (afternoon, later) — v63 flashed to boot_b, new app on the phone

- **Owner's explicit approvals:** the old app on the Pixel 10 could be uninstalled (it was signed with the Android debug key, so the new APK could not replace it) and "installa v63 su boot_b".
- **Phone:** `dev.spellboundfit` uninstalled (the stored pairing is gone), the rebuilt APK (SHA-256 `571be24f28b1d05fb3a9ebaa5a35f66fb7564ed4994b13aa96e6b91a2410a312`, project keystore, signature `e297dc64…`) installed and launched once without a crash. Later updates install with `adb install -r`.
- **Watch:** RAM boot of `gate-e-v63-boot.img` first (services up, `companion pair` / `status` / `cancel` work), then `fastboot flash boot_b gate-e-v63-boot.img` (35,885,056 bytes, SHA-256 `67ccce0c…`), reboot from flash. On-device `diag part-hash boot_b` = `b0f0f13ad5a5fb30468c8e3192b351c0202898ccf4cc1e08d605eeebe0596a10`, equal to the host-computed hash of image + stock tail (the same method gave `b8b1c0ef…` for v55 before the write). It booted from flash, all services run, BLE advertises "SB Watch", the pairing window is closed.
- **Not seen yet:** the exchange over the radio with the real phone, the pairing screen on the glass, and the app's dialog. Pairing is safe to try now: the phone holds no key, so replacing the watch's `ble/psk` breaks nothing.

- **Owner's check (2026-12-12, afternoon):** paired the real phone with the real watch by comparing the number on v63 and reported that it works. Nothing more was reported (no timing, no screenshots). The owner then unplugged both devices to wear v63 for a day.

## 2026-12-12 (evening) — a day on v63: what the owner's complaints turned out to be, and v64

- **Request:** the watch on the cradle and the phone on adb: read the logs, check the battery, the "phone not connected" message that stayed up while the phone was connected, no notifications, Roadstr directions not arriving, the crown not opening Settings; then a debug round.
- **Battery:** the stored config had `auto_suspend: false`, so the watch never suspended all day (`suspends=0`, about 25 mA constant; v42 with suspend measured about 16 mA). Who turned it off is unknown; the Quick Settings tile is the likely path. It was set back with `config set auto_suspend true`, and v64 logs every change.
- **Buttons, measured with `/proc/interrupts`:** the crown press is `KEY_POWER` and the side button `KEY_VOLUMEDOWN`, both on `qpnp_pon`; `gpio-keys` never fires. v63 mapped `KEY_POWER` to "power" (Back) and dropped code 114, so the crown did nothing on the face and the side button nothing at all. Owner's choice: crown on the face = launcher, held = exercise menu.
- **Crown rotation** reported skin and sleeve noise all day (196 events in 6 minutes); each one woke the screen and filled the 256-line RAM log. v64 drops them while the crown mode is off and never wakes on rotation; the ring log is 1024 lines.
- **"Phone not connected":** the watch counted only traffic from the last two minutes and the app is silent in the background. v64 uses the authenticated GATT session (`sessionUp`, lock-free: a first build took `stateMu` in `Authenticated()` and deadlocked the UI and the console, the owner had to force a reboot, now covered by `TestAuthenticatedDoesNotTakeStateLock`).
- **No notifications / Roadstr:** uninstalling the app for the pairing had revoked the notification-listener access and `POST_NOTIFICATIONS`. Re-granted over adb; the app now shows a warning card with a button when the access is missing, and the background link refresh is 15 s instead of 3 s. A build with `GOFIPS140=v1.0.0` made the Go library abort at start on the phone and was rebuilt without it.
- **The number above the clock** on the built-in face is `len(store.Alerts())`: every cached notification, read or not. About 31 that day, mostly Android system notifications from package `android` ("USB debugging connected", "Charging over USB") because the companion filter allows every app by default.
- **Image:** `gate-e-v64-boot.img` (`1fab19d2…`) RAM-booted, then flashed to `boot_b` on the owner's "si" (on-device hash `ce09adad…` = image plus stock tail); commit `f600c71`. Restore to v63 = flash `gate-e-v63-boot.img`.
- **Not verified:** suspend off the cradle with v64 was not re-measured; nothing was felt on the wrist.

## 2026-12-12 (night) — sealed credentials, auto-sleep guard, relock answer, docs; no build, no release

- **Request:** can the bootloader be relocked after installing SpellboundOS (not now); can the NIP-46 and Wi-Fi credentials be stored encrypted; is the Bluetooth address different per watch; update the docs and fix the README; protect auto sleep to save the battery; build nothing, make no release; commit it all to GitHub under the owner's name; resume tomorrow evening after about 24 h of wear.
- **Relock:** answered in the new `docs/BOOTLOADER_LOCK.md`. Not possible today: a locked bootloader rejects the image (vbmeta is Google's), wipes `userdata` and `fastboot boot` stops working; unlocking again depends on OEM unlocking, whose switch was in the Wear OS settings, so a locked watch might not come back. A proper lock needs a custom AVB key (the watch's partition map shows no `avb_custom_key`, so support is unknown), a re-signed chain, an offline key and a tested way back. R5 stays; R5 and R8 reworded.
- **Credentials:** `secret_store.go` seals `nip46.json` and `wifi.json` with AES-256-GCM; the key is Argon2id (t=3, m=16 MiB) over the SoC serial number, the eMMC CID and serial, and a random salt in `secrets/salt`; file name, version and mode are authenticated data. A salt-only mode covers hosts without those identifiers and is upgraded on real hardware. Plain files of older images are converted on first load; a file that does not open is left untouched. Limit written everywhere: it protects copies of `userdata`, not the watch in someone's hand with an unlocked bootloader. `ble/psk`, the notification cache and health data are still plain (debt register).
- **Bluetooth address:** yes, different per watch: a random locally administered unicast address drawn once and kept in `ble/addr` (`ble_address.go`). It does not change over time (rotation is not built); the companion finds the watch by service UUID, so it would survive a rotation. Docs reworded (threat model class 23, audit A, READMEs).
- **Auto sleep guard:** turning it off asks first (Quick Settings tile and Settings switch, English and Italian), it switches itself back on after one hour of the monotonic clock (`PowerManager.Step`, persisted through a hook), and a stored "off" is reset at boot (`ensureAutoSleepAtBoot`).
- **Docs:** READMEs (status 2026-12-12, security paragraph, repository map, pairing by number, BLE address, credentials, permissions of the app), `BOOTLOADER_LOCK.md`, threat model (classes 24 and 25), audit addendum, risk register, debt register, roadmap, install manifest (v64 row), UI navigation (the crown rows were inconsistent with the code; fixed) and UI test matrix.
- **Verification:** `go vet` (host, arm64, devnet), `go test ./...` and `-race` on the touched areas pass. New tests: `secret_store_test.go` (round trip, wrong file name, tampering, mode flip, other hardware, other salt, salt-only upgrade, legacy plain files, NIP-46 and Wi-Fi migration) and `autosleep_guard_test.go`. No image and no APK was built, nothing flashed, the bootloader untouched.
- **Not verified:** the sealed files and the guard on the watch itself (source only, they go into the next image); the hardware-bound key needs `/sys/devices/soc0/serial_number`, `/sys/block/mmcblk0/device/cid` and `.../serial`: read-only `diag sysfs` on the flashed v64 showed that all three exist on this watch (values not recorded), so the next image will use the hardware-bound mode and not the salt-only fallback. The first boot of that image must still be checked: `secrets/salt` created, `wifi.json` and `nip46.json` start with `SBSV`, Wi-Fi and the signer still work.
- **Next:** after about 24 h on v64 (evening of 2026-12-13) read `power log all` and the sensors, then decide the next image.

## 2026-12-13 — a day on v64: frozen battery percentage, noisy heart rate; v65 and the phone's Biostats

- **Request:** after a day of wear: check the logs and the battery (85% all day looked absurd), heart rate and steps looked unreliable. Then: fix all three, flash to `boot_b`; in the app a Biostats tab with day/week/month/year charts kept encrypted on the phone, an accent palette of ten colours plus light/dark in Settings, and a Lightning donation button (same address as Roadstr, `lwb89@blink.sv`).
- **Read on the watch (v64, uptime 19 h 45 min):** asleep 83% of the time, 2287 suspends. The percentage stayed 85% while the voltage fell from 3797 to about 3680 mV. `charge_counter` and `charge_full` read 0, `voltage_ocv` INT_MIN, and `/sys/class/qbg/qbg/qbg_last_update_elapsed` was 71,907 s (since boot). The battery log only reached back 4 h: about three `autobahn-irq` wake lines a minute filled both 64 KB files. The gaze sensor lit the screen 526 times.
- **Cause of the frozen percentage:** on the PM5100 the kernel only measures; the state of charge is computed by the stock `/vendor/bin/hvdcp_opti` (Qualcomm QBG algorithm with the battery profile, `/dev/qbg`, `/dev/qbg_battery`), and `qbg-governor` restarts it when the kernel stops hearing from it. Neither ran under SpellboundOS.
- **Heart rate:** at rest the windows were consistent (evening 72–82, morning 58, 20–35 estimates, q ≥ 0.85). Between 10:00 and 16:00, 62 of 71 windows had fewer than 20 estimates or q < 0.7 and were shown anyway: 222, 207, 171 (about the walking cadence), 44, 39 bpm. The motion restart after "no wrist" did fire on the watch (23:40 off, 09:07 on; the owner confirmed the watch was off the wrist overnight). Steps: 3029 by 16:00 from the hub's counter; the owner finds that plausible.
- **v65 (watch):** `battery_gauge.go` runs `hvdcp_opti` through the Bionic linker (shared `prepareStockRuntime` with the audio helpers), its persist directory on userdata bind-mounted at `/mnt/vendor/persist/hvdcp_opti`, restarted with backoff; while the kernel has not heard from it for 15 min the shown percentage is a smoothed voltage estimate (generic 4.4 V OCV table, 0.2 Ω, never against the current); `power gauge [log]`; the battery log prints `battery N% (kernel N%)`, one line per wake and 256 KB per file. `hrWindowVerdict` shows a window only with ≥ 12 estimates, q ≥ 0.55, quartile spread ≤ 12 bpm, 35–200 bpm and fewer than 10 steps during it; the others are logged as `heart rate rejected: <reason>` and counted (`rejected=`). Wrist wake policy `both` (default): a tilt and a gaze within 5 s; no wake on the charger (`unpaired gaze=`, `charger_skips=` in `sensors wrist`). `health_history.go`: one 8-byte record per accepted heart-rate window and per quarter hour with steps in `fitness/history.bin` (2 MB cap, older half dropped, record numbers kept in `history.bin.base`), served by `msgHealthQuery` 0x54 / `msgHealthRecords` 0x55 by record number (steps records carry the start of their quarter hour, so times are not in order).
- **Phone app:** Biostats tab (period chips, previous/next, totals, steps bars, heart rate as readings of the day or daily/monthly min–max with the mean, share of readings per band, tap to read a value), synced on connect, every 15 min and when the tab opens; stored only in `files/health/history.sealed`, AES-256-GCM under an Android Keystore key of its own (not the pairing key), with "Elimina i dati dal telefono". Settings: Aspetto (Sistema/Chiaro/Scuro, ten accents, one theme style per accent so switches and dialogs follow) and "Sostieni SpellboundFit" (opens `lightning:lwb89@blink.sv`, copies the address when no wallet answers).
- **Checks:** `go vet` and `go test ./...` pass (new: `battery_gauge_test.go`, `health_history_test.go`, the verdict and the wrist pairing); the APK builds with `-Werror`; `tests.test_android_companion` and `tests.test_nostr_ui` pass (with `GO=` the pinned Go; the system Go fails the Nostr library build on the clean tree as well), including the decoding of a reply as the watch writes it and the day/week/year grouping.
- **On the watch (RAM boot, then flash):** `hvdcp_opti` started 26 s after boot and the kernel reported 46%, then 47–48% while charging (`charge_full` 451000 µAh, `voltage_ocv` 3896 mV); no user wake locks held; `power sleep-test 90`: 7 suspends on the cradle. The sealed Wi-Fi file round-trips (`net wifi save`/`forget` of a dummy profile; no Wi-Fi or signer were configured before). `gate-e-v65-boot.img` (`d4061b55…`) flashed on the owner's request; on-device hash `7229f5bf…` = image plus stock tail; after the flash boot `hvdcp_opti` runs again.
- **Not verified:** a day off the cradle on v65 (drain per hour, whether the gauge daemon stays up through suspends), the heart-rate verdict and the wrist pairing on the wrist, the Biostats sync with the real phone (the phone was not on adb; the APK is built), and the look of the new screens on the phone.

## 2026-12-15 (late night) — replies that were lost, calls without voice, a recognizer in the app, language; v70 flashed

- **Request (owner, after trying v69):** calls do not carry the voice; quick replies from a notification do not work; speech recognition does not work; the watch should turn Italian when the app is in Italian. Then: put whisper.cpp in the app, test in RAM, flash, commit and push. Stopped for the night by the owner with dictation not finished.
- **Quick replies, fixed and tried on the devices:** the app forgot every notification's actions whenever the BLE link dropped, so a reply to anything received before a reconnect was lost, while the watch said "Reply sent". Ids and actions now outlive the link; what is dismissed on the phone while the watch is away leaves the watch when it returns; the phone reports whether an action ran (`0x25`) and the watch shows a failure. Test: a notification with a reply action from a throw-away app, link closed and reopened, quick reply from the watch: the app got "Ok".
- **Reconnects, fixed:** Android can report one MTU change twice; the app then discovered the services twice, the second subscription failed and it closed the link (three connections in 8 s in the phone's log). It now asks once; every connection since went through at the first attempt.
- **Calls, cause:** calls on the watch were off and the phone was never paired over Bluetooth Classic, so the call was answered through the dialer's action and the voice stayed on the phone. The watch said so in a toast cut at about 20 characters: toasts now take two lines and the text names the missing pairing. "Pair for calls" in the app also turns the setting on at the watch. **Still to do: pair, then a call.**
- **Dictation, cause:** the owner's phone (GrapheneOS) has no `RecognitionService`. The free ones looked at (Transcribro, Sayboard, WhisperIME) do not take audio from another app (`EXTRA_AUDIO_SOURCE`). The manifest also lacked the recognizer query, so Android would have hidden one on any phone (fixed).
- **Recognizer in the app:** whisper.cpp 1.9.6 (pinned commit and checksum, fetched by `build_apk.py`, arm64 only) behind `whisper/whisper_jni.cpp`; `WhisperEngine`, `SpeechModel` (Whisper small, 5-bit, 190 MB, downloaded once from a button in Settings, SHA-256 checked, resumable), `SpeechGate` (Whisper makes up words for a silent recording: such audio is not sent to it). On the Pixel 10, with a synthetic Italian voice: 4–5 s for a sentence, one wrong word in 26. Decoding runs on one thread (12 ms a word instead of 150). Halving the audio context halves the time but gets words wrong, so it is not used.
- **Dictation on the watch, OPEN:** the microphone makes a click when it opens (peak 1200–2400). The speech detector takes it for speech, hears 1.6 s of silence and closes: the dictation ends before one speaks. Its threshold (RMS 600, about -35 dBFS) is also too high: the room is at about -57 dBFS and a loudspeaker next to the watch at about -38. No dictation has gone from the watch's microphone to text yet.
- **Language, checked on the watch:** the app sends its language on connecting and when it changes (`0x11`); the watch follows it when it differs from the last one sent, so a choice made on the watch stays.
- **Image:** `gate-e-v70-boot.img`, 39,227,392 bytes, SHA-256 `4af06f9e7f7ebc4abbed8be3e8c43e5c513091a69236262a67c49332a3dc5eb7`. RAM-booted, then **flashed to `boot_b`** on the owner's word; on-device hash as computed on the host; booted from flash, phone authenticated. The new APK is installed and the model downloaded.
- **The reset of the evening** (a new file in `boot crashes`) was both buttons held ("Reset by PWR & Resin" in the boot log), not a crash; v69 had run 21 min without errors.
- **Checks:** `go vet`; `go test -race ./...`: all pass except the five `TestAndroid*` that failed before; `SpellboundFitSelfTest` passes.
- **Pairing for calls, two app errors fixed after the flash (`CallsBonding.java`, no new image):** the receiver was registered as not exported, so Android dropped the "device found" broadcasts of its Bluetooth app and the app waited 90 s, disconnected; then `createBond()` chose LE for a watch known on both transports, and the watch does not pair there. The app now asks for Classic (`createBond(int)`, public from API 37; older phones keep the plain call, untested). Tried on the Pixel 10: the Classic link comes up and the phone shows the number to confirm. Nobody confirmed it, so it timed out; **the bond and everything after it are still untested.**
- **Next:** 1) `voice_dictation.go`: remove the offset (high-pass), drop the first 250 ms, a threshold relative to the room, at least 200 ms of speech before silence can end it, and log why a dictation ended (never its text); 2) dictate a reply end to end; 3) pair for calls and take a call on the watch; 4) a day on the wrist to see what the DSP–MCU link costs.

## 2026-12-15 (night) — the microphone works (v69, RAM-booted; went to flash with v70)

- **Request (owner):** find out why the microphone does not work, looking at other projects too.
- **Cause 1:** the ADSP reads the board identity from shared memory item 134 at its own boot. `modemsmem.ko` writes it, and we loaded that module only with the modem, after the ADSP. Read on the watch through a kprobe: the item was there, all zeros. The DSP took the watch for an unsupported product and never started its link to the MCU, so every TDM end point was refused. The module is now in `stageH6ADSPBaseModules`, before the ADSP boots.
- **Cause 2:** the stream then opened but was noise at full scale: DSP and MCU both drove the I2S clock. `stock_agm_probe.c` used the keys of `HANDSETMIC`; in the stock calibration only `SPEAKER_MIC` takes the MCU's clock.
- **Cause 3:** the call graph with the echo canceller did not open: the capture post-processing keys must repeat the device key.
- **Corrections to earlier notes:** DIAG over QRTR is not silent, our reader had not answered the DIAG ID request; the missing mailbox, until now inferred from the firmware, is confirmed by the DSP's own log (`qurt_mailbox_get_id FAILED`).
- **On the watch (v69, RAM boot, cradle):** stock link test 0/10 → 10/10; quiet room about -60 dBFS after the offset settles; a 1 kHz tone from the speaker reaches the microphone (amplitude 0.05 → 215), and 0.3 with the echo canceller; opens in 6.5 s the first time, 0.2 s after. Sensors, steps and motor still answer.
- **Image:** `build/pixel-watch3/gate-e-v69-boot.img`, 39,227,392 bytes, SHA-256 `897c5171bdfd5492ea344ea0c88f2000ede01f22c3ce3c2941e48bc5e4634f83`, helper `stock-agm-probe-v69`. `boot_b` still holds v68.
- **Checks:** `go vet`; `go test -race ./...`: all pass except the five `TestAndroid*` that failed before. New test `TestADSPBaseModulesWriteBoardIdentity`.
- **Not verified:** a voice, dictation through the phone, a real call; the standby cost of the DSP–MCU link, which now runs all the time as on the stock system.
- **Next:** dictate a reply on v69; flash it on the owner's word; a day on the wrist to compare the battery. Details: `docs/CALLS_AND_DICTATION.md`.

## 2026-12-15 (evening) — v68: owner's list after a day on v67

- **Heart:** the beating heart is large and centred while measuring, without the "measuring" button.
- **Vibration:** half of v67 by default, with a strength slider in Settings (10–100%, `haptics strength <n>`). Effects are now periodic with the driver's gain; the "out of bounds" driver errors are gone.
- **Emoji:** drawn in notifications from `fonts/emoji.pack` (Noto Color Emoji 2.057, OFL, made by `tools/build_emoji.py`), sequences, flags and skin tones included. The image grows to 39.2 MB (limit 64 MiB).
- **Companion app:** "Scegli le app" chooses which apps may send notifications to the watch.
- **Calls:** a call answered or ended on the phone stops the ringing and the call screen on the watch.
- **Kratos** (`dev.spellboundfit.kratos`): workout cards with their actions reach the watch; updates of the same card refresh it silently (reply-mask bit 7 = quiet update).
- **Roadstr / navigation:** only a new instruction vibrates and lights the screen; distance updates are silent (`nav_steps.go`).
- **Microphone: still does not open.** The DSP refuses every TDM end point, source and sink, even alone in a graph, while other modules open (`diag gpr`, new). The earlier idea that the MCU must be asked to record was wrong. Details and open ideas: `docs/CALLS_AND_DICTATION.md`.
- **Checks:** `go vet`; `go test -race ./...`: all pass except the five `TestAndroid*` that fail without the Android SDK on the class path (they failed before); Android unittest 3/3; Python tools 3/3.
- **On the devices:** v68 RAM-booted, then **flashed to `boot_b`** on the owner's word (`gate-e-v68-boot.img`, 39,227,392 bytes, SHA-256 `d611a175783b2fa63f9f3250181a467bc6a5785f38faf9ffba9c74e6499af465`). On-device `diag part-hash boot_b` = `98cc17df0ae5401eecb3ed4cc76d5c011349c79162af7d5ed824aefcd6be7947` = image plus stock tail. It boots from flash and the phone reconnects. Restore = `gate-e-v67-boot.img`. Motor on `evdev-ff`, strength 50%, no driver error. New APK installed on the phone; a test notification arrived and vibrated.
- **Not verified:** how the new strength feels, emoji on the real panel (only in rendered screens), a real call answered on the phone, a live Kratos workout, a live Roadstr trip. After an app update the phone stays disconnected until "Connetti" is pressed.

## 2026-12-15 — a day on v66, the shown percentage at night, v67 flashed (motor alive, microphone still closed)

- **Request (owner):** watch on the cradle: pull the logs, then do what was planned on 2026-12-14 (build v67, RAM-boot, check the motor and the call/dictation path, flash to `boot_b`; flashing approved in the request).
- **Read on the watch (v66, up 17 h, logs from `userdata`):**
  - Unplugged 2026-12-14 14:20 at 82% (`charge` 369.8 mAh), 0% at 07:04 the next morning (18.0 mAh): 16.7 h, **about 21 mA on average**. Night 23:20–07:04 on a desk, off the wrist, asleep 99.1% with about 14 suspends an hour: **about 20 mA**, against 16.3 mA the night before (that one was read from the kernel percentage; the two nights are not measured the same way, and the low end of the cell may skew this one). The power bench was not run, so the floor is still not split.
  - **Shown percentage wrong at night:** shown 28–34% while the kernel said 4–27% (e.g. 06:42 "28% (kernel 4%)"). `hvdcp_opti` sleeps with the watch, so its last update ages past 15 min every night, and the voltage estimate (generic OCV table) took over although the kernel value was still moving down. The "battery low" warnings (14%…4%) followed the kernel, the screen did not.
  - **Heart rate on 15 min windows:** 34 windows while worn (14:20–22:50): 14 shown, 9 rejected for steps, the rest low quality / too few estimates / disagree; in the evening at rest almost every window was shown (58–69 bpm, q 0.64–0.94, 29–37 estimates). Off the wrist at 22:49, the sensor rested all night. "Measure now" worked (74 bpm).
  - **Black screen safety net:** `Panel out of step … put right: 5 times`; the one in the RAM log is a touch that woke the screen in the same second it went dark (`screen-off -> active` then `panel dark=true under state active: applied again`), put right within a second. Not chased further.
  - Wrist wake: 435 tilts, 627 gazes, 295 wakes. Services showed `up=2h14m` with `uptime=17h`: the service clock does not count suspend (awake time), not a restart.
- **Gauge fix (`battery_gauge.go`):** the voltage estimate now stands in only while the daemon's update is old **and** the kernel percentage has not moved for 3 h (`gaugeUseEstimate`, `noteKernelCapacity`); `power gauge` says "daemon asleep, kernel value still moving" in between. Tests: `TestGaugeTrustsAMovingKernelPercentage`, `TestNoteKernelCapacityStampsChangesOnly`.
- **Motor (on the watch):** autostart loads `cs40l26-i2c.ko` from `vendor_dlkm` 20 s after boot and `haptics reinit` switches to `evdev-ff:event4`; `haptics play zap` and `haptics play call` return without error. Whether it is felt was not checked from here.
- **Microphone (on the watch), still not open:** new console commands `audio status`, `audio mic-test [seconds] [mic|call]` (opens a capture stream with no phone, prints RMS/peak per second) and `audio helper-log` (every stderr line of the stream helper). All three capture graphs (voice recognition, raw, VoIP TX) fail at `graph_open` with -131 (`gsl_graph_open_sgids_and_connections … Graph open failed:1`, i.e. the DSP refuses), at a 48 kHz and at a 16 kHz backend (the helper now tries both: `stock-agm-probe-v67b`). Ruled out: the graph keys (all three key vectors exist in `IDP_acdb_cal_monaco_google.acdb`, parsed from its `GKVT`/`GKVL` chunks) and the "graph alias" error (it also shows on the speaker tone, which plays). The kernel log points elsewhere: `mcu_mic_codec: No pending rec request but mic is already on => Proceeding` and `Sampling at: 16000`. The microphone belongs to the MCU, which likely has to be asked to record (and to clock the TDM bus) before the ADSP can open the backend. That request is the next thing to find (stock HAL / sensor-hub side). **(Wrong, see the v68 entry: the kernel driver already asks the MCU; the DSP refuses every TDM end point.)** Dictation and calls on the watch stay unusable until then.
- **Calls, Bluetooth Classic (on the watch):** `calls on` → `ready=true`, setup without errors, including the Broadcom `0xFC1C` SCO routing to HCI (`BR/EDR buffers: acl=2764×12 sco=254×1`). Pairing from the app not tried (the phone was not on adb, the new APK not installed). Set back to `calls off`.
- **Image:** `build/pixel-watch3/gate-e-v67-boot.img`, 36,147,200 bytes, SHA-256 `74c54137b0364adbfd6f051805051d6d28622de0d7e9275a882e84b5fc12d072` (helper `stock-agm-probe-v67b`). RAM-booted, then **flashed to `boot_b`** on the owner's word; on-device `diag part-hash boot_b` = `530540df…` = image plus stock tail. It boots from flash, the phone reconnects over BLE. Restore = `gate-e-v66-boot.img`.
- **Checks:** `go vet`; `go test -race ./...`: all pass except the five `TestAndroid*` that failed before.
- **Not verified:** the motor felt on the wrist; notifications, replies, call screen and heart alerts with the real phone (needs the new APK); the gauge fix over a night.
- **Next:** install the new APK; a day on v67 (vibration, full-screen notifications, alerts); the night power bench (`power bench start 45 2` off the cradle); find how the stock system asks the MCU to record.

## 2026-12-14 (night) — dictation and calls on the watch (source and tests; nothing run on the watch)

- **Request (owner):** fix the two things left open in the evening: voice dictation (the watch microphone had never been opened) and call audio on the watch (needs Bluetooth Classic HFP). Design, protocol and risks: `docs/CALLS_AND_DICTATION.md`.
- **Microphone:** found in the stock `vendor.img` audio configs: the MCU mic on `TDM-LPAIF_RXTX-TX-PRIMARY`, switched by the mixers `DMIC_MCU Sample Rate`/`DMIC_MCU On`. `tools/stock_agm_probe.c` gained `stream mic|call [rate]` (48 kHz PCM over pipes, capture graphs voice recognition / raw / VoIP TX with Fluence ECNS, speaker graphs LL bypass / VoIP RX). `audio_stack.go` brings the audio domain up on demand (modem, `h6-audio`, loader, warm-up), one stream at a time. Built helper: `build/pixel-watch3/gate-d-tools/stock-agm-probe-v67` (the v66 one has no stream mode).
- **Dictation:** reply action → Dictate (`dictate:` route, mic disc with level, words as they come, Done / Send / Again). The watch streams 16 kHz IMA ADPCM over BLE (`0x80`–`0x82`); the phone's `SpeechRecognizer` hears it through a pipe (Android 13+, on-device first, default recogniser as fallback with the audio kept) and answers with `0x83` (partial, final, error). New phone permission `RECORD_AUDIO` and foreground type `microphone` (with a fallback when Android refuses it from the background).
- **Calls:** a pure-Go Bluetooth Classic host on the same HCI (`bt_classic.go`: setup, scans, numeric-comparison pairing with the key sealed in `bt/phone`, redial with back-off; `bt_l2cap.go`, `bt_rfcomm.go`, `bt_sdp.go`, `bt_hfp.go`: L2CAP, RFCOMM with credits, SDP server and client, HFP 1.7 hands-free). SCO over HCI (BCM VSC `0xFC1C`), resampled 8↔48 kHz (`call_audio.go`, `audio_dsp.go`). Policy (`phone_calls.go`): the voice comes to the watch only for a call answered or moved there. Incoming-call screen from Bluetooth alone, Answer/Decline via HFP when it is up; ongoing-call screen (time, volume, mute, watch/phone, hang up). Settings → Notifications → Calls (switch `phone_calls`, off by default; phone state; Forget). App: "Pair for calls" (`0x84`, drop LE, inquiry, Classic bond, reconnect) and the microphone permission. Console `calls …`.
- **Bugs found while writing the tests:** a final text from the phone that arrived before the watch stopped listening was overwritten by "waiting"; a dialog dismissed by the crown, the side button or the screen going dark never told its owner (now `onCancel`, used to refuse a pairing number).
- **Checks:** `go vet`; `go test -race ./...`: all pass except the five `TestAndroid*` that failed before. New tests: `bt_stack_test.go`, `bt_classic_test.go` (fake controller + fake phone: dial, key, encryption, SDP, RFCOMM, HFP, ring, answer on the watch, SCO accepted and answered, hang-up; strangers refused; pairing), `phone_calls_test.go`, `audio_dsp_test.go`, `voice_dictation_test.go`. The Java checks (voice frames, the ADPCM vector shared with Go) compiled and run on their own against `Protocol.java`: pass. APK builds (scratch, not installed). arm64 init builds. Gallery shots `dictation`, `dictation-done`, `call-ongoing`, `settings-calls` looked at at 456 px. No boot image built.
- **Not verified, all of it on hardware:** that the capture graphs open; echo without the DSP canceller; that the BCM4381 accepts SCO over HCI; Android's Classic bonding next to the LE link and its call routing; `EXTRA_AUDIO_SOURCE` on the owner's phone; the power cost of page scan.
- **Next:** build v67 with `--stock-agm-probe …/stock-agm-probe-v67`, RAM-boot on the cradle, then the checklist at the end of `docs/CALLS_AND_DICTATION.md`.

## 2026-12-14 (evening) — heart alerts, beating heart, notifications that use the screen, replies and calls from the watch, the motor (v67 candidate, not built)

- **Request (owner, waiting for a day on the wrist before plugging the watch in):** a red heart beating with the measured pulse during a measurement; a careful study of the heart anomalies a watch can catch (the "saved by his watch" stories) without alerts for every badly measured beat; notification vibration does not work; notifications do not show the app name and a Dismiss button halfway down cuts the text, a sideways swipe should dismiss instead; and now the features kept in memory (reply to messages, answer calls).
- **No vibration, cause:** the motor driver `cs40l26-i2c.ko` ships only in `vendor_dlkm` and the autostart never loaded it (only the audio bring-up did), so the haptics manager probed at boot stayed on its software stand-in on every flashed image. Autostart now loads it after the `vendor_dlkm` mount and runs `haptics reinit` (`autostart.go`, test `TestAutostartLoadsVibratorAndReprobesHaptics`). Not seen on the watch yet: `haptics status` must say `evdev-ff:…`.
- **Heart alerts** (`docs/HEART_ALERTS.md`, with the sources): beat-to-beat analysis of every still window (`heart_rhythm.go`: upstroke timing with sub-sample parabola, shape check against the median beat, extra beats taken out, nRMSSD + entropy + lag-1 correlation + turning points), and confirmation before any alert (`heart_alerts.go`): irregular rhythm after 5 of the last 6 readable windows over at least 30 min (windows every 7.5 min while confirming; Apple's 5-of-6 and Fitbit's 30 min); high (default 120) and low (default 40) heart rate after 3 still windows over 10 min. Alerts are stored, pop up and buzz also in Do Not Disturb, say they are not a diagnosis and when to call 112. Settings → Sensors: three switches; Health app: last rhythm verdict; console `sensors rhythm`; state in `fitness/heart_alerts.json`. On 1000 simulated windows each: fibrillation 93.4% irregular, sinus 0.6%, sinus arrhythmia 0.1%, extra beats 0.2%. Synthetic only.
- **Beating heart:** while a window runs, the heart on the heart tile, in the Health app and on the face beats at the rate being measured (grey and slow while the wrist is searched), at 30 fps only while visible (`ui_heart.go`).
- **Notifications:** the pop-up uses the whole disc (app name, sender, as much text as fits, each line as wide as the circle is there) and stays up longer for long texts; tap opens it in full, a sideways swipe throws it away. The full view lost its Dismiss and Back buttons: a sideways swipe anywhere deletes it, the side button goes back. The phone now sends the app's real name (launcher label), the expanded text (big text, the last messages of a conversation, inbox lines), and the rest of long bodies in new `0x24` frames (up to 1400 bytes). A notification removed on the phone now leaves the watch too, and one the phone posts again (a new message in the same chat) replaces the old one instead of piling up; the phone numbers its notifications from the clock, so a restart of the app does not reuse ids. The full view is headed by the sender.
- **Replies and calls (first part of the memory item):** the phone's actions appear as buttons (`0x22`, existed on the phone but the watch never sent it); an action that takes text opens quick replies (`0x23`, filled into the app's RemoteInput on the phone: WhatsApp, Messages, Gmail…). A ringing call (`CATEGORY_CALL`, category 4) gets a call screen with Answer and Decline that run the dialer's own actions, and buzzes every 2.5 s until answered, declined, silenced (side button) or ended on the phone. The call audio stays on the phone.
- **Not done, and why:** voice dictation needs the watch microphone, which SpellboundOS has never opened (the speaker works through the stock AGM path; capture is unexplored, `mcu_mic_codec.ko` suggests the mic sits behind the MCU). Call audio on the watch needs Bluetooth Classic HFP (or LE Audio) with SCO routed to the watch's audio DSP; Android gives third-party apps no access to call audio, so there is no app-level shortcut. Both need sessions on the cradle.
- **Checks:** `go vet`, `go test -race ./...`: all pass except the five `TestAndroid*` that failed before (their Java harness cannot compile `HealthStats`, which needs `HealthStore` and the Android SDK; adding the file alone is not enough). The new Java protocol checks in `SpellboundFitSelfTest` were compiled and run on their own against `Protocol.java` (all pass). The APK builds (`build/android/SpellboundFit-debug.apk`), not installed. arm64 init builds. No boot image built.
- **Screenshots** (gallery, new shots): `notification-popup`, `notification-popup-short`, `incoming-call`, `notification-actions`, `quick-replies`, `tile-heart-beating`, `tile-heart-searching`, `health-beating`, `settings-heart-alerts`; looked at at 456 px. The heart's clock is stopped in shots (`heartNow`) so the culling test stays deterministic. `docs/ui/gallery` not regenerated.
- **Next:** after the day on v66, build v67, RAM-boot it on the cradle, `haptics status` and `haptics play call`; then a still hour on the wrist and read `sensors hr-log` for the rhythm verdicts before trusting the alerts.

## 2026-12-14 — a day on v65: where the battery goes, the black screen, measure now; v66 (RAM-tested, not flashed)

- **Request:** the watch was at 15% after a day. The green LED looks always on; the screen sometimes stays black although the side buttons are pressed; a "measure now" for the pulse; why the battery drains so fast, aiming at Wear OS; for later, replying to notifications by voice and answering calls on the watch's speaker (kept in memory, not started).
- **Read on the watch (v65, uptime 20 h 52 min, console over USB, logs from `userdata`):**
  - Unplugged 2026-12-13 18:06 (98%) to 2026-12-14 13:16 (15%): 19.2 h, **19.5 mA on average** (kernel gauge percent × `charge_full` 451 mAh; the stock gauge now keeps `charge_counter`, in steps of 1% = 4.51 mAh). Wear OS on this model is rated 24 h, about 17.5 mA.
  - **The floor is three quarters of it.** The night 01:07–06:55 on a desk: asleep 99.2%, 14 suspends an hour, still **16.3 mA**. Worn from 07:00: 21.6 mA with 79% asleep and 204 suspends an hour. So the day adds about 5 mA to a floor of about 16 mA. The `current_now` read at each 5 min wake agrees (median −15 mA, minimum −12 mA at night). `vlow` is still 0 and `vmin` 62105 of 66095 asleep seconds.
  - The regulator snapshot taken at suspend (`diag suspend-debug`, on the cradle) shows what stays enabled: eMMC rails, the sensor hub's IO rail (`l19`), the crown's optical sensor (`l21` and `l28`, 1.8 V and 3.0 V), the Wi-Fi supply `wifi_vdd` (held by the SDIO host, its IO rail `l17` is off) and the USB PHY (the cradle). The display rails are off. Nothing there explains 12 mA by itself; the sensor hub and whatever is outside the Linux regulators are the suspects. Not decided: that needs the bench below.
  - **Heart-rate windows:** 61 windows from 08:25 to 13:21, one every 5 min; 57 were rejected (24 too few estimates, 19 low quality, 8 estimates disagree, 5 moving, 1 implausible), 3 shown, 1 no wrist. They cost 45 s of green LED and about 12 hub flush wakes each: 144 of the 204 suspends an hour. At night the sensor rested as designed (22:38 no wrist, back at 08:25 on motion). The signal is clean at rest (std/mean about 0.5%) and bad when the arm moves without steps (desk work).
  - The shown percentage differed from the kernel's by up to 27 points between 01:07 and 07:00: the voltage estimate that stands in when the daemon is stale (generic OCV table) reads far too high on this cell (76% at 3863 mV where the kernel said 53%). Not changed yet.
- **Black screen, cause found by reading the code and reproduced by a test.** `PowerManager` handed each transition's `to` state to the panel callback outside any lock. `SuspendNow` reported the state it had read before the resume hook ran, so a button that landed in between lit the panel and the late callback blanked it again: state `active`, panel blank, and the press (marked as the one that woke the screen) went nowhere. Pressing more did nothing (`NotifyActivity` does nothing when already active) until the 5 s timeout; the same race exists between the idle timer and a press. Also: a press between the decision to sleep and the sleep itself lit the screen for an instant and the watch slept over it.
- **v66, power:** `applyState` makes the backlight and the panel follow the state as it is when it runs, serialized by `hwMu`; `suspendIfStill` cancels the sleep if there was activity since Step decided; `reassertPanel` (every step) puts a panel that does not match the state right and counts it (`power status`, `sys log` "panel dark="); the DRM and fbdev backends set `Blanked` only after a switch that worked, and a failed switch is logged. New tests: `power_panel_test.go` (the first one failed on the old code with "the panel stayed blank although the screen is active").
- **v66, heart rate:** window every **15 min** (was 5; `hrValidFor` follows). **Measure now:** a button on the heart tile and in the Health app, console `sensors hr-now`; it runs the wrist search, then 30 s (`hrWindowNow`), keeps the screen lit with a countdown, and ends with a short toast (value, "No wrist found", "Keep still, retry", "Weak signal", "Sensor busy"); also on the charger (it answers "no wrist"). If a normal window is already running it answers with that one. State in `hr_monitor.go` (`hrNow*`), tests in `hr_now_test.go`, shots `tile-heart-{ready,measuring,no-wrist}` and `health-measure` in the gallery.
- **v66, bench for the floor:** `power bench start [minutes 10-240] [cycles 1-6] | stop | status` switches the hub's sensors off in memory in turn (base, gesture sensors off, everything off) while the watch lies still off the charger; every battery log line now carries `charge=…uAh` and `bench=<variant>#n`. A reboot ends it. The mean current of each variant is read from `power log all`.
- **Image:** `build/pixel-watch3/gate-e-v66-boot.img`, 35,950,592 bytes, SHA-256 `fad632c492342aeaffa7f345e427322a8556b5094253957fb2cf9ade58acfc2c`. RAM-booted twice on the cradle (services up, `sensors hr` every 15 min, measure now → "no wrist" in 5 s, `sleep-test` 90 s without panel warnings). `boot_b` still holds v65.
- **Checks:** `go vet`, `go test -race ./...`: everything passes except five tests that already failed before this work (`TestAndroid*`: the Java peer is compiled with plain `javac` and `SpellboundFitSelfTest` now needs `health/HealthStore.java`, which imports the Android SDK; added with v65, not touched here).
- **Not verified:** the black-screen fix on a wrist (the race needs a press at the moment of a resume; the log will say: `panel dark=` warnings and `Panel out of step` in `power status`); a day on 15 min windows; measure now with a wrist; the bench (not run: it needs a night off the cradle).
- **Next:** flash v66 on the owner's word; one night of `power bench start 45 2` on a desk to split the 16 mA floor between the hub and the rest; a start rule for windows (only after a still stretch) since 57 of 61 were wasted; a better stand-in estimate for the percentage when the daemon is stale.

## 2026-12-16 — The green LED and the night drain: the stock nanoapps in the sensor hub (v71, RAM only)

- **Owner report:** drains too much at night; the green LED on the back never goes off; calls arrive without a usable notification; the microphone does not dictate.
- **Night in the log (v70, off the wrist, 23:23–07:43):** 446 → 329 mAh, about 14 mA, with the SoC asleep 99.2% of the time. Our own heart-rate service had the PPG off from 23:04 to 08:23, so something else kept it on.
- **Cause of the LED, read from the hub's own tables:** the MCU firmware holds CHRE with 35 stock nanoapps. They start when the USF registry is marked loaded, which our fitness service does. `FitbitAlgolib`, `ExerciseTracking`, `CardioLoad` and `PpgFoundation` ask for `HeartRate` every second: PPG, PPG controller and skin response at 25 Hz all the time, on the cradle too. `ImuCal`, `Elevation` and `ActivityRecognition` keep accelerometer (100 Hz), gyroscope (50 Hz), magnetometer and barometer on.
- **Fix:** when a USF session opens, the fitness service unloads every nanoapp except `GazeApp` (wrist raise) and `BlackBoxApp` (passive). The hub's heart-rate algorithm does not let go of its samplings even then, so 5 s later, and 5 s after every heart-rate window, those left over are stopped by id. All of this is in the hub's RAM: nothing is written, and a hub restart brings the nanoapps back.
- **Measured on v71 from RAM, on the cradle:** 32 of 35 nanoapps unloaded (one id is in the firmware twice and its second copy is refused). The optical front end ran 8.4 s after boot, then only for our own 45 s window (44.5 s), and stopped. The gyroscope stops by itself about two minutes later. What stays on is the accelerometer (50 Hz), step counter, tilt, gaze and off-body.
- **Not measured yet:** the current saved (needs a night off USB), heart rate and wrist raise on a wrist with the nanoapps gone.
- **New commands:** `diag usf-stats list | get all | get <table>` (the hub's tables; `sampling_config` says who samples what), `diag usf-stop <id>...`, `diag chre list | dump | unload <app id>...`. The stock `usf_stats` tool is killed in our runtime, so the protocol was read from `libusf.so`.
- **Slip during the work:** the first version of `usf-stats get` sent message 30, which is the reset request, and cleared the hub's counters once. `ResetRows` touches only counter columns; the sensors kept working. Fixed, and a test forbids that number.
- **Calls:** the log shows the screen going dark 5 s into the ring, after which the watch could suspend: no second buzz, no buttons. It now stays awake while the call rings (60 s at most). The caller's name comes from the phone's contacts (`READ_CONTACTS`). Not tried with a real call yet.
- **Microphone:** the speech detector took the opening click for speech and its level was too high for this microphone. Rewritten (high-pass, automatic gain, threshold relative to the room), checked on synthetic sound only. During the first test on real sound the watch left the USB at 19:36 and did not come back; not known yet whether it was lifted off the cradle or hung.
- **Checks:** `go vet`; full suite with `-race`: only the five `TestAndroid*` that failed before still fail.
- **Correction, same evening:** the watch left the USB because the cradle came off by accident; it had not hung. The owner confirmed that a call arrives and shows the contact's name, and that dictation works, but starts after 10 s and gets words wrong.

## 2026-12-16 (evening) — Audio ready at boot, Parakeet instead of Whisper (v72)

- **Audio at boot:** new last autostart step `audio warm`; it brings the audio domain up without opening the microphone. A failed step is tried again by the first dictation or call.
- **Recognizer:** NVIDIA Parakeet TDT 0.6B v3 (4-bit, 416 MB, CC BY 4.0) replaces Whisper small in the app. It runs on the phone through the same pinned whisper.cpp sources, so there is no new dependency. On 27 real Italian sentences it makes about half the mistakes, and on the Pixel 10 a sentence takes about 1 s instead of 4–5. Table in `docs/CALLS_AND_DICTATION.md`. The owner must download the new model once from the app; the old one is deleted then.
- **Renamed:** `WhisperEngine` → `SpeechEngine`, `whisper/` → `speech/`, `libspellbound_whisper.so` → `libspellbound_speech.so`.
- **On the watch:** booted from RAM (all services up, `audio warm` 6.8 s, the microphone then opens in 0.16–0.25 s), then written to `boot_b`; the partition read back matches the image. Way back: `gate-e-v70-boot.img`.
- **Seen at boot, not fixed:** `wifi.json … does not authenticate`. Probable cause: the sealing key comes from whichever hardware identifier files are readable, and one of them can be missing this early. Wi-Fi is not used today.
- **Not done:** the standby cost of the idle audio DSP and the recognizer on the watch's real microphone are unmeasured.
- **Checks:** `go vet`; full Go suite: only the five `TestAndroid*` that failed before fail; `tests.test_android_companion` passes (3 tests, run through `mise x go@1.27.5`); APK built and installed on the Pixel 10. Image `gate-e-v72-boot.img`, SHA-256 `26b90b962a0de944aa4ab1dda0720035f574bdc2f1235e39c8a31b9d76dfeda1`.
- **Asked by the owner, next:** a store in the app over Nostr relays, to publish and download watch apps; Roadstr Lite as a standalone navigator (2D maps, fully offline, downloaded through the app and kept only on the watch, destination by dictation, position from the watch's GNSS; walking, cycling and public transport, no cars). The watch has no runtime for third-party apps yet. Dictation needs the phone, so a destination cannot be dictated with the watch alone as things stand.

## 2026-12-16 (night) — Foundations of the app store: sandbox, package, tools, skill, web page (v73, not booted yet)

- **Asked by the owner:** the basis for wazero and for a store that works like zapstore.dev; a detailed skill for agents that build the apps, with no Google dependencies allowed; a web page for GitHub Pages.
- **Package and events** (`pixel-watch3/watchapps/`): an app is one WebAssembly module with its manifest in a custom section, published with the NIP-82 events 32267, 30063 and 3063, platform `spellboundos-wasm32`. The watch itself checks signature, hash, author (the first one installed is kept), version (never backwards), permissions and Google names.
- **Sandbox:** wazero v1.12.0 (new dependency, Apache 2.0, approved by the owner). No WASI: an app can only call the functions of `sdk/spellbound.h`. Limits on time, memory, drawing and storage. It stops while the screen is dark.
- **On the watch:** apps in the launcher, touch, drags, crown, Settings → Apps with removal, `apps` on the console, Bluetooth chunk kind `0x25`.
- **Tool for developers:** the same binary on a PC: `apps pack | check | shot | events | verify | bundle`. Two example apps, Breathe and Tea, about 2.4 KB each. Tea was written by following the skill.
- **Faster drawing:** `FillCircle` fills whole rows, and shapes larger than the screen no longer cost more than the screen. A test compares it with the pixel-by-pixel definition.
- **Documents:** `docs/WATCH_APPS.md`, `skills/spellbound-watch-app/`, `docs/index.html` (loads nothing from other sites).
- **Checks:** `go vet`; full suite with `-race`: only the five `TestAndroid*` that failed before fail. Sandbox tests also pass as an ARM64 binary under QEMU. Hostile modules (endless loop, recursion, memory, addresses outside, flood of drawing) end alone.
- **Not done:** nothing of this has run on the watch; speed and battery cost there are unknown. Missing: the store screen in the phone app (browse, download, publish), position, maps and network for apps, Rust and Zig never tried.
- **Image:** `gate-e-v73-boot.img`, 40,210,432 bytes, SHA-256 `229cd9105c0cc7012eacb378439cd6bd705628a72ebc3f866798fdc3213e81fd`.

## 2026-12-17 — The five failing `TestAndroid*` tests

- **Cause:** their lists of Java sources, copied four times, had not followed the self-test: classes added to it were missing and it no longer compiled. `javac` now finds the classes by itself (`buildPhonePeer` in `watch_link_test.go`), so there is no list to keep. They need the Android SDK's `android.jar` and are skipped without it.
- **Checks:** `go vet`; full Go suite with `-race`: everything passes; `tests.test_android_companion` passes.

## 2026-12-17 — Apps on the watch, and the store screen in the phone app (v75, RAM only)

- **v73 booted from RAM:** Breathe and Tea installed over the console and opened. Breathe draws 29–30 frames a second; while it animates the system takes about 63% of one core, against 4% on the home screen. Apps survive a reboot.
- **Bug found and fixed:** the touch that lit a dark screen reached the app before the app had woken, so its `stay_lit` was ignored and the screen went dark after 5 s. The app now wakes first. Checked on the watch: lit for the whole 9.7 s of the test.
- **Store screen** (`StorePanel.java`, `cmd/companion-nostr/store.go`, `watchapps/catalog.go`): search, details, install with the permissions shown first, update, removal, list of relays. The checks are the watch's own code, so phone and watch cannot disagree.
- **New messages:** `0x56`/`0x57` list the installed apps, `0x58` removes one; chunk kind `0x25` is sent by the phone.
- **Tried on the real devices:** the three default relays answered (no app exists for this platform yet); the phone listed the watch's apps by name and removed one.
- **Not tried:** an install from a relay to the watch, because nothing is published. On a PC the path from relay to bundle is tested, with servers that fail or send a wrong file, and with forged events.
- **Night with v72 (off USB, 23:02–07:56):** 13.2 mA on average, 98.9% asleep, against 14.1 mA the night before with the LED on. So the sensor fix of v71 saves little; the bulk of the standby drain is elsewhere.
- **Checks:** `go vet`; full Go suite with `-race`; `tests.test_android_companion`: all pass.
- **Image:** `gate-e-v75-boot.img`, 40,210,432 bytes, SHA-256 `6152cdd1533670ae0f07b5f1aaa0e0e6b3a4d64d1801b6c1fb23813fbb152a49`. Written to `boot_b` the same afternoon (next entry).
- **Roadstr Lite, next:** the routing engine in `roadstr_lite.go` works on a test graph, but its map format is JSON with a map per node and rebuilds the graph for every route. A city needs a compact binary format with an index, and something that makes the maps.

## 2026-12-17 (afternoon) — v75 on boot_b, and what waits for the owner

- **Flashed** on the owner's word, after the RAM boot of the same file. The partition read back on the watch matches the image followed by the stock tail (`13c1eed9…`). Booted from flash: all services up, the phone authenticated by itself. Way back: flash `gate-e-v72-boot.img`.
- **Open questions, to be decided by the owner:**
  1. **Where Roadstr Lite's maps come from.** (a) Ready packages per area, made on a PC from OpenStreetMap with public transport timetables where they are public; the phone downloads the whole area, so the host learns the area and not the destination. Recommended. (b) The phone asks an OpenStreetMap server directly: any place at once, but the server sees the area of interest and there is no public transport.
  2. **Which city or province comes first.**
  3. **Whether to publish Breathe and Tea** as the first apps, signed by the owner, with which signer and relays. It would also be the first real install from a relay.
- **Next whatever the answers:** the standby drain (13 mA; the LED was not the main cause) and a compact binary map format.

## 2026-12-17 (evening) — Roadstr's map on the watch, through the phone (v76, not booted yet)

- **Decision of the owner:** no Roadstr Lite on the watch (too much for its size and battery). The Roadstr app on the phone guides, and SpellboundFit carries a small map of the surroundings to the watch. This answers questions 1 and 2 of the previous entry.
- **Watch** (`nav_map.go`): the road screen draws route and streets turned in the direction of travel, with the directions on top. It asks the phone for the map only while it shows it. Each manoeuvre now has its own arrow, where the same icon stood for all of them. Without a map the old screen remains.
- **Phone** (`RoadstrMapLink.java`): asks Roadstr once a second and passes the bytes on. New messages `0x32` and `0x33`, chunk kind `0x26` ([`docs/NAV_MAP.md`](docs/NAV_MAP.md)).
- **Roadstr** (its own repository, branch `feature/watch-map`): a provider that answers only SpellboundFit and only during a trip, and a setting that is off by default.
- **Checks:** `go vet`; full Go suite with `-race`; `tests.test_android_companion`; Roadstr's 1782 unit tests: all pass. Streets of central Rome, downloaded once, went through Roadstr's encoder and the watch's drawing on the PC: 3.9 to 6.1 KB for a map.
- **Seen on the way:** the public Overpass servers were busy: a 502, a timeout, an error page sent as a good answer, then an answer after 33 s. Roadstr now waits 45 s for it, and the route is drawn meanwhile.
- **Not tried:** anything on the real devices. The phone needs a Roadstr release signed by its owner. Transfer time, frame time on the watch and battery cost of the map are unknown.
- **Image:** `gate-e-v76-boot.img`, 40,210,432 bytes, SHA-256 `20343680141355871668f7f2df2a899417eb741c1e7534eefd8f771155b6af03`.

## 2026-12-17 (night) — 144 bpm without a wrist, notification actions as icons (v77 on boot_b)

- **The 144 bpm:** "Measure now" on the cradle at 21:06. The search for a wrist judged only the shape of the signal and let noise pass (0.76, the bar is 0.5), and the screen showed every single estimate. The final verdict was right ("no reliable pulse"). Two automatic windows off the wrist were worse: 19:46 and 20:01 were kept as 58 bpm at a quality of 0.92, probably a lamp's flicker. So was one on 2026-12-15 at 22:49. These three values are still in the history.
- **Fix:** the mean of PPG channels 10 and 11 tells skin. 85 worn windows stay at 1.5e5–2.1e5 and 1.05e4–2.15e4; every window off the wrist is outside (cradle 2.9e4 / 750). It is checked in the search and again at the end. The live rate appears only when three estimates in a row agree.
- **Checked on the watch, on the cradle:** in the first search noise scored 0.93, which v75 would have taken for a wrist, and was refused (level 2.93e4 / 760). "Measure now" ended after 5 s with "no wrist".
- **Not checked:** the new rule on a worn wrist. The limits come from one person's wrist. If worn windows end as "no wrist", their `level=` in `sensors hr-log` says why.
- **Measuring:** the screen stays on as long as the heart is shown, also for the automatic window, and an X cancels.
- **Notifications:** the actions are round icons along the bottom edge, up to four; the text has the rest. A long press names an action; one without a known icon shows its first letter. The phone sends only the label, so the icon comes from words in the label (`ui_actions.go`).
- **Checks:** `go vet`; full Go suite with `-race`: all pass.
- **Image:** `gate-e-v77-boot.img`, 40,210,432 bytes, SHA-256 `b93bd1be758918f3feac5316d0301afe1e58cf3f706aa5b5c50cac3cd305fd7a`. It also has the map of the previous entry; v76 was never booted.
- **Seen on the way:** updating the phone app stops its connection until "Connect" is pressed.

## 2026-12-17 (late night) — Apps and settings as a round grid, elastic lists (v78 on boot_b)

- **Grid (`ui_grid.go`):** the launcher and the first page of the settings are round 104 dp icons in two fixed columns, the name below. The whole screen scrolls, title included. Near the round edge an icon shrinks so that the bezel never cuts it; the next row peeks out of the rim.
- **Look:** grey on top that turns into the user's accent, lit from above, with a reflection, a bright rim and a faint glow below. The accent is as strong as white text allows (contrast checked over the colour cube). High contrast has flat discs with a ring. Each size is rendered once per theme, in the background, then copied.
- **Order:** apps keep their place. Before, the last three used moved to the front, which in a grid would shuffle every icon. The "Apps as grid" switch is gone. An installed app shows its initial.
- **Elastic ends (`ui_scroll.go`), in every list:** a fling goes a little past the end and comes back with one small bounce; the rows of the grid spread while pulled. The old spring was never visible, because each layout put the offset back in range at once. Reduced motion has no bounce.
- **Checks:** `go vet`; full Go suite with `-race`: all pass. On the PC a scrolling frame of the grid costs 0.64 ms, like the notification list (0.64 ms).
- **Frame rate of the old list on the watch (v77), for comparison:** median gap 16.7 ms (60 Hz), about 7.5 ms of work per frame, paint 5.6 ms.
- **Frame rate of the grid on the watch (v78):** 58.4 fps in one continuous scroll, one dropped frame in 34, about 5 ms of work per frame, paint 3.5 ms.
- **Flashed** to `boot_b` after a RAM boot, with the owner's approval; on-device hash `30d7f151…` as expected; the phone authenticated by itself. Way back: `gate-e-v77-boot.img`.
- **Not checked:** the feel under a finger.
- **Image:** `gate-e-v78-boot.img`, 40,210,432 bytes, SHA-256 `237b2d37d2e8a2670f4340c0e4dea749e210f94b93eb0c42f1bd9c2c0b948f6c`.

## 2026-12-17 (night) — Companion app redesign, notifications in the middle of the screen (v79 on boot_b)

**Phone app** (`android/SpellboundFit`): a compact top bar with the battery and the link state, a home page with the watch, today's steps and heart rate and eight round shortcuts, settings as grouped rows with their own pages (link, calls and dictation, notifications, appearance). Same shaded discs as on the watch. The app now reconnects to the watch when it opens, unless the user pressed Disconnect.

**Watch notifications** (`pixel-watch3/ui_notes.go`): the pop-up and the opened notification are one block (app badge, app, sender, text) centred on the screen; a text too long for the screen scrolls when opened. The list starts with the newest card in the middle, on cards tinted with the colour of the app; delete all and close are at its end.

- **Checked on the PC:** `go vet`, the whole suite with `-race`, four new notification tests; 0.66 ms per frame of the list in the host benchmark. `tests.test_android_companion` passes.
- **Checked in an Android emulator with made-up data:** all pages in the dark theme; home also in the light theme, disconnected and on a short screen; home and settings with 1.5x text. The bottom-bar labels were cut at 1.5x; fixed and looked at again.
- **Checked on the watch (v79):** RAM boot first, then flashed to `boot_b` with the owner's approval. All services running, phone authenticated, no new crash records, on-device hash `3ac37a5cce6c24f27ed5a943a7910d538303db7db84e013fe3b3f34d8cd54fab` as expected. The list with one notification scrolled at about 57 fps (two drags, one late frame in each).
- **On the phone:** the APK was installed over the old one with the owner's approval; data and notification access kept, it opens without a crash and shows the watch connected.
- **Not checked:** the app reconnecting by itself when opened after a lost link, a real notification arriving on v79, a long list on the watch.
- **Image:** `gate-e-v79-boot.img`, 40,210,432 bytes, SHA-256 `0b29a4b197e2fa761112d2688e2d42bbf746400874f6fbe0db88daeb03d61531`. Way back: v78.
- **First APK on the phone, replaced the same evening (see below):** SHA-256 `f99d341ed6a5832d62f915c16cf11f9b16b9fd30d9f8d6296202cea0d52f12ff`.

**The Nostr page shows the name of the account** instead of the npub, which can still be copied. The app reads the public profile (kind 0) from three public relays, only while the page is open and at most once a day, checks its signature and keeps the name on the phone (`cmd/companion-nostr/profile.go`). The relays see the public key and the IP address.

- **Checked:** new Go tests (forged, stale, missing and odd profiles, dead relays); the whole suite with `-race`; `tests.test_android_companion`; in the emulator the name of a well-known public account arrived from the real relays.
- **On the phone:** this APK (SHA-256 `e4a82f80b45e7cbc8db902b95629755653f1e28a20734c592484d3751fc0fff2`) was installed with the owner's approval. No crash, notification access kept, and the watch was connected again within seconds of the update without pressing "Connect".
- **Not checked:** the name of the owner's own account on the phone.

## 2026-12-17 (late night) — Release key and SpellboundFit 0.1.0 for Android

- **Release key:** created outside the repository, RSA 4096, certificate SHA-256 `d9401071e134c34d3d7d2dceb09f6f28c3201936412a56d60eebb50da181bce0`. `make android-release` signs with it; the password is asked for or comes from the environment. Gradle's `assembleRelease` is set up for the same key.
- **Version:** the owner restarts the name at 0.1.0 (it was 0.3.0). The version code goes on, from 3 to 4. Both are written only in `app/build.gradle`.
- **Found on the way:** the speech library carried the build folder of whoever compiled it, home directory included. The paths are now relative, and a release with such a path is refused.
- **Checks:** `tests.test_android_companion`, with a new test for a missing key or password; signature, certificate and alignment checked apart from the script; the APK installs and starts in an x86_64 emulator; Gradle's `signingReport` shows the release key.
- **Not checked:** a full `assembleRelease`; this APK on the phone, where the debug-signed app must be uninstalled first.
- **APK:** `build/android/SpellboundFit-0.1.0.apk`, 18,662,846 bytes, SHA-256 `b406c838663ddb9b06e043ab333e66b51dd446011c7ed69a1108720a6f37aec3`.
- `.gitignore` now covers `.env` and its variants, keystores and `key.properties`.

## 2026-12-18 — Watch and phone app in 25 languages

The owner asked for the languages of the European Union except Maltese and Irish, plus Russian, Chinese and Japanese: 25 with English and Italian. Started on the night of 2026-12-17 (the texts moved into tables and 17 languages), finished on 2026-12-18 with Bulgarian, Greek, Romanian, Russian, Chinese and Japanese.

- **Phone app:** every text is an Android string resource. English is the default (`res/values`), each language has `res/values-<code>`, and `res/xml/locales_config.xml` lists them all, so Android's per-app language setting offers them. The app tells the watch which language it shows.
- **Watch:** English and Italian stay in `ui_strings.go`; the other languages are `lang/<code>.txt` files, read when first used. The names of the exercises moved from the catalogue into the tables (`sport.<id>`). Inter now also has Greek and Cyrillic letters; Chinese and Japanese come from two subsets of Noto Sans CJK Medium (GB 2312 and JIS X 0208, `tools/build_cjk_fonts.py`, `ui_cjk.go`), with line breaks between ideographs.
- **Found on the way:** the phone test peer and `tests.test_android_companion` compiled the Java code without `R`, so both broke once the texts became resources. `HealthStore` now reports an error code and the screen picks the words; the Python test makes `R.java` with aapt2 as the build does.
- **Checks:** `TestUIStringsComplete` now reads every language file and wants every key, the same arguments as English (`%[2]d` allowed) and twelve months and seven days; a new test draws every screen in every language at the largest text size inside the circle. Every character of the six new files is in the fonts. `go vet`, the whole watch suite with `-race`, `tests.test_android_companion` (4 tests), the debug APK built (24 translated locales plus English). Screenshots of nine screens looked at in the six new languages: long labels are cut with "…" near the round edge, as they are in English and German.
- **On the watch (v80):** RAM boot first (all eleven services running, no restarts, no new crash record, the DRM display in use, the Italian setting kept), then flashed to `boot_b` on the owner's request. On-device hash `30b485eb4d8b50737655865a17c7eab6364869dd4b0bd223ffd7e26d56e1c8c8` as expected; it boots from flash with the same health. Same recipe as v79 (`stock-agm-probe-v69`, log shim, no CA bundle); the init is 3.4 MB larger because of the CJK fonts.
- **Image:** `gate-e-v80-boot.img`, 42,962,944 bytes, SHA-256 `7cc0490fc60b43030f7c75bcb3101ce1ff7dfbe436358b1ec227b7e4c0c4c9c7`. Way back: v79.
- **Not checked:** the phone did not connect to the watch during the checks (it was not at hand), so the link on v80 and a language change from the phone are still to try; the new APK on the phone or in an emulator; the new languages on the watch's own screen; the translations by a native speaker (written by Claude).

## 2026-12-19 — The v80 day read: flat battery, wake storms while walking

Read over the console after the watch had run flat (v80 on `boot_b`, booted again on the cradle at 11:01).

- **Drain:** 77% at 14:30 → kernel 0% at 07:44, about 20 mA on average, asleep 81% of the time; the night floor (01:40–07:00, almost no wakes) about 17 mA. Same as v65–v66.
- **Wake storms while walking:** 3,234 of 3,584 wakes come from the hub (`autobahn-irq`), and they bunch up at 19:50–20:10 and 00:20–01:10, when the heart-rate windows saw 60–72 steps: up to 525 wakes in ten minutes, each followed by ~0.8 s awake. Suspected source: the step counter, subscribed on-change without a report latency. Not yet proven (the step and wrist counters restart at every boot).
- **Ran past empty:** after the kernel's 0% (3.40 V) the watch went on for 35 minutes down to 3.10 V and died. The PMIC clock lost eight days (it restarted at 2026-12-11 until the phone set it), and userdata went down without a sync. Fix in source: two empty readings are not enough; three over at least 30 s of boot time, at 0% and ≤ 3.45 V or at ≤ 3.35 V whatever the percentage, off the charger, take a wake lock, write a line to `battery.log` and power the watch off cleanly (`power_empty_test.go`).
- **Charger not seen after a flat-battery boot:** `usb/online` stayed 0 while the battery charged, until the watch was lifted and put back, so the heart-rate windows ran and a wrist raise lit the screen on the cradle. Fix in source: a battery that is charging or full counts as on the charger.
- **Clock floor:** at boot the clock no longer starts before the newest modification time of `clock/rtc_offset.json` and `power/battery.log` on userdata; a warning says how far the RTC was behind. After a flat battery the watch now starts at its last logged time (minutes or hours late) until the phone sets it, not days late (`restoredTime`, `clock_offset_test.go`).
- **Open:** at boot `wifi.json` does not authenticate (the file is left alone, nothing lost); the cause needs a look at its header on the watch. The step-counter batching waits for the walk test.
- **Fine:** no new crash record (the last one is from 2026-12-15), eleven services without restarts, 5 of 37 heart-rate windows shown (13 low quality, 6 moving, 6 too few estimates).
- **Checks:** `go vet`, the whole watch suite with `-race`. Not built into an image, not on the watch.

## 2026-12-19 (evening) — Wrist test of v80, and step-counter batching in source

Read over the console at ~22:00, after about eight hours worn off the cradle (13:50–21:55; v80 on `boot_b`, booted at 11:01).

- **Drain:** charge counter 441 → 324 mAh between 14:41 and 21:28, about **17 mA** worn (yesterday's 20 mA was a whole day with a night); asleep 77% of the time.
- **Hub wakes:** 1,350 `autobahn-irq` wakes in eight hours (about 170 an hour), no storm like the 525 in ten minutes of 2026-12-18; the busiest ten minutes had 73. Since boot the hub sent 2,286 step reports (a day total of 4,536 steps, about two steps a report), 526 tilt and 791 gaze reports. The log cannot say which of them woke the watch.
- **Screen lit by a wrist raise:** 70 times in the 156 minutes the RAM log covers (about 27 an hour); 53 of them went dark on the timer after 5–6 s, untouched. Screen on 5% of the time. Whether these were wanted raises is for the wearer to say.
- **Heart rate:** 5 of 33 windows shown; nearly all rejected for low quality or too few estimates, with 0 steps (sitting).
- **Fine:** eleven services without restarts, no panel safety-net lines in the window read, the phone link up.
- **Step counter batched (source):** subscribed with a maximum report latency of 30 s (slot 2, as for the PPG); falls back to the plain request if the hub refuses. The total on the screen may lag by up to 30 s.
- **Hub frames in the battery log (source):** every battery line ends with `hub=steps:…,tilt:…,gaze:…,hr:…,other:…`, the frames each sensor delivered since boot, so the next test can tell which sensor wakes the watch (`hub_frames.go`, `hub_frames_test.go`).
- **Screen-facing check for the wrist raise (source + v81):** the owner says the raises were not wanted. A tilt + gaze pair no longer lights the screen at once: the watch reads one vector of the hub's `Gravity Sensor` (period 20 ms) and lights the screen only when z ≥ 3 m/s², i.e. the screen faces up within about 70° of level; an arm hanging at the side gives z ≈ 0. It fails open (no sensor, refused subscription, no vector within 600 ms). Decisions go to `battery.log` (`wrist face: …`, first 150 per boot) and to `sensors wrist`; `sensors gravity` reads one vector without touching the screen (`wrist_face.go`, `wrist_face_test.go`). Known limit: lying on one's back with the screen facing down stays dark.
- **Checks:** `go vet`, the whole watch suite with `-race`.
- **On the watch (v81):** RAM boot first: eleven services running, no new crash record, charger seen at boot, the hub lists `Step Counter 1s/30s` (batching accepted), `sensors gravity` gave (−0.8, 0.2, 9.8) after 48–63 ms with the watch face up on the cradle (so z leaves the screen, as assumed). Then flashed to `boot_b` on the owner's request; on-device hash `3b359ac95314ee6e31e257b996fe307a859c638c5334b1d1d6b4aef2dc17163e` as expected, same health from flash. v81 also carries the empty-battery poweroff, the charger fix, the clock floor and the phone-workout telemetry in the tree. Way back: v80.
- **Image:** `gate-e-v81-boot.img`, 42,962,944 bytes, SHA-256 `f003b51c3321d52e50b4b903211ff266b8579d6125ec91629ba0a8053bd99550`.
- **Not checked:** a raise on the wrist with the new check, the wake rate while walking with the batched step counter, the clean poweroff at empty.

## 2026-12-19 (late night) — Phone app: export and import of all data; the phone moves to the release key

The owner wanted to move the phone from the debug-signed app to the release-signed one without losing anything. Android only lets an app change its signing key by uninstalling it, and the uninstall also deletes the Android Keystore keys that seal the watch pairing, the Nostr secret and the health history.

- **Settings → Data:** "Export all data" writes one `.sbfbackup` file wherever the owner picks (Android's file picker); "Import data" reads it, shows what it holds (date, settings, health readings, watch pairing yes/no, Nostr account yes/no) and replaces the app's data only after a yes, then opens the app again.
- **What a backup holds** (`DataBackup.java`): every SharedPreferences file of the app, whatever its name; the pairing key and the watch address; the Nostr secret (an nsec or a bunker session) when the app keeps one; the health history with its sync cursor; the app's language. The sealed fields are left out of the preferences and carried in the clear inside the file, then sealed again under the new install's keys. Left out: the speech model (415 MB, downloaded again with one tap) and what Android grants (permissions, notification access).
- **The file** (`backup/BackupCrypto.java`): `SBFBACK1`, a 16-byte salt, the PBKDF2-HMAC-SHA256 iteration count (600,000), a 12-byte nonce, then AES-256-GCM of the gzip'd content with the 40-byte header as associated data. A passphrase of at least 8 characters, typed twice; it is wiped from memory once the file is written or read.
- **Texts** in all 25 languages of the app.
- **Checks:** `tests.test_android_companion` (4 tests), with new self-test checks for the file: round trip, a wrong passphrase, a changed byte in the content and in the header, a foreign file, a short passphrase.
- **On the phone:** the new debug build was installed over the old one (data kept), the owner exported, then imported the same file into the same app as a rehearsal (data still there, watch connected). The debug app was then uninstalled, the release build installed (certificate SHA-256 `d9401071…81bce0`, not debuggable), and the owner imported the backup: "andata divinamente".
- **APK:** `build/android/SpellboundFit-0.1.0.apk`, 19,367,430 bytes, SHA-256 `60398a83d04d426c1644e9a12506136f7e9af0839dc743f0465029df952bde78`.

## 2026-12-19 (night) — Watch first-start guide, QR code to the phone app, pairing easier to find

The owner wants a brand-new watch to lead its owner to the phone app and through the pairing, which used to be the twelfth of thirteen Settings icons.

- **Splash** at every start (logo and "Spellbound**OS**", about 2 s), only when the screen is fully on; it ends by a wall timer as well as by its animation.
- **Guide** (`ui_onboard.go`, route `onboard`): welcome (works with the SpellboundFit app; language button), the app (QR code with the link under it), pairing ("Start pairing" or "Later"), done. Pages turn with the buttons or a sideways swipe; back never drops the guide. When the phone sends the number, the pairing screen comes over the guide and returns to it; a finished pairing goes to the last page.
- **When it shows:** only when `OSConfig.Onboarding` is `"pending"`, which only a brand-new configuration has, and only with userdata mounted. A configuration written before has no such key and counts as done. Console: `ui onboarding` replays it. On a new watch, the console-lock question now waits until the guide ends.
- **QR code** (`qr.go`): own encoder, byte mode, level M, versions 1–10; the tests read codes of every version back with `zbarimg`, and the rendered screen at 456 and 408 px reads back too. The link (`companionAppURL`) is the Zapstore page `https://zapstore.dev/apps/dev.spellboundfit`, confirmed by the owner on 2026-12-20.
- **Logo:** concept A (ring with a four-point sparkle, orange gradient), chosen by the owner. Source `assets/logo.svg`; `tools/build_logo.sh` renders the embedded `assets/logo.png`.
- **Pairing easier to find:** "Phone" is the first Settings entry; the "No phone" chip of the quick settings opens the pairing.
- **Texts** in all 25 languages; every guide page was looked at in every language at 408 px and fixed where a line was cut or touched a button.
- **Checks:** `go vet ./...`, `go test -race ./...` green; new tests for the whole walk with a simulated pairing, back, Later, swipes, the splash and old configurations. The watch binary builds for arm64 (+196 KB against v81).
- **Not done (then):** not committed, not in an image; built into v82 on 2026-12-20, see below.

## 2026-12-20 — v81 day read; v82 (first-start guide) on boot_b

Read over the console with the watch on the cradle (after a restart from Settings, see the USB note).

- **Drain (v81):** 22:24 → 14:25, the charge counter went 378 → 144 mAh: **14.6 mA** on average over 16 h. Night 00:00–09:00 off the wrist (heart-rate search "no wrist" at 23:54, steps flat), asleep about 97 %, about 12 wakes an hour (RTC and gauge): **14 mA**. Worn 09:00–14:20: about 17 mA with about 100 sensor-hub wakes an hour (v80: about 170). `hub=` frames per worn hour: heart rate about 370, gaze 140, tilt 100, gravity 65, steps 3, so the 30 s step batching works.
- **The floor is still the bulk.** The SoC sits in its lowest state for most of the sleep, so the 14 mA go elsewhere. `power bench` (in the image since v66) has never been run; the owner agreed to run it tonight.
- **Heart rate:** 09:51–14:21 only 4 of 19 windows passed (low quality 7, estimates disagree 5, too few 3, moving 2). The median keeps landing on **58–59 bpm**, also in windows rejected for walking, while the owner's resting pulse is **75–78 bpm**: the 58–59 is an artifact of the sensor path, not the pulse. To find.
- **Wrist raise:** lit 22, 62 and 15 times in the hours from 10, 11 and 12 (owner: worn from about 10 with mixed use); the gravity check rejected about one raise in ten.
- **USB console:** at 14:25:01 the cradle woke the watch (`usbin-plugin`), the PC enumerated the serial port and lost it one second later. The watch stayed awake and charging, still reporting `usb=peripheral/active` for 20 minutes, so it was not a suspend. Lifting it and putting it back brought the port back. Idea: watch the UDC `state` and reconnect softly when it is not `configured`.
- **Battery percentage** jumped from 55 % to 68 % across a restart while charging.

**v82** = v81 + the first-start guide (entry above) + `config set onboarding pending|done` (shows the guide again at the next boot on a watch that is already set up; test `TestConfigSetOnboarding`).

- **Checks:** `go vet`, `go test -race` green.
- **Image:** `gate-e-v82-boot.img`, 43,094,016 bytes, SHA-256 `65cc30194a150215590efba7365f4a55e9140ebfaffba9e9e0b868517a3dadec`, helper `stock-agm-probe-v69` as in v81.
- **RAM test:** eleven services running, no new crash record, charger seen, `ui onboarding` opens the guide and `ui screen home` leaves it.
- **Flashed** to boot_b on the owner's request; on the watch `diag part-hash boot_b` = `557021c7…580a4e` = image + stock tail. With `onboarding` set to pending the watch started straight into the guide. Way back: v81.

### Next work

1. Tonight: `power bench start 45 2` on a desk, off the cradle; read `bench=` lines in `power log all` tomorrow.
2. Heart rate: find the 58–59 bpm artifact; start windows only after a still stretch.
3. USB: reconnect the gadget when the PC does not configure it.

## 2026-12-20 (evening) — before the first release: room light read as pulse, guide pairing page, standby bench (v83 on boot_b)

- **Heart rate, the 58–59 bpm:** in the v82 `sensors hr-log`, almost every window that read 58–59 bpm had taken channel 4 (an ambient channel, no LED) or channel 5 next to it; the one window at 73 bpm used channels 6–7. A lamp's flicker sampled at 25 Hz folds down to a smooth wave near 1 Hz (the skin-level note in `hr_monitor.go` had already seen it off the wrist at q 0.92). `estimatePulse` (`fieldtest.go`) now never uses the ambient channels 0 and 4 of the 12-channel PPG; when they show a clear rhythm, that rate (±4 bpm) is also struck from the other channels, which then give their next peak or nothing. `TestPulseIgnoresTheRoomLight` (12 channels, lamp at 58.5 bpm on 0/4 and leaking into 5, pulse 76 on 5–7) reads 58.5 bpm q 0.99 on channel 4 with the old code, exactly the field symptom, and 76 with the new one. A first idea (one-sample jumps once a second) was tried and dropped: these windows show a smooth wave, not jumps.
- **Raw PPG for checking:** the last 3 measured windows stay in RAM only (never on flash). `sensors hr-raw` lists them, `sensors hr-raw <n>` prints one gzipped in base64 (`hr_raw.go`).
- **Guide, pairing page:** on a watch that already has a phone (connected now, or one that has sent its language before) the page shows "Phone paired" with Next and "Pair another", and a swipe goes on. New text `onboard.paired.sub` in all 25 languages. Test `TestOnboardingPairingPageKnowsAPairedPhone`. Seen on the real watch by the owner (v83 in RAM, `ui onboarding` and two injected swipes).
- **Standby bench (v82, 15:09–19:40, on a desk):** the charge counter moves in 9 mAh steps, too coarse for 45 min variants. Between counter steps, the quiet part (16:44–19:18) ran at 17–20 mA whatever the variant: no-hub about 17 mA, base and no-gesture 17–17.5 mA. **The sensor hub is not the floor** (1 mA at most). The first 1.5 h (base, no-gesture) had many unresolved `mpm` wakes (72 and 111) and 23–27 mA. The lowest instant readings while suspended were 11 mA in every variant.
- **Checks:** `go vet`, full `go test` green; arm64 init builds (same size as v82).
- **Image:** `gate-e-v83-boot.img`, 43,094,016 bytes, SHA-256 `1c75d1de3bf74e404101236ffb4c2efa38450ba41dca8c9f460149bb9da3a104`, helper `stock-agm-probe-v69`. RAM test: eleven services, no new crash record, phone link authenticated. **Flashed** to boot_b on the owner's word; `diag part-hash boot_b` = `4ed9145a…3906d7` = image + stock tail; boots from flash, phone reconnects. Way back: v82.

## 2026-12-20 (night) — the way into the watch: breathing logo, circle page turns, no name in any build (v84 on boot_b)

- **Start:** the old splash ran on the memory stand-in before the panel existed, so the owner only ever saw a plain cut. Now the SBOS logo breathes (3.2 s cycle) from the first frame that reaches the panel until the autostart calls `BootReady()`, after the step that loads charger, crown and buttons. Then the watch opens as a circle growing out of the logo (`ui_intro.go`). The bootloader's Google "G" is drawn by the signed bootloader and cannot be replaced. It is covered sooner: the display steps now run from kernel uptime 12 s (`autostartDisplayAt`) and the rest keeps the 20 s mark, so the panel opens about 11 s after the UI starts instead of 22. The old hang of `display reinit` at about 1 s did not come back at 12 s, in three boots. The screen stays lit while the logo waits; the wait gives up after 75 s.
- **Guide:** a page turn is the next page growing as a circle from the tap (or from the edge of a swipe; going back, the page shrinks into it). The page dots are their own layer and the current one slides. "Start" closes the guide into the logo, holds a beat in the dark, and opens the watch face from inside out ("burrow").
- **Compositor:** a layer can be clipped to a circle (`uiLayer.clip`). It is drawn through the scratch canvas and copied with antialiased rims by `blitCircle`. Clipped layers that share one circle are drawn together, so a transparent layer does not bring the scratch background along.
- **Logs:** "first-start guide open" and "first-start guide finished (start|later)". In the first v84 boot, before these lines existed, the guide was found finished with nobody touching the watch. The cause is unknown and it did not happen again.
- **No name in any build:** `AGENTS.md` (read through `CLAUDE.md`) states the rule. `pixel-watch3/tools/build_image.sh [--release] <name>` is now the only way to build a watch image: neutral kernel build identity, `-trimpath`, relative initramfs path. It runs `check_build_privacy.sh` on everything it makes and deletes the outputs if it fails. `build_release_image.sh` is now a wrapper around it.
- **Checks:** `go vet`, full `go test` green; new `TestBlitCircleCopiesOnlyInside`, `TestGuideEndsByGoingIntoTheWatch`, `TestBreathingLogoGivesWayToTheGuide`, `TestAutostartDisplayFirstThenReady`. The gallery has frames in the middle of each transition (`boot-*`, `burrow-*`, `onboard-turn`).
- **Image:** `gate-e-v84-boot.img`, 43,094,016 bytes, SHA-256 `c553f0295d675ee36f9f2bb3c0d3b5eb9c7b7eedc1918f366404604f9a7681af`, privacy check clean. RAM test watched by the owner ("meravigliosa"). **Flashed** to boot_b on the owner's word; `diag part-hash boot_b` = `4e3f7af1…ce36daa` = image + stock tail. Way back: v83.

## 2026-12-20 (night) — the screen never went off: a battery read stuck for good (v85 on boot_b)

- **Symptom (v84):** after a boot the screen stayed lit. `power` said `state=active` with the idle time growing, and `sys log` had no `state active -> dim` line for half an hour.
- **Cause:** `diag goroutines` showed `PowerManager.Step` in `IO wait` for 32 minutes inside `readBatteryInfo` → `readAttribute` → `os.ReadFile` of the battery's `capacity`. Sysfs files are pollable, so Go reads them through its poller. A driver that answers `-EAGAIN` (most likely the gauge while it is still starting; inferred, not traced in the driver) then parks the read until a `sysfs_notify` that never comes. With Step stuck, screen timeouts, auto sleep, battery warnings and the empty-battery poweroff all stopped, and `power` kept showing the last battery reading. It is a race at boot: a reboot cleared it.
- **Fix:** `readAttribute` opens and reads with plain blocking system calls; `EAGAIN` gives an empty value and the next step asks again. New `TestReadAttributeTrimsAndToleratesMissing`.
- **Checks:** `go vet`, full `go test` green.
- **Image:** `gate-e-v85-boot.img`, 43,094,016 bytes, SHA-256 `99cea5d11c943e01aa1457a9c9458f29c325a9f3eaf205925db3f2e65a4bb8c2`, privacy check clean. RAM test: bring-up complete, dim after 3 s and screen off after 5 s untouched, battery figures moving, no read stuck in `IO wait`. **Flashed** to boot_b on the owner's word; `diag part-hash boot_b` = `8409553b…221b29` = image + stock tail; boots from flash and the screen goes off by itself. Way back: v84.

## 2026-12-22 — apps compiled first in a child with limits (v86 on boot_b, published)

- **Audit:** the watch runs apps with wazero's compiler, `Check` uses its interpreter. Modules that the interpreter reads in milliseconds took the compiler minutes and gigabytes on a PC: 4000 locals read after 4000 loops (42 KiB) 69 s and 2.6 GB; the same with sequential loops or `if/else`; 170,000 nested blocks over two minutes (the time grows with the square of the depth); `br_table` about 2.5 KB per target. Such an app passed every check and would have taken PID 1 down when it started. Rules on the module's shape cannot bound this (the cost is locals × merges of control flow).
- **Fix:** `watchapps.TrialCompile`. Before it installs or starts an app, PID 1 runs its own binary again (`__spellbound-app-trial`) and the child compiles the module under `RLIMIT_AS` = its size + 192 MiB and `RLIMIT_CPU` = 5 s (nice 10, `GOMAXPROCS` 2), with 15 s of wall time. The verdict is the child's output (`ok` / `error: …`), not its exit status, because PID 1's zombie reaper may collect the child first. Verdicts are kept by hash; a child that did not start or ran out of wall time leaves none. The catalogue's check compiles every new app with the same compiler (2 s, 128 MiB). Tests `TestAppTrialCompile`, `TestAppTrialKeepsVerdicts`, `TestPreparesRefusesWhatTheWatchCannotCompile`.
- **Smaller fixes:** the phone downloads an author's file only from public addresses, now also not from carrier-NAT/Tailscale (100.64/10), NAT64, 6to4, Teredo, site-local, benchmark, reserved and documentation ranges (`TestPublicAddr`); when a catalogue has one of two apps with lookalike names, only the copy from the relays is marked; names with no letter or digit are not compared. With yesterday's security pass (module shape bounds, names that cannot pass for another, catalogue apps first, no events from the future, store warnings in the phone app) committed as 401e152; phone app 0.2.1.
- **Checks:** `go vet`, full `go test` (CGO off) green; debug APK builds.
- **Image:** `build_image.sh --release v86` from b252796: 43,159,552 bytes, SHA-256 `677efd9e86060eda6e70c8265202450348f80ebeb46b2f9249dca61601165588`, privacy check clean. RAM test of that exact image: eleven services, phone link authenticated, Tea and Breathe started after their trial (Breathe animating at about 44 frames a second after a tap), and a hostile app (Tea plus a function of 4000 locals after 1000 loops, signed with a throwaway key; 29 s and about 1 GB to compile on the PC) was refused at install: `the app needs too much memory or time to prepare (signal: killed)`, PID 1 at 327 MiB before and after. **Flashed** to boot_b; `diag part-hash boot_b` = `8c7e1cfb…5fe023` = image + stock tail; boots from flash. Way back: v85.

### Next work

1. A day on the wrist with v86; the HR rejections and the standby floor are still open.
2. Install an app from the Store screen of the phone (Breathe/Tea on the watch are test-key copies: remove them first).
3. Longer term: each app in its own process, so that no wazero bug can reach PID 1.

## 2026-12-29 — v87: a hung sensor hub no longer drains the watch; light speech model in the app source

- **Found in the logs (v86, 12-28):** from 17:05 no suspend for six hours at 40 mA, until empty. The sensor hub went silent in the same minute. By disassembly, its driver (`autobahn_frame_1032b.ko`) answers -EBUSY to suspend while the hub holds its signal line up. The log of that evening is lost, so the hub is the best explanation, not a proven one.
- **Sleep watch (`sleep_watch.go`):** 2 minutes awake in the dark are written to `battery.log` with the reason. If the kernel names the hub, its firmware is loaded again as at boot (at most twice, 3 minutes apart); after that `force_suspend` lets the watch sleep without it. By hand: `sensors hub-restart`.
- **Less time awake:** suspend 3 s after the screen goes off (was 15; stored settings move by themselves); 1 s awake after a Bluetooth wake (was 2); the phone is asked for the call indicators only (`AT+BIA`); no Mode Change events. `battery.log` counts Bluetooth traffic (`bt=`).
- **Checks:** 496 tests with `-race`, `go vet`. On the watch from RAM: hub restarted in 17 s with the sensors subscribed again as after a boot, 60 s sleep test, haptics, no new crash record, phone linked over BLE and hands-free. Not reproduced: a really hung hub. Not measured: the saving.
- **Image:** `gate-e-v87-boot.img`, 43,159,552 bytes, SHA-256 `99b63f62c8c5c438c6a3c65ed3d8e4eb15281e71eb16b60569e214940766d558`, privacy check clean. **Flashed** to boot_b on the owner's word; `diag part-hash boot_b` = `62a3ba1e…006c3d` = image + stock tail; boots from flash, phone reconnects. Way back: v86.
- **Published** on the owner's word as pre-release `watch-v87`: `build_image.sh --release v87` from fd85a82, 43,159,552 bytes, SHA-256 `2e671adab6b59e8795c39e62991301468286392f5df1762ebcddeaf548872f48`, privacy check clean; that exact image was RAM-booted (eleven services, phone linked). The watch itself runs the development build of the same watch code.
- **Phone app (source only, not released):** a second recogniser, tinyasr (Rust, Apache 2.0, pinned commit, compiler and checksums), with one model of 34–41 MB per group of languages. Parakeet stays the accurate one; the light one is the only one for Chinese and Japanese. New texts in all 25 languages. The debug APK builds; the recogniser ran as arm64 code under emulation (Japanese) and on the PC in 22 languages. Not tried on a phone: download, screen, dictation, speed.

### Next work

1. A day on the wrist with v87, then read `sleep watch:`, `sensor hub:` and `bt=` in `battery.log`.
2. Try the light model on the phone, then release the app.
3. Still open: the watch buzzing while the phone sends a video, HR rejections, the 14 mA floor.

## 2026-12-30 — v88 candidate: the NFC controller was on all the time

- **Read on the watch (v87, 24 h on battery, mostly off the wrist):** 98% → 19%, **14.9 mA** on average (about 30 h per charge). Night off the wrist 14.0 ± 0.5 mA, day off the wrist 15.4 ± 0.7, worn 15.8 ± 1.0 (v86 worn: about 18). Off the wrist it sleeps 99% of the time, always in `vmin`, about 15 wakes an hour. No stuck hub, no `sleep watch:` line. What is left is the standby floor.
- **Found:** the NFC controller (NXP SN220, i2c 0-0028) has no driver here, but its enable pin (`nxp,sn-ven-rstn`, GPIO 6) was an output held high and its supply `l20` on: the bootloader leaves it running. How much it draws is not known. Same pin in the stock device trees of both watch sizes. Ruled out on the way: Wi-Fi (its enable pin, GPIO 33 on this board, is low; `wifi_vdd` is a stub regulator with no hardware behind it) and UWB (chip enable low).
- **Change:** `power nfc off` at autostart (`nfc_power.go`) finds the pin in the device tree and holds it low; `power nfc on | status` for comparison. It does nothing if a driver owns the chip or the pin is not as expected.
- **Also found:** the phone keeps the BLE link at an interval of 48.75 ms with latency 0, so the watch's radio wakes about 20 times a second, day and night. Not changed. `battery.log` now records it (`bt=…,int_us:,lat:`).
- **Checks:** full `go test -race`, `go vet` (host and arm64). `gate-e-v88-boot.img`, 43,225,088 bytes, SHA-256 `7a80f583b375d0bf672273dd1b09d4a9ea0260e9142b7ce8c784b85c944234ce`, privacy check clean. RAM boot: pin reads low, eleven services, phone linked, 60 s sleep test the same as v87. **Not flashed. The saving is not measured:** that needs a night off the cradle, against 14.0 mA and the 11 mA lowest instant reading of the night before.

- **v89 (same evening, on `boot_b` with the owner's approval):** v88 plus an NFC switch in Settings, off by default. RAM boot first, then flash; the on-device hash is the expected one (`docs/PERSISTENT_INSTALL_MANIFEST.md`). **A battery test with it is running overnight.**

## 2026-12-30 — in the source, not on the watch: paying by NFC, updates over Bluetooth

Nothing here has run on the watch: the battery test must not be disturbed.

- **Paying (`docs/NFC_PAYMENTS.md`):** the watch signs as a Bolt Card for the owner's Lightning wallet service. Signature equal to the published vectors of a real card; NCI layer, contact and screen tested against a simulated chip. The NFC switch now allows the Pay screen; the chip has power only while that screen is open. The phone app sets the card up from the service's link (`boltcard://` or pasted).
- **Updates (`docs/UPDATES.md`):** the app asks GitHub once a day (can be switched off), opens a pop-up, and sends the image to the watch over Bluetooth. The watch checks the owner's signature, keeps the old system, writes only the partition it runs from, reads it back, and puts the old system back if that fails. Images now know their own version (`-X main.osVersion`).
- **Signing key:** made on 2026-12-30 at the owner's request and kept outside the repository; the public half is in `pixel-watch3/update_key.pub`. A trial signature of v89 verifies, and is refused for another image. **To be done by the owner:** a copy of the private file on another device. The first image with this code still has to go on over USB.
- **Checks:** full `go test -race` (531 tests), `go vet` for host and arm64, arm64 build, 2463 Python tests, the phone self-test (transfer with up to 40% of the messages lost, message bytes pinned on both sides), APK privacy check. In the emulator with a pretended watch: pop-up, updates section, card page, `boltcard://` link; the real GitHub check answered.

- **v90 published (2026-12-30, owner's request)** as pre-release `watch-v90`, image SHA-256 `02b648e1b7a90d9aa73206f4c34a4b62466f96abccc9126b4484aa676d870695`, from commit `5b95878`. Not signed: no watch can take it over Bluetooth, since only v90 itself holds the key. The install page stays on v87 until then.

- **v90 started from memory (2026-12-30, 23:24, owner's go-ahead):** the published file. Eleven services, `Running v90 (90)`, update key present, NFC pin low, phone linked by itself, sleep test 9 suspends and 51 s asleep of 73 (v88: 6 and 45 of 69). **Then written to `boot_b`** with the owner's approval; on-device hash as expected (`docs/PERSISTENT_INSTALL_MANIFEST.md`). **Not tried:** the NFC chip itself (needs a card), an update over Bluetooth. The battery test had not begun (the watch had stayed on the charger since v89): it runs with v90, where NFC is off in the same way.
- **Found, to fix in v91:** `payManager.Card` remembers a failed read of the card until a card is set again. If it is asked before the storage or the hardware identifiers are ready (the known `wifi.json does not authenticate` at boot), the watch would say it has no card until a restart.

- **Phone app 0.3.0 released (2026-12-30)** as `v0.3.0`, built and signed by the owner, APK SHA-256 `7111e0f9b3c0a62b6442b982f1f52b6e7fecd6341c9a52305b691623a7d2c182`. Not run on a phone yet: the new screens were seen in the emulator only.

### Tomorrow (2026-12-31)

**1. Can we avoid the ~20 radio meetings a second between the watch and the app?**

- Known: the link runs at an interval of 48.75 ms with latency 0 (`bt=…,int_us:48750,lat:0` in `battery.log`), so the watch's radio has to be there about 20.5 times a second even when nobody has anything to say. The phone chose it: the app opens the link with `connectGatt` and never asks for anything else. How many mA it costs is **not known**.
- First read the night of v90 (instead of v89): average off the wrist against 14.0 mA (v87) and the 11 mA lowest instant reading. Only then change the link, so that the two savings stay apart.
- Try 1, phone only: `requestConnectionPriority(CONNECTION_PRIORITY_LOW_POWER)` once the link is idle (`BleWatchClient.setFast` is the place; high only during an update). Read back `int_us` and `lat`.
- Try 2, watch only: the watch asks for its own parameters (L2CAP Connection Parameter Update Request, or LE Connection Update): for example 100 ms with latency 4, one meeting every 500 ms. With latency the watch may skip meetings, yet can still speak at the next one.
- Check what gets worse: how long a notification, a call and a button press take, dictation, and whether the link drops at night.
- Measure: one night each, same place, off the wrist, and compare the `le:` and `acl:` counts too.

**2. After the battery test,** install the phone app 0.3.0, move the install page to v90, and try, in order: the first test of `docs/NFC_PAYMENTS.md`, then the first update over Bluetooth, from v90 to v91 (with the `payManager.Card` fix).

3. Still open: the watch buzzing while the phone sends a video, HR rejections, the light speech model on a phone.

## 2026-12-31 — NFC off saves nothing we can measure; v91 can boot once without Bluetooth (on boot_b)

- **The night of v90 (off the wrist, 9.5 h):** 99% → 64%. The charge counter says 16.1 mA, against 13.3 for the night of v87 read the same way; the battery voltage, corrected for the load, fell 254 mV between hours 1 and 9 against 264. The two disagree, the counter moves in steps of 4.5–9 mAh, and the lowest instant reading is about 11 mA in both: no measurable difference. **NFC was not the floor.** Same sleep in both (99%, about 15 suspends an hour, always `vmin`). The battery temperature was not in the log, so its effect is unknown.
- **`power bluetooth off-once` (`bt_power.go`):** the next boot leaves the Bluetooth controller without power; the boot after that has it again, whatever happens. `cancel` takes it back, `power bluetooth` shows it. A night like this gives the most the radio can cost, before touching the BLE interval.
- **`battery.log`:** `temp=…C`, and `bt=off` in such a boot.
- **Payment card:** a failed read is no longer remembered until a restart (`payManager.Card`); it is tried again after 5 s.
- **Checks:** `go vet` (host and arm64), full `go test -race`. `gate-e-v91-boot.img`, 43,225,088 bytes, SHA-256 `b8a06a7bd50a0a1bfb6172c3b318f0c0a53add053eaa495851589221667b5252`, privacy check clean. RAM boots: normal (eleven services, advertising) and without Bluetooth (enable pin low, UART idle, 7 suspends and 40 s asleep of 60). **Flashed** to `boot_b` with the owner's approval, on-device hash as expected. **Not seen yet:** the phone linking to v91; it had already left v90 before the first restart (`int_us:0` at 10:15).

### Next work

1. One night off the wrist with `power bluetooth off-once`, then compare voltage, counter and lowest instant reading with v87 and v90. Several mA less: work on the BLE interval (plan of 2026-12-30). No difference: leave Bluetooth alone and look at the other parts that stay powered (audio amplifier, crown sensor).
2. v91 went on over USB, so the first update over Bluetooth will be v92.
3. Still open: phone app 0.3.0 on the phone, the watch buzzing while the phone sends a video, HR rejections.

## 2026-12-31 (afternoon) — a ride without a single heart rate; v92

- **The ride (55 min, 11.7 km, v91):** no value. Seven windows between 14:02 and 14:53 were rejected, by the clock and by hand; the first good one came 6 minutes after the ride (104 bpm). The raw data of two of them show the handlebar's shaking over the pulse on all 12 channels, with no rhythm left to recover, also after subtracting the infrared and the ambient channels. **Rejecting them was right**; a number would have been made up.
- **What was wrong:** a window was judged by the quality of its *last* estimate only, and as a whole, so a few seconds of rest did not count.
- **Changes (`hr_monitor.go`, `fitness_service.go`, `phone_workout.go`):** the median quality decides; a window is also accepted for its longest steady stretch (12 estimates in a row without a pause, within 12 bpm, quality 0.55); a measurement started by hand goes on to 60 s while it has no value; while a watch app shows a workout from the phone there is a window every 2 minutes instead of 15, its value holds for 5, and high-rate alerts stay quiet as in the watch's own workouts. The last 12 raw windows are kept instead of 3.
- **Replayed on the ride's data:** 14:37 and 14:53 still rejected, 15:08 accepted at 103 bpm. So this helps at traffic lights and on smooth stretches; **it does not measure on a shaking handlebar**. That needs the accelerometer to be recorded with the PPG and subtracted from it, which is not written.
- **Watch app for Kratos:** version 1.1.0 is in the Kratos repository (`watch-app/`), for the catalogue.
- **Checks:** full `go test -race` (531 tests), `go vet` (host and arm64), 2463 Python tests, privacy check clean. RAM boot of the release image: eleven services, phone linked by itself, asleep 6.6 s in one suspend with USB off (woken by the fuel gauge, as before). **Flashed** to `boot_b`, on-device hash as expected, and published as pre-release `watch-v92`, image SHA-256 `012c7c0fc4e5d34af8ba9c23bf4e495882d1bddde3b0f2bd115217137c1ec5ec`, from commit `195fa78`. **Not tried:** the new heart-rate rules on a wrist, the Kratos app on a watch. Not signed for updates over Bluetooth: that takes the owner's key.
- **The Kratos watch app 1.1.0 is in the catalogue** (built with wasi-sdk 35 from Kratos commit `d4f0ad98`, signed by the owner, spellbound-os/store pull request 2) and on the three relays. Not installed on a real watch yet.
- **`store-sign`:** a signer that answers "already connected" no longer ends the run if it still answers; otherwise the tool says that a `bunker://` address works for one run only. Tested against a simulated signer.

### Next work

1. A ride with v92 and the Kratos app open, then `sensors hr-raw` for all windows; decide on the accelerometer from that data.
2. The night with `power bluetooth off-once` (entry above) is still to be done.
