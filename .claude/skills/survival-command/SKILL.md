---
name: survival-command
description: Implement a survival-strategy base command (build, train, research, assign workers, heal, speed up, cancel) with offline advance, request receipts, and one atomic commit. Use when the active context imports context/genres/survival-strategy.md and a feature changes one player's base.
---

# Base command

Follow the `nakama-feature` skill for the contract, registration, and checks. This skill adds the genre's command shape, and the shape is compiled code: `internal/survival` holds it: `state.go` the base, `advance.go` the `advance` rule, `build.go` the `startBuild` and `cancelBuild` rules, and `rpc.go` `commandRPC`, which gives any new rule the identity check, receipt, advance, one atomic commit, and bounded retry. **To add a command, write its pure rule and request and outcome types in a new file in `internal/survival` (beside `build.go`), add a small `rule` adapter like `startBuildRule`, and register it in `survival.Register`.** `internal/deposit` is the reference for the version with a wallet and due work. Extend the existing `base` and `tuning` types rather than writing new ones; the sections below describe what they must keep. The genre document's invariants (I1 to I14) are the rules this skill must satisfy, and the game document supplies names, numbers, and decisions. Ask for any decision the genre's table lists that the game document does not settle.

## 1. The base

The base is one object per player and world: collection and key per the game's key scheme, owner = player, read 1, write 0, and its collection (`survival.Collection`) in the `exposure.Register` list. Keep these fields and add the title's:

```go
type base struct {
	Balances   map[string]int64 `json:"balances"`   // integer units at the game's scale (I3)
	Remainders map[string]int64 `json:"remainders"` // carried fractions, so advancing often equals advancing once
	Workers    map[string]int64 `json:"workers"`    // assignment -> count
	Buildings  map[string]int64 `json:"buildings"`
	Units      unitCounts       `json:"units"`      // ready, wounded, away
	Queues     []queueEntry     `json:"queues"`
	ProtectedUntilUnix int64    `json:"protected_until"`
	AdvancedAtUnix     int64    `json:"advanced_at"`
	Revision           int64    `json:"revision"` // bumps on every change; clients reconcile against it
}

type queueEntry struct {
	JobID        string           `json:"job_id"`
	Target       string           `json:"target"`
	Quantity     int64            `json:"quantity"`
	Reserved     map[string]int64 `json:"reserved"`
	FinishUnix   int64            `json:"finish_unix"`
	RuleRevision int              `json:"rule_revision"` // which tuning priced it
}
```

Use `receipt.Read` and `receipt.Write` from `internal/receipt` for the receipt. Do not add a receipt type of your own.

## 2. Pure rules

Write the rules as functions of explicit state and time, with the genre's signatures:

- `advance(b base, now time.Time, rules tuning) base` accrues production and upkeep and completes due queue entries in time order. It splits the interval at every completion, cap hit, upkeep shortage, and protection change, so each segment uses the inputs in force during it (I2, I13).
- `<cmd>(b base, req <cmd>Request, now time.Time, rules tuning) (base, <cmd>Outcome, error)` validates against the already-advanced base and returns the new base and the outcome, which carries the cost charged. A rejection is a `*runtime.Error` (code 9 for unaffordable, 3 for invalid input).

Tests, table-driven, with a controlled `now`:
- Advancing at many points between t0 and t1 equals advancing once at t1, including across a rate change and across the point where upkeep exhausts a stock.
- A job finishing exactly at `now` is complete, and one second later is not.
- A cap reached mid-interval stops accrual at the cap.
- A command that can't be afforded after advancing is rejected with code 9 and leaves the base unchanged.
- Equal-time completions resolve in the game's recorded order.

## 3. One attempt

Follow `openDepositOnce`:

1. Read the base and the receipt in one `StorageRead` and find each with `rpcutil.FindObject`.
2. `receipt.HashArgs`, then `receipt.Check`. A found receipt returns the recorded outcome and applies nothing.
3. `advance`, then the command rule, then `Revision++`.
4. Commit in one `MultiUpdate` (or `StorageWrite` when no wallet changes): the base with the version you read (`"*"` if absent), the receipt via `receipt.Write`, and any due work via `duework.Schedule` (`survival-deadline`). Include any shared record the command touches, version-checked, in the same commit (I4).
5. The caller wraps the attempt in `rpcutil.RetryOnConflict` with the game's retry limit, validates the request ID with `receipt.ValidRequestID`, and sends notifications only after the commit.

## 4. Speed-up, cancel, and heal

These are commands on the same record and follow the same attempt:

- **Speed-up:** advance first, then check the job ID and that the job is still queued, then charge and move `FinishUnix` under the game's refund and cost policy. Never charge for a finished job.
- **Cancel:** advance first, then check the job is still queued, release `Reserved` to the balances, and remove the entry in the same write. A cancel and a completion race on the base's version, so exactly one wins (I10).
- **Heal:** a queue whose capacity is the game's healing capacity. Moving a unit from wounded to ready, or discarding it past the overflow rule, happens in the completion step of `advance` (I2).

Add a test that reserve, cancel, and complete conserve resources and units: the sum of balances, reserved, and spent is unchanged by a cancel.

## 5. Reads

A read RPC (`get_base`) advances the base before returning it and writes it back only if the game's persist-on-read decision says so. Either way, two reads at the same `now` agree. Return the caller's own base only (I12).

## Client contract

[contract.md](contract.md) lists every RPC with its request and response, the notification codes, and the battle match's op codes. A game copies what it uses into its game document's Client contract table, and updates it whenever one changes.

## Done means

Everything in `nakama-feature`'s checklist, plus:

- [ ] `advance` runs before the rule, and its additivity is tested (I2, I3).
- [ ] The base, receipt, and any due work commit together, a duplicate returns the first outcome, and reuse with different arguments is rejected (I4, I5).
- [ ] Every shared record touched is version-checked in the same commit.
- [ ] Reservations are released or consumed exactly once, including cancel (I10).
- [ ] The base collection is in the `exposure.Register` list.
- [ ] Every "the game's" choice used above is a row in the game document.
