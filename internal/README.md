# The `internal` packages

These packages are the plugin's library code. `main.go` only wires them together in `InitModule`.

| Package | What it is | Keep or replace |
| --- | --- | --- |
| [`rpcutil`](rpcutil) | Helpers every RPC handler uses: client errors, caller identity, strict JSON decoding, picking a record out of a read, the bounded conflict retry | Keep |
| [`receipt`](receipt) | Request receipts, which make a spending or granting command safe to retry | Keep |
| [`exposure`](exposure) | Before-hooks that stop clients writing server-owned storage or creating matches | Keep |
| [`duework`](duework) | Durable deferred work: a record per item and a worker that applies each one when it is due | Keep |
| [`deposit`](deposit) | A small complete command built from the four above. The reference to copy from | Replace with your own commands |
| [`survival`](survival) | The survival-strategy genre: bases, expeditions, fights, alliances, the map | Keep for that genre, delete for another |

`rpcutil`, `receipt`, `exposure`, and `duework` depend only on `nakama-common`. `deposit` and `survival` depend on those four.

## Reading the reference documentation

Every exported name has a doc comment, and the infrastructure packages have runnable examples. Read them with `go doc`:

```sh
export GOFLAGS=-mod=vendor
go doc ./internal/duework              # package overview
go doc -all ./internal/receipt         # every exported name
go doc ./internal/rpcutil RetryOnConflict
```

The examples are in each package's `example_test.go`. They run as tests, so they cannot go stale.

## Wiring, in order

The order in `InitModule` matters: handlers are bound before the worker starts.

```go
worker := duework.New()

// 1. Each feature registers its RPCs and binds its due-work kinds.
if err := deposit.Register(initializer, worker); err != nil {
	return err
}
if err := survival.Register(initializer, worker); err != nil {
	return err
}

// 2. Close client writes to every collection only the server writes.
serverOwned := append([]string{receipt.Collection, deposit.Collection, duework.Collection}, survival.Collections()...)
if err := exposure.Register(initializer, serverOwned...); err != nil {
	return err
}

// 3. Last: start the worker. Its first pass applies what came due while the server was down.
if err := worker.Register(logger, nk, initializer); err != nil {
	return err
}
```

`worker.Register` also registers the shutdown hook. Nakama keeps only one, so a game with other things to stop calls them from one combined hook.

## Writing a command

A command that spends or grants follows one shape. `deposit/deposit.go` is the full version (`rpcOpenDeposit` and `openDepositOnce`).

```go
func rpcDoThing(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	var req doThingRequest
	if err := rpcutil.DecodeStrict(payload, &req); err != nil {
		return "", runtime.NewError("invalid request", 3)
	}
	if !receipt.ValidRequestID(req.RequestID) {
		return "", receipt.ErrRequestIDInvalid
	}

	var outcome json.RawMessage
	err := rpcutil.RetryOnConflict(3, func() error {
		var err error
		outcome, err = doThingOnce(ctx, nk, userID, req, time.Now().UTC())
		return err
	})
	if err != nil {
		if rtErr, ok := rpcutil.ClientError(err); ok {
			return "", rtErr // a rule rejection: the client sees it
		}
		if errors.Is(err, runtime.ErrStorageRejectedVersion) {
			return "", rpcutil.ErrConflictRetry
		}
		logger.Error("do_thing failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	return string(outcome), nil
}
```

One attempt (`doThingOnce`) does five things:

1. **Read** the state and the receipt in one call: `nk.StorageRead` with your records plus `receipt.Read(userID, req.RequestID)`.
2. **Check the receipt:** `receipt.Check(rpcutil.FindObject(objects, receipt.Collection, req.RequestID), op, argsHash)`. If `found` is true, return the recorded outcome and apply nothing.
3. **Decide** with a pure rule function that takes the state, the request, and `now`, and returns the new state and the outcome. It never calls `nk` or the clock, so it is tested with plain table tests.
4. **Build the writes:** your record under the version you read (or `"*"` to create), `receipt.Write(...)`, and `duework.Schedule(...)` if something must happen later.
5. **Commit once:** `nk.StorageWrite`, or `nk.MultiUpdate` when a wallet changes too. A version conflict returns `runtime.ErrStorageRejectedVersion`, and `RetryOnConflict` runs the attempt again from the read.

## Doing something later

`duework` is for anything that must happen at a time with no client connected.

```go
// In the command, in the same commit as its cause:
dueW, err := duework.Schedule("deposit_mature", []string{userID, req.RequestID},
	maturesAt, now.UnixNano(), depositDuePayload{UserID: userID, DepositID: req.RequestID})

// At startup, before worker.Register:
worker.Handle("deposit_mature", matureDeposit)
```

A handler has the type `duework.Handler`. It reads current state, checks the item still applies, and returns a `duework.Effect`. It never commits: the worker commits the effect together with the delete of the due record, so an item is applied exactly once even across a crash. Three rules for a handler:

- Return an empty `Effect` and a nil error when the item is stale or already applied. The worker then just deletes it.
- Return an error when something failed. The item is retried, and parked with state `failed` once its attempts are used up, then re-driven later. It is never dropped silently.
- Put notifications and broadcasts in `Effect.After`, which runs only after the commit succeeded.

`matureDeposit` in `deposit/deposit.go` is the reference handler.

## Closing the client API

`exposure.Register` covers storage collections and realtime match creation. For any other built-in operation a game does not want clients to call directly, register `exposure.Deny` on its before-hook:

```go
msg := "alliances are managed through the game's RPCs"
if err := initializer.RegisterBeforeJoinGroup(exposure.Deny[*api.JoinGroupRequest](msg)); err != nil {
	return err
}
```

Before-hooks fire only for client requests, so the server's own `nk` calls are unaffected. `survival/alliance_rpc.go` (`denyDirectGroupAPIs`) closes the whole group API this way.

## The survival package

`survival` exports only `Register`, `Collections`, `UseProfile`, and two constants. Everything a client can do goes through the RPCs that `Register` installs. For those, read:

- [`survival/CLAUDE.md`](survival/CLAUDE.md): where code goes in the package and which skill covers which file.
- `.claude/skills/survival-command/contract.md`: every RPC with its request and response, the notification codes, and the battle op codes.
- `context/genres/survival-strategy.md`: the terms, records, and invariants the package implements.
