---
name: survival-deadline
description: Implement a shared deadline for a survival-strategy game (an arrival, return, rally, or encounter timeout) as durable due work applied by the worker, or a world event as a calendar. Use when the active context imports context/genres/survival-strategy.md and something must resolve at a time even when every involved player is offline.
---

# Shared deadlines

A player's own queues and production don't need this: they advance on access (`survival-command`). Use this skill when the outcome affects shared state or other players and must happen on time without anyone calling an RPC. The compiled machinery is `internal/duework`; `internal/deposit` (`matureDeposit`) is the reference handler. Read both before writing a new kind. The genre invariants I6 to I9 are what this skill must satisfy.

## 0. Confirm it is due work, and confirm the store

Nakama's own guidance is to avoid background jobs and apply elapsed time when the player next calls (the core document's "Background work and shutdown"). So first ask whether the outcome can wait for the affected player's next request. If it changes only their own state, it is not due work: compute it in `advance` (`survival-command`). Due work is for an effect that someone else must see, or that must land on a player, while that player is offline.

The game document must record the worker tick, the claim expiry, the retry limit, and what happens to parked items. The store is `internal/duework` as it stands: system-owned records in the `due_work` collection, which is the storage engine, as Nakama recommends. Don't move it to a custom SQL table: Nakama's guidance is not to create tables or run hand-written SQL, because that gives up upgrade compatibility and clustering support.

| How it works | |
| --- | --- |
| Finding due items | `StorageIndexList` with `+value.due_at:<=N` every tick, plus a full `StorageList` scan on the first pass and once a minute (the index fills after `InitModule`, is bounded, and can miss items) |
| Atomic with the scheduling commit | Yes: `duework.Schedule` goes in the same `MultiUpdate` as the cause |
| Limits | The index is in memory. After a restart it loads at most `maxEntries` rows in key order, so size it above the worst case |
| Claims | A version-checked write, so two workers (two nodes) cannot both apply an item |

An item the index misses waits at most one scan interval, so a title with a tighter deadline than that records a shorter interval (`dueWorkSweepEvery`). If the pending queue could grow so large that the scan is too heavy, shrink the queue instead of changing the store: move whatever can wait for its owner into `advance`, and schedule one item for a batch (a world event, a wave) instead of one per player.

## 1. Add a kind

Pick a kind name and a payload type. The payload names the target key and the revision the item was scheduled against, and nothing the handler can look up. The ID is `dueWorkID(kind, parts...)` from the identifying parts of what is scheduled (an expedition ID and its phase, an event ID), so scheduling the same thing twice names the same record. Use the game's recorded source for `seq`.

## 2. Schedule in the same commit

The command that creates the obligation (a dispatch, a recall, a world event start) adds `duework.Schedule(...)` to its commit, next to the records and the receipt (`survival-command`, step 3). A recall bumps the target's revision and schedules the new item. The old item becomes stale by revision and needs no deletion (I6).

## 3. Write the handler

A `dueHandler` returns a `dueEffect` and never commits. The worker commits the effect together with the delete of the due record, so applying and marking done are one transaction (I8). In the handler:

1. Read the target and every record the outcome affects (tile, bases) with `StorageRead`.
2. If the target's phase or revision no longer matches the payload, return `dueEffect{}`: the item is stale or already applied, and the worker deletes it.
3. Compute the outcome with a pure `resolve<Kind>(in, dueAt, rules)` using the state as of `w.DueAtUnix`, not the current time (I7).
4. Return every affected record as a version-checked write in `Writes` (with the version you read), any wallet changes in `Wallets`, and notifications and publishes in `After`.

Register the kind in `InitModule` with `Worker.Handle` before `Worker.Register` (the order in `main.go`). If the handler hits a version conflict the worker leaves the claim to expire and tries again, up to the retry limit; after that the item is parked as `failed` and logged.

## 4. Order

The worker tries the items it lists in `(due_at, seq, id)` order, one at a time, so work on one resource never overlaps (I9). An item that fails is retried on a later pass, so a later item can be applied first. If one item must not overtake another (an arrival and the battle it causes), make them one item, or have the later handler read the earlier item's result and return an error until it is applied. If a title parallelises the worker, partition by the resource key so one resource is still applied sequentially.

A parked item (state `failed`) stays in storage with its payload and is logged at error level. The worker's scan re-drives it after `dueWorkRedriveAfter` (ten minutes) with fresh attempts, so a transient fault never strands what the item protects, such as units away on an expedition. A permanent fault (a bad payload, a removed kind) is logged again at each round, and the game fixes its cause. Parked items count against the index cap until they succeed.

## 5. World events and threat waves: a calendar, not due work

Things that happen to every player on a shared schedule (a blizzard, a thaw, a raider wave) are **not** due work. They are `eventRule`s in the tuning (`events.go`): each repeats every `PeriodSeconds`, starting at `OffsetSeconds`, and is active for `DurationSeconds`. What is active at any moment, and when the next change comes, are pure functions of the time, so there is nothing to store, nothing to schedule, and no fan-out over players. A base that has been away for days finds out what it missed the next time it is advanced.

- **Rate events** change production (`ProductionPct`) or upkeep (`UpkeepPct`) while active. `advance` splits its interval at every change, so each stretch uses the rates in force during it. The split points are absolute times, so advancing in one step or many splits at the same places and gives the same base (I2, I3, I13).
- **Waves** (a rule with a `WaveEnemyID`) also attack: at each start every base that is not shielded at that moment is raided by the enemy, with the base's own garrison defending (`applyWave`). The fight's seed comes from the event, when it started, and the base's position (`waveSeed`), so it is the same however the base is advanced to that time. It is not secret: the outcome depends only on numbers the player can see, and all they can do about it is build a stronger garrison. A raided base is told in its reports, shielded for a while (so waves do not chain), and loses loot above its vault.
- `get_events` shows a client what is active and what is coming in the next two days.

Use due work instead only for something that happens to specific records at a specific time and that other players' state depends on (an arrival, a rally), as in steps 1 to 4.

## Tests

- **Pure:** the outcome of an item at its due time, given the state then, regardless of when it is processed.
- **Stale:** a recall before arrival leaves the arrival as an empty effect.
- **Twice:** applying the handler to the state after it has been applied gives an empty effect.
- **Order:** equal due times resolve by `seq`.
- **Live, via `/nakama-verify` when the user asks:** schedule, wait past due with the player offline, and confirm each record changed once.

## Done means

- [ ] The store and worker policies are recorded in the game document.
- [ ] The item is written in the same commit as its cause (I4).
- [ ] The handler checks phase and revision, uses due-time state, and returns an effect without committing (I6, I7, I8).
- [ ] The kind is registered before the worker starts, and `shutdown_grace_sec` is set.
- [ ] The index is sized above the worst-case number of pending items, and the scan interval meets the tightest deadline.
