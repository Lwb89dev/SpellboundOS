# SpellboundOS → RUNSTR Local-First Integration (Milestone M9)

## Architecture & Privacy Guarantee

```text
Pixel Watch 3 (SpellboundOS, 100% offline)
  └─ WorkoutManager records workout locally (stable UUIDv4 + origin + provenance)
  └─ BuildRunstrExportBundle() -> versioned `spellbound.runstr.workout.v1` JSON (+ GPX if GPS present)
       │
       │  Authenticated Encrypted BLE / USB transfer (`CHUNK_KIND_WORKOUT = 0x22`)
       ▼
SpellboundFit Companion (AOSP / de-Googled Android, zero Play Services)
  └─ RunstrImportBridge validates schema, UUIDv4, and SHA-256 content checksum
  └─ RunstrImportBridge.ImportLedger deduplicates strictly by `workout_uuid`
  └─ User-approved local export/handoff to RUNSTR (file/SAF or unsigned kind `1301` draft)
  └─ Optional Health Connect adapter only where installed (never required)
```

## Non-Negotiable Rules Enforced in Code

1. **Zero watch network calls**: SpellboundOS never contacts RUNSTR servers, Supabase, Lightning providers, or Nostr relays.
2. **Stable UUID deduplication**: Every watch workout gets an immutable RFC 4122 UUIDv4 (`workout_uuid`) and `origin: "spellboundos-pw3"`. Re-transferring or re-importing skips duplicates cleanly (`DUPLICATE_UUID_SKIPPED`).
3. **No fabricated workouts or sensors**: Unmeasured HR/GPS fields remain omitted (`has_gps_route: false`, `avg_hr` omitted).
4. **Explicit consent separation**: Every exported bundle hard-defaults to:
   - `local_import_only: true`
   - `publish_to_nostr: false`
   - `upload_gps_route: false`
   - `join_competition: false`
   Publishing, competitions, leaderboards, and Bitcoin/Lightning rewards remain 100% controlled by the user inside RUNSTR.
