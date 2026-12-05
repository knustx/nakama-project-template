---
name: survival-command
description: Implement a survival-strategy settlement command (build, train, research, assign workers, speed up, cancel, contribute) with offline production settlement, request receipts, and one atomic commit. Use when the active context imports context/genres/survival-strategy.md and a feature changes a player's settlement.
---

# Settlement command

Follow the `nakama-feature` skill for the contract, registration, exposure hook, and checks. This skill adds the genre's command shape. The game document supplies names, numbers, and the decisions the genre document lists. Ask for any it doesn't settle.

## State shapes

```go
// Server-owned: collection "settlement", key = world ID, owner = player, read 1, write 0.
type settlement struct {
	Balances      map[string]int64 `json:"balances"`       // integer milli-units: no float drift
	Remainders    map[string]int64 `json:"remainders"`     // fractional carry, so settling often == settling once
	Workers       map[string]int64 `json:"workers"`        // assignment -> count
	Queues        []queueEntry     `json:"queues"`
	SettledAtUnix int64            `json:"settled_at_unix"` // last settlement time
	Revision      int64            `json:"revision"`       // bumps on every change; clients reconcile against it
}

type queueEntry struct {
	JobID        string           `json:"job_id"`
	Slot         int              `json:"slot"`
	Target       string           `json:"target"`
	Quantity     int64            `json:"quantity"`
	Reserved     map[string]int64 `json:"reserved"`
	FinishUnix   int64            `json:"finish_unix"`
	RuleRevision int              `json:"rule_revision"` // which tuning table priced it
}

// Server-owned: collection "receipt", key = request ID, owner = player, write 0, created with version "*".
type receipt struct {
	Op        string          `json:"op"`
	ArgsHash  string          `json:"args_hash"`  // sha256 of the canonical request
	Outcome   json.RawMessage `json:"outcome"`    // the response returned the first time
	CreatedAt int64           `json:"created_at"`
}
```

Adjust the fields to the title, but keep the integer units, the remainders, the settlement time, and the revision.

## Pure rules (no `nk`, no clock)

```go
// settle advances s to now: accrues production and completes due queue entries
// in time order, splitting the interval at every completion, cap hit, or shortage
// so each segment uses the rates in force during it.
func settle(s settlement, now time.Time, rules tuning) settlement

// One function per command: validates against the already-settled state and
// returns the new state and the client-facing outcome, or a *runtime.Error.
func startBuild(s settlement, req startBuildRequest, now time.Time, rules tuning) (settlement, startBuildOutcome, error)
```

The ordering rule: a command that changes a rate, cap, or assignment calls `settle` first, so time already elapsed accrues under the old inputs. Simultaneous completions use the game's recorded tie-break.

Test cases to write:
- Settling at many points between t0 and t1 equals settling once at t1, including across a rate change.
- A job finishing exactly at `now` is complete. A job one second later is not.
- A cap reached in the middle of an interval stops accrual at the cap.
- A command that can't be afforded after settlement is rejected with code 9 and leaves the state unchanged.

## One attempt of the command

```go
func startBuildOnce(ctx context.Context, nk runtime.NakamaModule, userID, worldID string, req startBuildRequest, now time.Time) (json.RawMessage, error) {
	objs, err := nk.StorageRead(ctx, []*runtime.StorageRead{
		{Collection: "settlement", Key: worldID, UserID: userID},
		{Collection: "receipt", Key: req.RequestID, UserID: userID},
	})
	if err != nil { return nil, err }
	settleObj, receiptObj := pick(objs, "settlement"), pick(objs, "receipt")

	argsHash := hashRequest("start_build", req)
	if receiptObj != nil { // A repeat: return the first outcome, apply nothing.
		var r receipt
		if err := json.Unmarshal([]byte(receiptObj.GetValue()), &r); err != nil { return nil, err }
		if r.Op != "start_build" || r.ArgsHash != argsHash {
			return nil, runtime.NewError("request id reused with different arguments", 3)
		}
		return r.Outcome, nil
	}
	if settleObj == nil { return nil, runtime.NewError("settlement not found", 5) }

	var s settlement
	if err := json.Unmarshal([]byte(settleObj.GetValue()), &s); err != nil { return nil, err }
	s = settle(s, now, currentTuning)
	s, outcome, err := startBuild(s, req, now, currentTuning)
	if err != nil { return nil, err } // a *runtime.Error goes back to the client
	s.Revision++

	outJSON, _ := json.Marshal(outcome)
	sJSON, _ := json.Marshal(s)
	rJSON, _ := json.Marshal(receipt{Op: "start_build", ArgsHash: argsHash, Outcome: outJSON, CreatedAt: now.Unix()})
	_, err = nk.StorageWrite(ctx, []*runtime.StorageWrite{ // all or nothing
		{Collection: "settlement", Key: worldID, UserID: userID, Value: string(sJSON),
			Version: settleObj.GetVersion(), PermissionRead: 1, PermissionWrite: 0},
		{Collection: "receipt", Key: req.RequestID, UserID: userID, Value: string(rJSON),
			Version: "*", PermissionRead: 0, PermissionWrite: 0},
	})
	if err != nil { return nil, err } // ErrStorageRejectedVersion -> the caller retries the whole attempt
	return outJSON, nil
}
```

Notes:
- The caller wraps this in the bounded retry loop from `nakama-feature`. A concurrent duplicate loses the receipt's `"*"` race, retries, and returns the winner's outcome.
- If the command also moves a Nakama wallet balance, replace `StorageWrite` with `nk.MultiUpdate` that includes the wallet update.
- If it touches a shared record (a tile, an alliance project), read it in the same batch and include it in the same version-checked write. If it schedules a shared deadline, write the due event in the same commit (`survival-deadline` skill).
- Validate `req.RequestID` (non-empty, bounded length, a safe key). Expire receipts on the game's retention window, either with a periodic cleanup or by storing the date in the key.
- Reads (`get_settlement`) also call `settle` before returning, but write only if the game wants settlement persisted on read. Either way, two reads at the same `now` must agree.

## Done means

Everything in `nakama-feature`'s checklist, plus:
- [ ] `settle` runs before the rule, and online and offline settlement agree in tests.
- [ ] The receipt and the state commit together, a duplicate returns the first outcome, and reuse with different arguments is rejected.
- [ ] Every shared record touched is version-checked in the same commit.
- [ ] Settlement and receipt collections are covered by the client-write block hook.
