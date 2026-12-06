---
name: encounter-map-patterns
description: Recurring weak spots in interactive encounters (battle match, encounter record) and the shared-map reads (markers, index plus scan fallback, region streams)
metadata:
  type: project
---

Reviewed 2026-12-05 (internal/survival encounter*.go, battle*.go, worldmap*.go). The apply-once core held up: encounterCommit deletes the encounter under its read version in the same MultiUpdate as a version-checked base write, so match vs timeout cannot both apply (the base write fails first with ErrStorageRejectedVersion). Weak spots to re-check on any change here:

- Seed-derived randomness shared across two features: `battleRound` round 0 uses `newRand(seed+0)`, the same stream `resolveCombat` uses for the auto-fight, so the live battle leaks the auto-fight roll (a client can peek, then let the timeout decide). Look for any new feature that reuses `seed` directly instead of a per-purpose derivation.
- In-memory match state is the only record of battle progress, and a match that idles out (60 s with no presence) or is lost lets `start_battle` open a fresh match from round 0 with the same seed. The player already saw those rolls, so replay is an information exploit, not just a recovery path. Look for any "start over" recovery that reuses a seed.
- Match labels are listable by any client through ListMatches (no before-hook on it). A label that holds a user ID or expedition ID leaks it. Check labels on every new authoritative match.
- `listMarkers` falls back to a full scan only when the index returns zero rows: an empty region triggers a bounded-but-large DB scan on every call (amplification), and a partially loaded index returns a partial view with no fallback.
- `watch_region` validates only the region range, not the viewer's visibility, so hints leak event timing for regions the viewer cannot see, and there is no cap on watches.
- Marker copies of base fields (AllianceID) go stale: march markers are written once at dispatch, so an alliance change leaves in-flight markers with the old alliance.
- Result paths that change a tile (interactive finish, timeout) must call `publishRegion` after the commit like handleArrive does; the new paths forgot.

Not defects (verified): marker delete in the same commit as the return (no-op when absent); recalled marches keep their marker until the return handler deletes it; guards use strict `<` so an item never blocks itself; the encounter and base writes are one commit so a restart cannot leave `engaged` without an encounter and timeout.
