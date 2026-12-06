---
name: survival-expedition
description: Extend or adapt survival-strategy expeditions (dispatch, march, arrival, gathering, recall, return) built on a base, tile records, and due work. Use when the active context imports context/genres/survival-strategy.md and a feature changes how units leave a base to act on the shared map.
---

# Expeditions

The compiled reference is `internal/survival/expedition.go` (pure rules) and `expedition_due.go` (the due-work handlers). Read both first: this skill explains how they fit together and what to change for a title. Follow `survival-command` for commands and `survival-deadline` for handlers. The invariants it leans on are I4, I6, I7, I8, I10, and I12.

## What exists

| Step | Code | Kind |
| --- | --- | --- |
| Dispatch | `dispatch` and `dispatchRule` (RPC `dispatch_expedition`) | A command: moves units ready to away, creates the expedition, schedules the arrival, in one commit |
| Arrival | `arrive` and `handleArrive` | Due work: gathers from the tile, turns the party round, schedules the return |
| Recall | `recall` and `recallRule` (RPC `recall_expedition`) | A command: turns a marching party round, bumps its revision, schedules the return |
| Return | `finishReturn` and `handleReturn` | Due work: credits the cargo and loot, frees the survivors, moves the wounded, wounds a hero that lost, removes the expedition and its map marker |
| Attack, rally | `attack`, `launch_rally` | The same machinery with a player as the target (`survival-encounter`, `survival-alliance`) |
| Mission march | `start_mission` on a march mission | Kind `mission`: `launch` to the mission's spot, `arriveMission` (due kind `mission_arrive`) decides a no-loss power check, and `finishReturn` grants the reward it carries; a recall frees the mission (`survival-encounter`) |
| Interactive fight | `engage`, `finishEncounter` | A guardian fight played out live instead of decided on arrival (`survival-encounter`) |

Every transition is a pure function. Every timed step advances the base only to its own due time, and only when no earlier step on that base is unapplied (`advanceTo`); a command that finds a step overdue waits for it (`settle.go`). The handlers only read state, call it, and return the records to commit: they never commit (the worker commits the effect together with the delete of the due record, I8).

## How the invariants are met

- **One commit (I4):** dispatch writes the base, the receipt, and the arrival's due work in one batch (`runCommand` appends the rule's extra writes). Arrival writes the base, the tile, and the return's due work in the worker's one commit.
- **Stale work (I6):** every expedition has a `Revision`, and each due item carries the revision it was scheduled against. A recall bumps it, so the arrival scheduled earlier finds a different revision and returns an empty effect. It is never deleted by hand.
- **Due-time state (I7):** the handlers advance the base to the item's due time, not to now, before applying the step. A party that arrived at 10:00 finds the base as it was at 10:00 even if the worker runs at 10:02. Recall is rejected from the arrival second on, even if the worker has not applied the arrival yet: the arrival is authoritative.
- **Apply once (I8):** the phase check (`marching`, then `returning`) plus the revision makes a second application an empty effect, and the due record is deleted in the same commit as the first.
- **Reservations (I10):** units only move between `Ready` and `Away`, and `Away` always equals the sum of the expeditions' units. `unitsAccountedFor` in the tests checks this across dispatch, arrival, recall, and return.

## Decisions to record before adapting it

The genre document's Decisions table lists them; the code's placeholders show one answer for each:

- **Where an expedition lives.** Here it lives inside its owner's base, so dispatch, recall, and return are single-record commands guarded by the base's version, and only the tile is shared. Move it into a system-owned record (read 0, owner ID in the value) when other players must see marches (`survival-map`). That makes each step touch two records, both version-checked in one commit.
- **Map model and tile creation.** Tiles are created on first arrival, with version `"*"`. A title with a designed map seeds its tiles at startup (idempotently, with `"*"`) and keeps `newTile` for defaults.
- **Cargo and storage caps.** `finishReturn` credits cargo without clamping to the storage cap. A title may clamp, or hold the overflow on the expedition until there is room.
- **Arrival conflicts.** Two parties arriving at the same tile resolve in the worker's `(due, seq, id)` order, one at a time, each gathering from what is left. A title that wants a fight instead hands the arrival to `survival-encounter`.
- **Gathering shape.** Here it is instant at arrival: `min(tile stock, units x carry)`. A title with timed gathering schedules a depletion item for the time the smaller of stock and capacity runs out, and computes the gathered amount with one pure function at the effective time, so recall and depletion agree.
- **Limits.** `MaxExpeditions`, the map size, march speed, and the carry capacity are placeholders in `tuning.go`.

## Adding a step

Write the pure function first, with the phase table in its tests: every allowed transition, every disallowed one rejected, a stale event a no-op, and units conserved. Then a due-work handler that reads, calls it, and returns the effect. Register its kind in `survival.Register`. A step that schedules the next one adds `duework.Schedule` to its effect's writes.

## Tests to keep passing

- `dispatch`: bounds, limits, units moved, base unchanged on rejection.
- `arrive`: cargo is the smaller of stock and capacity, an empty tile still sends the party home, two parties never gather more than the tile held, stale (revision, unknown, already applied) changes nothing.
- `recall`: allowed one second before arrival, rejected from arrival on, a recall makes the scheduled arrival stale.
- `finishReturn`: cargo credited exactly once, units conserved, a recalled party credits nothing.
- A full round trip with production running in the middle.

## Done means

- [ ] Every transition is a pure function with its phase table tested, and `Away` equals the sum of the expeditions' units after each.
- [ ] Dispatch commits units, expedition, due work, and receipt together (I4, I10).
- [ ] Every timed step checks phase and revision and uses due-time state (I6, I7).
- [ ] A step's effect and its due record's delete commit together (I8).
- [ ] Non-owner reads are filtered (I12).
- [ ] The decisions above are rows in the game document.
