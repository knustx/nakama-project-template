---
name: world-events-and-keys-patterns
description: Recurring weak spots in advance()-time world events/waves, derived storage keys, and alliance-record role checks; check on any new in-loop effect, ID concatenation, or alliance command
metadata:
  type: project
---

Reviewed 2026-12-05 (second round: events.go + advance.go, alliance rewrite, rally fixes). Verified by running probe tests in a COPY of the repo under the scratchpad (rsync without .git, then `go test -mod=vendor`), never in the repo.

- Derived keys overflow the 128-byte storage key: `rallyIDFor` = leader(36)+":"+request id, and `scheduleReturn` builds `expedition_return:<user>:<expID>:<rev>` (56 + len(expID) + digits). Any request id of 35+ chars (a UUID) makes the rally's return write 130+ bytes, so resolve and cancel fail forever and every member and the target stay locked. Compute worst-case key length for every new ID scheme; there is no key-length test. DB column limit is unconfirmed in the vendored interfaces (ask nakama-runtime-expert).
- In-loop event rules in `advance`: `nextEventChange(b.AdvancedAtUnix)` is strictly after, so if a queued job finishes exactly on an event start the job branch leaves AdvancedAtUnix == boundary and that start is never applied (wave dodge by timing a job to the second). Any effect applied "at a boundary" must be safe when AdvancedAtUnix already equals it.
- State that expires with time (hero wound recovery) is refreshed only at the END of `advance`, but waves read it mid-loop, so advancing once differs from advancing in pieces (I3). Any new mid-loop reader of time-expiring state needs the expiry applied first.
- I11 gap: rally launch/join/cancel read the alliance record for the role but never write it back under its version. Kick/leave are covered only because they rewrite the caller's base; demote does not, so a demoted officer's in-flight launch still commits.
- Alliance admission is open and member markers are always visible, so joining and leaving an alliance scouts its bases and march destinations at no cost.
- `get_region` scan fallback hard-fails above markerScanPages*markerScanPage (10,000) markers while the index cap is 200,000, so for 2 minutes after each start the map is down on a large world.

Not defects (verified): `clearStaleIncoming` only removes a mark whose (attacker, id) has no live marching expedition, ids are unique per user so it cannot clear a legitimate pending mark; pruneStaleIncoming only matters after a 24h worker stall; loop count for a 1-year gap is about 1,700 and every iteration makes progress (nextChange is always > t, duration == period is valid); runCommand's delete-conflict conversion is safe against double effect because the commit rolls back whole and a repeat hits the receipt (only the "logged there" comment is false: commandRPC does not log the ErrStorageRejectedVersion branch).
