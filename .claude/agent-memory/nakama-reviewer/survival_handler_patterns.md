---
name: survival-handler-patterns
description: Recurring weak spots when a survival due-work handler (expedition arrive/return and similar) commits through duework; check on any new handler
metadata:
  type: project
---

Reviewed 2026-12-05 (internal/survival expedition_due.go, rpc.go). The commit shape held up: handler returns base + tile + next due write, worker commits with the versioned delete, revision check makes stale items no-ops, recall vs arrival is consistent in both orders (recall needs now < ArriveUnix, arrival needs phase marching and revision match).

Weak spots to re-check on every handler:

- A handler error is counted as an attempt and the item is retried on the next 1s tick, so 5 transient errors (about 5 seconds of DB trouble) park it forever. For an expedition the units stay Away (I10) and recall is rejected after ArriveUnix, so no RPC repairs it. Look for backoff or an inline settle path.
- Handlers advance the base to the due time, but the base may already be advanced past it by a player command (or by get_base after downtime, before the worker's backlog is applied). advance() correctly no-ops backwards, so time never reverses, but the credit (cargo) lands after production and shortage were computed without it (I7, I13). Small per case, unbounded window after downtime.
- Handlers read `defaultTuning()` at apply time, so a retune changes in-flight expeditions; queue jobs carry RuleRevision, expeditions do not.
- A version conflict never counts an attempt (release(false)), so a conflict that can never resolve spins every tick without parking. Only matters if a read silently returns nothing for an object that exists (see the unconfirmed system-owned StorageRead question).

Not defects (verified): due IDs `kind:user:exp:rev` cannot collide between the recall return and the arrival-generated return (mutually exclusive by phase); keys stay under 128 chars (122 max); tile "*" create race resolves through ErrStorageRejectedVersion and a retry that re-reads; base JSON decoding is additive (missing units/expeditions/kind decode to zero values and cloneBase makes non-nil slices).

Update 2026-12-05 (later): duework now has a sweep redrive (parked items retry after 10 min with fresh attempts), so "parks forever" is softened to "units stay Away and commands return ABORTED for at least 10 minutes". errSettling returned from a handler also burns an attempt.
