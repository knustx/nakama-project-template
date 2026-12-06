---
name: nakama-feature
description: Add or change a Nakama Go plugin feature — an RPC, a storage-backed player command, a before/after hook, an event, or a client-exposure rule. Use whenever server-side game logic is added to this repository, before writing the handler.
---

# Add a Nakama Go feature

The active context (core, plus genre and game if imported) is already loaded. This skill is the procedure. `daily_rewards.go` is the reference for a storage-and-wallet command. `internal/deposit` is the reference for a command with a request receipt and deferred work. The helpers it uses (`internal/rpcutil`, `internal/receipt`, `internal/exposure`, `internal/duework`) are real code: call them rather than rewriting them.

## 1. Settle the contract first

Write these down, in the plan or the game document, before writing code:

- **RPC ID** (a lowercase constant in `main.go`) or the hook or event being registered.
- **Request and response shapes** in the game's chosen encoding. Reject unknown or invalid fields.
- **Caller rules:** player only, server-to-server only (no user ID in context), or both.
- **Records touched:** collection, key, owner (`""` for system), read and write permissions, and the version strategy for each write.
- **Errors** the client can see, with gRPC codes. **Notification codes** if any.
- **Invariants** the transition must keep (no negative balance, one grant per day, and so on).

If the game document doesn't settle a decision the feature depends on, ask the user. Don't invent tuning numbers or names. Ask for them, or mark them as placeholders in a single const block.

## 2. Write the rule as a pure function

Put game logic in plain Go that takes explicit state and `now time.Time` and returns the new state, or an error. No `nk`, no clock, no logging. Example: `dailyRewardDue(lastClaimUnix, now)`. Add `_test.go` cases at the boundaries: just before, at, and after deadlines, empty state, maximum values.

## 3. Write the handler

```go
func rpcDoThing(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if !ok || userID == "" {
		return "", errNoUserIdFound
	}
	var req doThingRequest
	if err := rpcutil.DecodeStrict(payload, &req); err != nil { // internal/rpcutil: unknown fields rejected
		return "", runtime.NewError("invalid request", 3)
	}

	now := time.Now().UTC()
	var result doThingResult
	if err := rpcutil.RetryOnConflict(doThingMaxWrites, func() error { // internal/rpcutil: bounded, re-reads each time
		var err error
		result, err = doThingOnce(ctx, nk, userID, req, now) // read → rule → one atomic commit
		return err
	}); err != nil {
		if rtErr, ok := rpcutil.ClientError(err); ok {
			return "", rtErr // A rule rejection meant for the client.
		}
		logger.Error("do_thing failed: %v", err)
		return "", errInternalError
	}
	// Post-commit side effects only: notifications, broadcasts.
	return encode(result)
}
```

`rpcOpenDeposit` in `internal/deposit` is this handler, written out.

Inside `doThingOnce`:
- Read every record the decision depends on, and keep each version. Use `"*"` for a record that doesn't exist yet.
- Call the pure rule.
- Commit every change in **one** `nk.StorageWrite` batch, or in `nk.MultiUpdate` if a wallet or account changes too. Write server-owned state with `PermissionWrite: 0`. Wallet changes carry ledger metadata with a `reason`.
- If the command spends or grants and the client may retry, add a receipt record keyed by request ID (version `"*"`) to the same commit. On a repeat, return the stored outcome. Use `receipt.ValidRequestID`, `receipt.HashArgs`, `receipt.Read`, `receipt.Check`, and `receipt.Write` from `internal/receipt`; `openDepositOnce` in `internal/deposit` shows the order (read state and receipt together, check the receipt first, then decide).
- If the result must happen later with nobody connected, write a due-work record in the same commit (`duework.Schedule`) and add a handler with `Worker.Handle`. `internal/duework` explains the pattern and `matureDeposit` is the reference handler.

## 4. Register it

Add the `initializer.Register*` call in `InitModule` and return its error. Add hooks and events in the same place.

## 5. Close the client side door

For every new collection a client must not write, add it to the `exposure.Register` list in `main.go`, and export the collection name from the package that owns it. The hooks `internal/exposure` registers reject client writes and deletes to every collection in that set, so one entry covers both. Do not register a second hook for the same operation.

For any other built-in operation the game's exposure policy closes, register `exposure.Deny[T]("message")` for it next to `exposure.Register` in `InitModule`. For a realtime message, `T` is `*rtapi.Envelope` and the ID is the message name (`MatchCreate` is already closed). Before-hooks fire only for client requests, so the server's own `nk.*` calls are unaffected.

## 6. Check and report

Run `make check` (gofmt, vet, golangci-lint, tests). Fix lint findings in the code, following the engineering rule's `//nolint` policy.

Report which levels you ran, using the core document's verification table. Runtime verification needs Docker: offer `/nakama-verify` instead of running containers yourself.

## Done means

- [ ] The contract is written down, and the game document is updated if a decision was made.
- [ ] The rule is pure and tested at its boundaries.
- [ ] One atomic commit per transition, version-checked, with a bounded retry.
- [ ] Server-owned records use write permission 0, and their collection is in the `exposure.Register` list.
- [ ] Side effects happen only after the commit.
- [ ] Registered in `InitModule`, with the error returned.
- [ ] `make check` passes, and the verification level is reported.
