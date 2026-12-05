---
name: survival-deadline
description: Implement shared deadlines for a survival-strategy game (expedition arrivals, returns, sieges, world events) with durable due events, a background worker, claims, and idempotent application. Use when the active context imports context/genres/survival-strategy.md and something must resolve at a time even when every involved player is offline.
---

# Shared deadlines

Private deadlines (a player's own queues and production) don't need this: they settle on access (`survival-command`). Use this skill only when the outcome affects shared state or other players, and must happen on time without anyone calling an RPC.

## 0. Confirm the due-event store

The game document must record it. If it doesn't, present the two options and ask:

| | System-owned storage collection plus storage index | Custom PostgreSQL table |
| --- | --- | --- |
| Finding due events | `nk.StorageIndexList` on an index with a sortable `due_at` field. Check the query and sort syntax in the Nakama storage-search docs for 3.42. | `SELECT ... WHERE due_at <= $1 AND state = 'pending' ORDER BY due_at, seq LIMIT n FOR UPDATE SKIP LOCKED` |
| Atomic with the scheduling transition | Yes: the event is written in the same `StorageWrite` or `MultiUpdate` as the expedition. | No: a separate transaction. Schedule the event after the commit, and keep a sweep that recreates missing events from expedition records. |
| Limits | The index is in memory, capped by `maxEntries`, and rebuilt at startup. Size it above the peak number of pending events. | The plugin owns the DDL and migrations (idempotent `CREATE TABLE IF NOT EXISTS` in `InitModule`). |
| Claims | A version-checked write of `claim_owner` and `claim_expires_at` | Row lock in the claiming transaction, plus `claim_expires_at` for crash takeover |

When asked, recommend the storage collection when atomic scheduling matters most and pending volume fits comfortably under the index cap. Recommend the table when volume is large or ordered claiming under contention matters more.

## 1. Due-event record

```go
type dueEvent struct {
	EventID        string `json:"event_id"`        // deterministic: "<expedition_id>:<phase>:<revision>"
	Kind           string `json:"kind"`            // "arrival", "return", ...
	DueAtUnix      int64  `json:"due_at"`
	Seq            int64  `json:"seq"`             // tie-break for equal due times, per the game's recorded order
	TargetKey      string `json:"target_key"`      // the expedition record
	TargetRevision int64  `json:"target_revision"` // the revision this event was scheduled against
	LockKey        string `json:"lock_key"`        // resource that must be applied one at a time, e.g. the tile
	State          string `json:"state"`           // pending | claimed | done
	ClaimOwner     string `json:"claim_owner"`
	ClaimExpires   int64  `json:"claim_expires_at"`
}
```

The deterministic `EventID` lets the effect's commit include an "applied" marker (version `"*"` on key `EventID`), so applying an event twice changes nothing.

## 2. Schedule in the same commit

The command that creates or changes the expedition (dispatch, recall) writes the expedition and its due event together, using the `survival-command` pattern. A recall bumps the expedition's revision and schedules a return. The old arrival event becomes stale by revision and doesn't need to be deleted.

## 3. Apply one event (idempotent)

1. Read the event, its target, the records it affects (tile, settlements), and the applied marker.
2. If the marker exists, or `target.Revision != event.TargetRevision`, or the target's phase doesn't match, mark the event done and stop: it's a repeat or stale.
3. Compute the outcome with a pure rule, using state as of `event.DueAtUnix`, not the current time.
4. In one commit, write every affected record (version-checked), the applied marker (`"*"`), and the event as done.
5. After the commit, notify the affected players and publish the change to viewers of the region.

Events with the same `LockKey` are applied in `(DueAtUnix, Seq)` order and never concurrently. With a single worker goroutine, apply them sequentially per pass. With concurrency, partition by `LockKey`.

## 4. The worker

```go
// In InitModule:
workerCtx, stopWorker := context.WithCancel(context.Background())
done := make(chan struct{})
go func() { defer close(done); runDeadlineWorker(workerCtx, logger, nk, db) }()
if err := initializer.RegisterShutdown(func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule) {
	stopWorker()
	select { case <-done: case <-ctx.Done(): }
}); err != nil {
	stopWorker()
	return err
}
```

- `runDeadlineWorker` loops on a ticker (the game's resolution granularity, often 1 second). Each pass claims a bounded batch of events with `due_at <= now` (and expired claims), and applies each one with step 3. A claim failing its version check means another pass has it: skip.
- On startup, the first pass is the overdue reconciliation, so no separate code path is needed.
- Add `shutdown_grace_sec: <n>` at the top level of `local.yml`, or the shutdown hook never runs.
- Log and continue on a per-event error. Leave the claim to expire so a later pass retries. Count retries and park an event (`state: "failed"`) after the game's limit, rather than looping forever.

## Tests

- **Pure:** the outcome of an event at its due time, given the state then, regardless of when it's processed.
- **Stale:** a recall before arrival leaves the arrival as a no-op.
- **Order:** two arrivals on one tile with equal `due_at` resolve by `Seq`.
- **Crash:** a commit followed by the worker stopping before it marks anything else; rerunning gives one outcome, thanks to the applied marker.
- **Live, via `/nakama-verify` when the user asks:** dispatch, wait past due, and confirm the tile, expedition, and settlement changed once.

## Done means

- [ ] The store decision is recorded in the game document.
- [ ] Every event is scheduled atomically with its transition, or a recovery sweep exists.
- [ ] Application is idempotent (applied marker plus revision check) and uses due-time state.
- [ ] Per-lock ordering is enforced, and claims expire and are taken over.
- [ ] The worker starts in `InitModule`, stops in `RegisterShutdown`, and `shutdown_grace_sec` is set.
