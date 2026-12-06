# internal/survival

This package is the survival-strategy genre's compiled core. Before changing it, read `context/genres/survival-strategy.md` (from the repository root): it defines the terms, the records, and the numbered invariants I1 to I14 that reviews cite. The client contract is `.claude/skills/survival-command/contract.md`; a change to an RPC, a notification code, or a battle op code changes that file too.

## Where code goes

- **Pure rules** take state, a request, `now`, and `tuning`, and return new state. They never see `nk`, the clock, or Nakama types, and they get table-driven tests at their boundaries. Files: `state.go`, `items.go`, `requirement.go`, `advance.go`, `events.go`, `build.go`, `hero.go`, `combat.go`, `explore.go`, `mission.go`, `expedition.go`, `attack.go`, `alliance.go`, `rally.go`, `battle.go`, `encounter.go`, `worldmap.go`, `settle.go` (its rules; the storage checks at the end are glue).
- **Nakama glue** reads, calls a pure rule, and commits once: `rpc.go` (the shared command runner), `commands.go`, `*_rpc.go`, `*_due.go` (including `mission_due.go`), `alliance_mirror.go`, `battle_match.go`. Glue is verified at runtime with `/nakama-verify` (the smoke script), not by mocking `nk`.
- **Numbers and names** live only in `tuning.go`, `roster.go`, and `profiles.go`. They are placeholders: no title-specific value belongs here.

## Which skill for which change

| Changing | Skill |
| --- | --- |
| A base command (build, train, heal, cancel), receipts, the command runner | `survival-command` |
| Due work, deadlines, the world-event calendar and waves | `survival-deadline` |
| Dispatch, march, arrival, gathering, recall, return | `survival-expedition` |
| Heroes: rarity, class, recruit, levels, stars | `survival-hero` |
| Guardians, the exploration path, the mission board, attacks, protection, incoming marks, live battles | `survival-encounter` |
| Regions, markers, visibility, streams | `survival-map` |
| Alliance roster and roles, projects, rallies, the group mirror | `survival-alliance` |

## Rules that are easy to break

- One transition, one commit: the base, the receipt, and any due work or other records go in the same batch, each under the version it was read at.
- A timed step advances a base to its due time, never to now, and a command waits (`errSettling`) while an earlier step is unapplied.
- Every storage key built from IDs must fit 128 bytes at worst-case lengths: add new keys to `keys_test.go`.
- Anything another player is shown goes through a view type in `worldmap.go`; seeds, unit counts, and expedition IDs never leave the server.
