---
name: nakama-feature
description: Add or change a Nakama Go plugin feature — an RPC, a storage-backed player command, a before/after hook, an event, or a client-exposure rule. Use whenever server-side game logic is added to this repository, before writing the handler.
---

# Add a Nakama Go feature

The active context (core, plus genre and game if imported) is already loaded. This skill is the procedure. `daily_rewards.go` is the reference implementation for a storage-and-wallet command.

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
	if err := decodeStrict(payload, &req); err != nil { // json.Decoder + DisallowUnknownFields
		return "", runtime.NewError("invalid request", 3)
	}

	now := time.Now().UTC()
	for attempt := 1; ; attempt++ {
		result, err := doThingOnce(ctx, nk, userID, req, now) // read → rule → one atomic commit
		if err == nil {
			// Post-commit side effects only: notifications, broadcasts.
			return encode(result)
		}
		if errors.Is(err, runtime.ErrStorageRejectedVersion) && attempt < maxAttempts {
			continue // Re-read and re-validate; never re-apply a stale decision.
		}
		var rtErr *runtime.Error
		if errors.As(err, &rtErr) {
			return "", rtErr // A rule rejection meant for the client.
		}
		logger.Error("do_thing failed: %v", err)
		return "", errInternalError
	}
}
```

Inside `doThingOnce`:
- Read every record the decision depends on, and keep each version. Use `"*"` for a record that doesn't exist yet.
- Call the pure rule.
- Commit every change in **one** `nk.StorageWrite` batch, or in `nk.MultiUpdate` if a wallet or account changes too. Write server-owned state with `PermissionWrite: 0`. Wallet changes carry ledger metadata with a `reason`.
- If the command spends or grants and the client may retry, add a receipt record keyed by request ID (version `"*"`) to the same commit. On a repeat, return the stored outcome.

## 4. Register it

Add the `initializer.Register*` call in `InitModule` and return its error. Add hooks and events in the same place.

## 5. Close the client side door

For every new collection a client must not write, make sure a before-hook rejects direct client writes:

```go
gameCollections := map[string]bool{"reward": true /*, ... */}
if err := initializer.RegisterBeforeWriteStorageObjects(func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, in *api.WriteStorageObjectsRequest) (*api.WriteStorageObjectsRequest, error) {
	for _, obj := range in.GetObjects() {
		if gameCollections[obj.GetCollection()] {
			return nil, runtime.NewError("writes to this collection are server-only", 7)
		}
	}
	return in, nil
}); err != nil {
	return err
}
```

Keep a single hook with one collection set, and extend the set instead of registering a second hook for the same operation. Apply the same idea to `RegisterBeforeDeleteStorageObjects` and any other built-in API the game's exposure policy closes. (`api` here is `github.com/heroiclabs/nakama-common/api`.)

## 6. Check and report

1. `gofmt -l .` shows nothing outside `vendor/`. The project hook formats edited Go files automatically.
2. `go vet -mod=vendor .`
3. `go test -mod=vendor ./...`

Report which levels you ran, using the core document's verification table. Runtime verification needs Docker: offer `/nakama-verify` instead of running containers yourself.

## Done means

- [ ] The contract is written down, and the game document is updated if a decision was made.
- [ ] The rule is pure and tested at its boundaries.
- [ ] One atomic commit per transition, version-checked, with a bounded retry.
- [ ] Server-owned records use write permission 0, and client writes are blocked by a hook.
- [ ] Side effects happen only after the commit.
- [ ] Registered in `InitModule`, with the error returned.
- [ ] vet and tests pass, and the verification level is reported.
