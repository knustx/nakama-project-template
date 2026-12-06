---
name: survival-pvp-alliance-patterns
description: Recurring weak spots in survival attack, rally, and alliance code (multi-base commits, Incoming marks, group side effects); check on any change that writes several bases or calls nk.Group*
metadata:
  type: project
---

Reviewed 2026-12-05 (internal/survival attack*.go, rally*.go, alliance*.go, settle.go). Held up: every cross-base write carries the version it was read at; kick vs contribute is closed because every command rewrites the caller's own base and kick rewrites the target's base (the epoch guard is redundant but harmless); exposure list covers all survival collections and all ten group-mutating before-hooks; dispatch/arrival/recall/cancel all add or remove the defender's Incoming consistently.

Weak spots to re-check on every change:

- A multi-base commit assumes the bases are distinct. The rally target can also be a member (join_rally has no target/friendly-fire check; friendly fire is only checked at launch), so the same key is written twice in one commit (resolve and cancel). A version conflict never counts an attempt in duework, so it spins forever and every member stays settling. Look for "two roles, one player" in any new multi-party flow.
- Cross-record marks (defender `Incoming`) are cleared only by the paths that know about them (arrival, recall, cancel). A stale arrival (attacker base or expedition gone) returns an empty effect and leaves the mark, which locks the defender out through overdueStep. A stale handler must also clean up the other party's mark.
- Pro-rata splits of two quantities (dead, wounded) are each exact in total but not bounded per member: dead+wounded can exceed a member's committed units (weights [1,1,1], loss 2 of 3). Check per-component splits against each member's own cap.
- Group side effects (kick, leave, promote, join) run in or after the rule, outside the commit, and a replayed request ID returns the receipt without re-running them. Promote reads state then calls GroupUsersPromote before commit, so concurrent duplicates both promote (second may go admin to superadmin; unconfirmed Nakama semantic).
- Defender-side mutations (Incoming add or remove, kick clearing a cache) do not bump base Revision, though state.go says it bumps on every change.
- Request IDs double as expedition, Incoming, and rally keys: removeIncoming matches by ID only, rally keys are global.

Not defects (verified): MultiUpdate delete-version mismatch is a plain error (rally cancel racing a join returns 13 not 10, minor); cancel does not advance other members' bases on purpose.
