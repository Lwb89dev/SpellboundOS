# SpellboundOS Universal Nostr Integration & Native SpellboundFx

This document specifies SpellboundOS's client-agnostic Nostr architecture (Milestone M5), covering companion interoperability Levels 1–3, the normalized event schema, NIP-57 Lightning zap verification, cross-client deduplication, and the native Go ARM64 SpellboundFx animation engine.

## 1. Privacy & Isolation Invariants

- **Zero watch-originated Internet traffic in production (`!devnet`)**: the watch never opens direct Nostr relay WebSockets, DNS lookups, or Lightning/LNURL requests.
- **No `nsec` on the watch**: user private keys stay on the smartphone (Android Keystore) or a user-authorized NIP-55 (Amber) / NIP-46 remote signer.
- **No mandatory Google Play Services or Firebase**: all companion classification, deduplication, and optional local IPC run offline on AOSP and de-Googled Android.

## 2. Three Interoperability Levels

Implemented via the pluggable `NostrClientRegistry` ([NostrClientRegistry.java](file:///home/antona89/Documents/vscode/SpellboundFit/android/SpellboundFit/app/src/main/java/dev/spellboundfit/nostr/NostrClientRegistry.java)):

1. **Level 1 — Generic Notification Mirroring**
   - Any Android app permitted by the user in `NotificationListenerService` + `NotificationFilterStore` is mirrored to the watch without client-specific code.
2. **Level 2 — Client-Aware Classification**
   - Pluggable `ClientAdapter` registry matching package identities and multilingual notification phrasing (EN, IT, ES, FR, DE, PT).
   - Built-in adapters: **OUTKAST**, **Mialuna**, **Amethyst**, **Primal**, **Firewisp / T-BONE**, and **Generic Nostr** (Pokey, Damus/Notedeck bridges, Nostur, Coracle, `*nostr*`).
   - All text is treated as untrusted input with saturating integer millisatoshi parsing (`amount_msat`).
   - Output is **always** tagged `PARSED_NOTIFICATION` — never `VERIFIED_PROTOCOL_EVENT`.
3. **Level 3 — Structured Cooperating-Client Integration**
   - Cooperating Android Nostr clients (such as OUTKAST or Mialuna) may report structured interaction metadata via `NostrClientRegistry.fromClientReport(...)` (Android local IPC / explicit user-authorized package allowlist).
   - Hex identifiers (`event_id`, `account_pubkey`, `actor_pubkey`, `target_event_id`) are strictly validated as 64-character lowercase hex.
   - Output is tagged `TRUSTED_CLIENT_REPORT` until independently cryptographically validated.

## 3. Normalized Event Schema & Verification Levels

Shared between `NostrEventModel.NormalizedEvent` (Java) and `CachedAlert` / `socialNotification` (Go):

| Field | Type | Notes |
|---|---|---|
| `event_id` | 64-char hex / empty | Nostr NIP-01 event ID when known |
| `source_client` | string | Resolved adapter label (`Outkast`, `Mialuna`, `Amethyst`, `Primal`, `Firewisp`, `Nostr`) |
| `source_package` | string | Originating Android package name |
| `account_pubkey` | 64-char hex / empty | Targeted local user pubkey |
| `actor_pubkey` | 64-char hex / empty | Interacting actor pubkey |
| `actor_display_name` | string | Display name / handle |
| `event_kind` | int | NIP-01/25/57 kind (`1`, `7`, `9735`, etc.) |
| `interaction_type` | enum | `like`, `reaction`, `reply`, `comment`, `mention`, `repost`, `follow`, `zap`, `dm`, `unknown` |
| `target_event_id` | 64-char hex / empty | Referenced event ID |
| `timestamp` | int64 (Unix sec) | Event/post timestamp |
| `message` | string | Reply/comment/zap note |
| `amount_msat` | uint64 / int64 | **Integer millisatoshis internally** (`amountSats = amount_msat / 1000`) |
| `verification_status` | enum | `verified_protocol`, `trusted_client`, `parsed_notification`, `unverified`, `unknown` |
| `notification_id` | string | Source Android notification key |

### NIP-57 Zap Verification Rules (`pixel-watch3/notifications.go`)

`verifyZapReceipt(event, expectedZapper)` enforces:
1. Valid NIP-01 event ID and Schnorr signature (`event.CheckID() && event.VerifySignature()`).
2. Strict BOLT #11 invoice amount decoding (`parseBolt11AmountMsat` with bech32 character validation and overflow guards).
3. Embedded kind `9734` zap request (`description` tag): if `amount` is present, it **must equal** the decoded BOLT11 millisatoshi amount; recipient `p` tag must match.
4. When `expectedZapper` (the recipient's LNURL zapper pubkey) is provided, `event.PubKey` must match it.
5. **Never trusts notification text or `description` amount alone**: mismatched or BOLT11-less receipts are marked `unverified` with `0` verified sats.

### Cross-Client Deduplication

Implemented on **both** the Android companion (`NostrEventModel.Deduplicator`) and the watch bridge (`alertDeduplicator` in `pixel-watch3/watch_bridge.go`):
- Sliding 120-second window keyed by `event_id` (when available) and canonical semantic key `(category, normalizedActor, amount_msat)` (for zaps) or `(category, normalizedActor, snippet)` (for comments).
- If the same 21,000 sat zap arrives through OUTKAST, Amethyst, and Primal, only **one** normalized event is forwarded and only **one** SpellboundFx animation plays.

## 4. Native Go ARM64 SpellboundFx (`pixel-watch3/spellbound_fx.go`)

Pure-Go procedural renderer running directly on Linux DRM/KMS (`/dev/dri/card0`) with zero JS runtime, zero WebView, zero video/GIF files, and preallocated linear HDR buffers (`fxSurface`):

- **Zap**: charge crackle → stepped branching descending leader → return stroke + damped shake + shock rings + ground arcs + ballistic sparks → **progressive electricity-written sats digits** formed cell-by-cell from `font5x7` → idle micro-arcs & labels → compact notification card.
- **Like**: energy comet tracing a parametric heart → spring bloom → neon rim + shock rings + burst sparks/mini-hearts → heartbeat & drifting mini-hearts.
- **Comment**: energy spark tracing a smooth speech-bubble outline → animated reply dots.
- **Mention**: expanding concentric OLED rim pulse waves.
- **Adaptive 60 FPS scheduling**: `WatchUIShell.Run` switches to a 16 ms monotonic frame cadence (`fxWakeCh`) only while an animation is active and the display is awake, reverting immediately to 1 s idle pacing (zero screen-off rendering).
- **Accessibility & Privacy (`config set`)**:
  - `fx_disabled` — disable animations completely (direct compact card).
  - `fx_reduced_motion` — static calm fade-in with zero lightning/shake/flash/particles.
  - `fx_no_flash` — keep procedural animation with zero full-screen luminance flashes.
  - `fx_disable_sats_scaling` — disable logarithmic sats intensity tiers (`0..4`).
  - `fx_hide_zap_amount` — mask exact sats figure as `ZAP`.
  - Automatic low-battery particle/branch reduction when `Battery.Low()` is true.
