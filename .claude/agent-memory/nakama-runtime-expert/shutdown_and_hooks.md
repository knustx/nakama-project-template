---
name: shutdown-and-hooks
description: Confirmed 3.42.0 shutdown grace flow, MatchTerminate grace, and before-hook behavior for storage and realtime messages
metadata:
  type: reference
---

Applies to Nakama 3.42.0 / nakama-common v1.49.0. Source: server/shutdown.go, main.go (root), server/match_registry.go, server/match_handler.go, server/pipeline.go, server/api_storage.go, server/runtime_go.go at tag v3.42.0. Confidence: confirmed. Date 2026-12-05.

**Shutdown** (`HandleShutdown`, shutdown.go): if `shutdown_grace_sec != 0` (config rejects < 0) the registered hook runs in a goroutine with ctx = `context.WithTimeoutCause(context.WithoutCancel(ctx), grace, runtime.ErrGracePeriodExpired)`, so `ctx.Deadline()` is now+grace and `context.Cause(ctx)` is `ErrGracePeriodExpired` on expiry. Hook runs concurrently with match termination. Server waits for matches to stop (or the timer), then waits for the hook to finish, the timer, or a second SIGINT. It does NOT wait the full grace period: it returns as soon as matches are stopped and the hook is done. Second interrupt skips the wait. HTTP/API servers are stopped only after HandleShutdown returns, so clients can still call RPCs while the hook runs. Only one shutdown function is kept (a later `RegisterShutdown` replaces the earlier one). Hook mode is `RuntimeExecutionModeShutdown`.

**MatchTerminate**: with grace 0, `Stop(0)` calls `mh.Stop()` directly and `MatchTerminate` is NOT invoked. With grace > 0, `QueueTerminate(grace)` queues `MatchTerminate(tick, state, graceSeconds)`; the match is not stopped afterwards: it keeps ticking until it returns nil state (stops immediately) or an error, or the timer expires, when `Stop(0)` force-stops it without calling MatchTerminate again.

**Before hooks vs server calls**: Before/After storage hooks run only in the client API handlers (api_storage.go: `s.runtime.BeforeWriteStorageObjects()` at 162, `BeforeDeleteStorageObjects()` at 246). `nk.StorageWrite`, `nk.StorageDelete`, `nk.MultiUpdate` call `StorageWriteObjects`/`StorageDeleteObjects`/`MultiUpdate` in core directly (authoritative=true), so hooks do NOT fire. Hook returning an error rejects with that gRPC code (default hook error mapping via runtime.NewError code); returning nil request with nil error disables the resource (NotFound).

**Signatures** (vendored runtime.go 751, 757):
- `RegisterBeforeWriteStorageObjects(fn func(ctx context.Context, logger Logger, db *sql.DB, nk NakamaModule, in *api.WriteStorageObjectsRequest) (*api.WriteStorageObjectsRequest, error)) error`
- `RegisterBeforeDeleteStorageObjects(fn func(ctx context.Context, logger Logger, db *sql.DB, nk NakamaModule, in *api.DeleteStorageObjectsRequest) (*api.DeleteStorageObjectsRequest, error)) error`

**RegisterBeforeRt**: the id is matched case-insensitively against the envelope oneof name: `RegisterBeforeRt("MatchCreate", fn)` (runtime_go.go 216-218 lowercases; pipeline.go builds the key from `fmt.Sprintf("%T")` e.g. `*rtapi.Envelope_MatchCreate`). Hook error: client gets an rtapi Error RUNTIME_FUNCTION_EXCEPTION with the message, session stays open. Returning nil envelope: UNRECOGNIZED_PAYLOAD error AND the session is closed. `Rpc` envelopes have no before/after hooks (pipeline.go switch). Realtime MatchCreate creates a relayed match; authoritative matches come from `nk.MatchCreate`, which is not hooked.
