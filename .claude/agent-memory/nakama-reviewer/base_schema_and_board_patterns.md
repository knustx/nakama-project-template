---
name: base-schema-and-board-patterns
description: Recurring weak spots when the base record's JSON shape changes (moved/removed fields, zero-value legacy fallbacks) and in calendar steps inside advance (mission board refill); check on any change to state.go fields or a new split point in advance
metadata:
  type: project
---

Reviewed 2026-12-06 (items, exploration, mission board; feature/four-resource-slots). Verified with probe tests in a scratchpad copy of the repo (rsync without .git, `go test -mod=vendor -run Probe`).

- Moving or removing a base field (heroState.Shards -> base.Items["shard_<id>"]) with no decode-time migration: bases are decoded with plain `json.Unmarshal`, which ignores unknown keys, so the old value vanishes at the next commit (any command or due handler). Look for a legacy decode-only field folded into the new place. Also check StartBuildings/StartBalances changes that legacy bases never receive (e.g. hq level 1).
- A zero-value legacy fallback that reads a field the loop itself moves: `nextRefill` with BoardRefilledUnix == 0 uses AdvancedAtUnix, so when an event boundary or job lands on the refill second the event/job branch advances AdvancedAtUnix to it and the refill is skipped; with a calendar hitting every refill second it never refills (probe). It stays additive (I3), it is just lost. Pin the fallback once at the start of advance instead.
- New split points in advance: check the tie order is total (event, job, refill) and that each branch strictly progresses its own cursor; the refill cursor is BoardRefilledUnix, not AdvancedAtUnix.

Not defects (verified): board refill split is additive across cuts including ties with events and tower completions; cloneBase deep-copies Items, Missions[].Reward and Expedition.Reward; nil Items/Missions from old JSON are safe (grant/refill/clone handle nil); mission march life cycle (start, recall release, stale arrival, defeat release, reward on expedition granted once by finishReturn) is consistent and covered by overdueStep.
