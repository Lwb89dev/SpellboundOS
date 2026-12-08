# Pixel Watch 3 Flash & Bring-Up Risk Register

Current Persistent Flash Authorization: **`NO`**  
Current Active Gate: **Gate A (Read-only audit)**

| ID | Risk | Severity | Likelihood | Mitigation / Hard Guardrail |
|---|---|---|---|---|
| **R1** | **Hard brick via bootloader/firmware corruption** (`xbl`, `abl`, `tz`, `hyp`, `rpm`, `devcfg`) | Critical | Low (with guardrails) | Strictly prohibit all writes to firmware/bootloader partitions; never run upstream flash scripts or EDL firehose tools. |
| **R2** | **Loss of unique device identity/calibration** (`persist`, `modemst1/2`, `fsg`, sensor calibration) | Critical | Low | Treat all unidentified partitions as critical/read-only; never repurpose inactive `modem` slots (explicitly reject GlieseOS modem-slot deployment); never perform full-disk writes. |
| **R3** | **Anti-rollback mismatch against `CP3A.260905.002` stock archives** | High | Medium | Never assume the connected watch runs `CP3A.260905.002`. Read live `ro.build.id`, `ro.build.version.security_patch`, and `version-bootloader` first; never attempt an unverified downgrade. |
| **R4** | **Unintended data wipe from OEM bootloader unlock** | High | High (if unlocked) | Gate C requires explicit owner approval after presenting exact variant, firmware, wipe consequences, verified matching recovery package, and manual recovery confirmation. |
| **R5** | **Bootloader relocking with unsigned/custom images** | Critical | Low | Permanently prohibited; never relock the bootloader with non-stock images. |
| **R6** | **Unobservable RAM boot (6.12 trial image lacks Monaco USB drivers)** | Medium | High (if 6.12 booted) | `trial-boot.img` (6.12.69) omits `dwc3-msm`/`phy-msm-snps-hs`/`eud`/`google-extcon-shim`; absence of `/dev/ttyACM*` is expected on 6.12 and must not be mistaken for bricking or trigger escalation to persistent flashing. |
| **R7** | **DTB / kernel ABI mismatch (5.15 MSM kernel on 6.12 stock bootloader/DTB)** | Medium | Medium | Select trial image based on actual stock kernel version from ADB; use RAM-only `fastboot boot` (volatile, non-persistent) so a failed boot recovers cleanly via reboot to Wear OS. |
| **R8** | **Thermal runaway, charging fault, or deep-sleep lockup during early bring-up** | High | Medium | Keep `auto_suspend=false`, hardware watchdog disabled, and never override charger current, CPU voltages, clocks, or OLED max brightness during first boot. Stop immediately on abnormal heating or USB instability. |
| **R9** | **PID 1 early probe bug (`main.go:228`) in full OS init** | Medium | High (when moving past trial mode) | Does not affect `spellbound.trial=45` (which mounts `/proc`, `/sys`, `/dev` before trial loop), but MUST be fixed before booting full userspace on physical hardware so display/power/watchdog see `/dev` and `/sys`. |
| **R10** | **Power loss or USB disconnect during future persistent operations** | High | Low | Enforce ≥ 80% battery, AC-powered host, disabled host suspend, direct USB port, and explicit serial binding (`-s "$SERIAL"`). |
| **R11** | **Unlocked bootloader physical security reduction** | Medium | Inherent | Document explicitly in threat model; never claim verified/locked-bootloader physical security guarantees while unlocked. |
