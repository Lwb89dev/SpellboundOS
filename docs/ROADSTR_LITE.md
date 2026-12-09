# Roadstr Lite — Fully Offline Navigation (Milestone M10)

Roadstr Lite provides both smartphone-assisted turn-by-turn navigation (Mode 1) and standalone offline watch routing with zero network access (Mode 2).

## Mode 1 — Companion Navigation

- Extends `PROTO_NAV_UPDATE` / `PROTO_NAV_CLEAR` from `SpellboundFit` (`RoadstrParser.java`).
- Distinct tactile haptics in `pixel-watch3/haptics.go` for `left`, `right`, `arrive`, and `off-route` indications.

## Mode 2 — Standalone Offline Watch Navigation (`pixel-watch3/roadstr_lite.go`)

- **Zero watch Internet traffic**: the smartphone companion prepares and transfers checksummed `.sbmap` offline region packages (`CHUNK_KIND_MAP = 0x23`) containing metadata (`region_id`, `bbox`, `version`, `license`, `attribution`, `profiles`, `sha256`), compact graph (`nodes`, `edges` with `walking_ok`/`cycling_ok`/`hiking_ok` and `one_way`), and local `pois`.
- **Native Go ARM64 A* Router**: computes routes offline for `walking`, `cycling`, and `hiking`, generating bearing-based turn-by-turn maneuvers (`straight`, `slight-left`, `left`, `sharp-left`, `slight-right`, `right`, `sharp-right`, `uturn`, `arrive`) and ETAs.
- **Offline Rerouting & Arrival**: detects off-route cross-track deviation (>35 m) and automatically recalculates an offline route from the nearest graph node; detects arrival within 20 m.
- **Explicit Location Source Transparency**: reports `loc_src=gnss` vs `loc_src=unavailable` on both telemetry and the 2D OLED HUD — never silently substitutes phone location as standalone watch GNSS.
- **2D Circular OLED Map Renderer (`RenderRouteMap2D`)**: draws background road network, green active route polyline, orange destination pin, white GNSS marker, maneuver banner, distance/ETA, and location source cleanly clipped to `408×408` / `456×456`.
