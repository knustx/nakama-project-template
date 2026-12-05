# Nakama Go plugin: core context

This repository builds a Go plugin that runs inside a Nakama server. This document covers the runtime facts, repository conventions, and gotchas needed to implement server features for the pinned versions below. It covers no game genre. Genre constructs live in `context/genres/`, and a title's decisions live in `context/games/`.

## Pinned versions

| Pin | Value | Where it is set |
| --- | --- | --- |
| Nakama server and plugin builder | 3.42.0 | `Dockerfile` (both `FROM` lines) |
| Go toolchain inside the builder | 1.27.3 (`GOTOOLCHAIN=local`) | Comes with the builder image |
| `nakama-common` (runtime interfaces) | v1.49.0 | `go.mod`, `vendor/` |
| `google.golang.org/protobuf` | v1.36.12 | `go.mod`, `vendor/` |
| PostgreSQL | 16 | `docker-compose.yml` |

The interfaces in `vendor/github.com/heroiclabs/nakama-common/runtime/runtime.go` are the source of truth for signatures. Read them there instead of trusting memory or newer online docs: `Initializer` is the registration API, `NakamaModule` is the `nk` service API, and `Match` is the match handler interface. Behavior is documented in the [Go function reference](https://heroiclabs.com/docs/nakama/server-framework/go-runtime/function-reference/). Where that reference and the vendored file disagree, the vendored file wins.

## Repository map

| Path | Role |
| --- | --- |
| `main.go` | `InitModule`, the plugin entry point. Every registration happens here. Also holds shared error values and RPC ID constants. |
| `daily_rewards.go` | **Reference for player commands.** Version-checked storage plus a wallet credit in one `MultiUpdate`, a bounded retry on a version conflict, a notification after the commit, and a pure rule function (`dailyRewardDue`) that takes `now`. |
| `match_rpc.go`, `match_handler.go`, `ai.go` | Example authoritative match (tic-tac-toe): an RPC that lists or creates matches, the `runtime.Match` implementation, and a server-side player. Reference for match lifecycle, labels, and the dispatcher. |
| `session_events.go` | Session start and end events. Includes a raw SQL update to Nakama's `users` table. |
| `api/` | Protobuf message definitions (`xoxoapi.proto`) and generated Go code used for match and RPC payloads. |
| `local.yml` | Server config copied into the image. |
| `vendor/` | Vendored dependencies. The build uses `-mod=vendor`. |

The tic-tac-toe and daily-reward features are examples. A game replaces them. When a game removes one, delete its source, its registration in `InitModule`, and any `api/` messages only it uses.

## Components

| Component | Responsibility |
| --- | --- |
| Game client and SDK | Authenticates, calls RPCs, opens a realtime socket when needed, and renders state the server returns. Never trusted. |
| Nakama server | Owns the public API and sockets, validates sessions, implements built-in services, and invokes registered Go callbacks. |
| Go plugin | Runs in the Nakama process. Owns game rules, RPCs, hooks, events, match handlers, and background workers. |
| PostgreSQL | Durable records. Nakama owns its schema. The plugin reads and writes game records through the storage, wallet, and group APIs. |

## Build and startup

Compose builds the image from this repository. The builder stage compiles the package as a Go plugin (`backend.so`), and the server stage copies it into `/nakama/data/modules/`. On container start the entrypoint runs `nakama migrate up`, then starts the server with `local.yml`.

Nakama opens the plugin and calls `InitModule(ctx, logger, db, nk, initializer)`. Register RPCs, hooks, matches, events, storage indexes, and the shutdown hook there, and return every `Register*` error: a returned error aborts startup with a fatal log, which is better than a server that is missing an endpoint. `InitModule` runs once per process start, so anything that must happen once across restarts, such as seeding records, must be idempotent: create with version `"*"` and ignore the version conflict.

## Commands

| Purpose | Command | Notes |
| --- | --- | --- |
| All host checks | `make check` | gofmt, `go vet`, golangci-lint (`.golangci.yml`), and `go test`, all with `-mod=vendor`. This is the gate for every change (see the engineering rule). |
| One check | `make fmt`, `make vet`, `make lint`, `make test` | A host `go build` of the package fails with `function main is undeclared`, which is expected for a plugin. |
| Build and run the stack | `docker compose up -d --build nakama` | Builds with the pinned toolchain. Run it only when the user wants runtime verification (see the `nakama-verify` skill). |
| Startup log | `docker compose logs nakama` | Registration lines, init errors, and `Startup done`. |
| Wipe the local database | `docker compose down -v` | Destroys local data. |
| Regenerate protobuf | `go generate ./api` | Needs `protoc` and `protoc-gen-go` v1.36.12 on PATH. Neither is installed by default. Run `go install google.golang.org/protobuf/cmd/protoc-gen-go` from the module root to get the pinned version (`tools.go` pins it). |

Local endpoints: HTTP API on 7350, gRPC on 7349, console on 7351 (`admin` / `password`). The server key is `defaultkey` and the runtime HTTP key is `defaulthttpkey`. These are insecure defaults for local use.

## Callbacks and the call boundary

An RPC handler has the signature `func(ctx, logger, db, nk, payload string) (string, error)`. The RPC ID is the client contract; the Go function name is internal. Keep IDs lowercase, stable, and defined as constants in `main.go`.

- **Identity.** Read the caller from `ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)`. It is absent for server-to-server calls made with the runtime HTTP key. Decide per endpoint whether those calls are allowed, and never take a player ID from the payload for an authenticated player action.
- **Payload.** The payload is an opaque string. Over HTTP, the request body is a JSON-encoded string (`--data '"{}"'`), unless the caller adds `?unwrap`. The repo uses two encodings: `encoding/json` structs (`daily_rewards.go`) and `protojson` with `api/*.proto` messages (`match_rpc.go`). A game picks one default and records it. Prefer Go structs unless clients consume generated protobuf types.
- **Errors.** Return `runtime.NewError(message, code)` with a gRPC status code (3 invalid argument, 5 not found, 7 permission denied, 9 failed precondition, 13 internal). The message reaches the client, so keep internal details in the log. Reuse the error values in `main.go`.
- **Logging.** `logger` uses printf-style verbs (`logger.Error("x: %v", err)`). `logger.WithField` adds structured fields.
- **`nk` and `initializer`.** `initializer` exists only during `InitModule`. `nk` is valid for the life of the process, including in goroutines. Pass `nk` explicitly into helpers.
- **Time.** Read `time.Now().UTC()` once per handler and pass it into rule functions. Rules never call the clock themselves.

## Storage, wallets, and atomic commits

A storage object is identified by collection, key, and user ID. The user ID `""` means system-owned, which is right for shared or world records. The value must be a JSON object string.

| Field | Values |
| --- | --- |
| `PermissionRead` | 0 = no client read, 1 = owner only, 2 = public |
| `PermissionWrite` | 0 = no client write, 1 = owner. **Server-owned game state must use 0.** |
| `Version` on write | `""` = unconditional; `"*"` = create only if absent; a version from a read = only if unchanged |

- `nk.StorageWrite` with several objects commits them all or none. `nk.MultiUpdate(ctx, accountUpdates, storageWrites, storageDeletes, walletUpdates, updateLedger)` commits account, storage, delete, and wallet changes in one transaction. Use it whenever one transition touches storage and a wallet. `daily_rewards.go` shows the pattern.
- A version conflict returns `runtime.ErrStorageRejectedVersion`. Test it with `errors.Is`, since it may come back wrapped. On a conflict nothing commits: reload, revalidate, and retry with a small bound (as in `daily_rewards.go`). Treat any other error as no commit.
- The values you read are a local copy. A change exists only after the write succeeds, and anything that depends on it (notifications, broadcasts, follow-up calls) happens after that.
- Wallet changes go through `nk.WalletUpdate` or `MultiUpdate`, with ledger metadata saying why (`{"reason": ...}`). The Nakama server is expected to reject a wallet update that would leave a balance negative. That behavior lives in the server, not in the vendored interfaces, and is unconfirmed for 3.42.0, so don't rely on it as the only check: validate costs against the balance you read, and let the commit fail if it changed.
- **Storage indexes.** `initializer.RegisterStorageIndex(name, collection, key, fields, sortableFields, maxEntries, indexOnly)` with `nk.StorageIndexList` provides query-by-field. The index lives in memory, is capped at `maxEntries`, and is rebuilt from the database at startup. Use it for lookups. It is not the system of record.
- **Raw SQL.** `db` is Nakama's own PostgreSQL. Nakama owns those tables and can change them between releases, so prefer the runtime APIs. A custom table means the plugin owns its creation and migrations (idempotent DDL in `InitModule`). Record that decision in the game document.

## Client API exposure

Nakama's client API lets authenticated clients do many things with no plugin code: write and delete their own storage objects (where write permission is 1), submit leaderboard and tournament scores, create, update, and join groups, add friends, update their account, and send realtime messages such as match create and channel join. The template registers **no** restricting hooks.

For every built-in operation a game does not want clients to perform directly, register a before-hook that rejects it, for example `initializer.RegisterBeforeWriteStorageObjects`, `RegisterBeforeWriteLeaderboardRecord`, `RegisterBeforeCreateGroup`, or `RegisterBeforeRt("MatchCreate", ...)`. A before-hook that returns an error rejects the request. Prefer the narrowest rule: reject writes to game collections and leave the rest alone, rather than disabling a whole API the client still needs. Record the exposure policy in the game document.

## Realtime and matches

- A socket connection, an account session, and a match each have separate lifetimes. A reconnecting client must rejoin and fetch current state. It cannot rely on missed messages.
- `NotificationsSend` delivers to online users and stores the message when `Persistent` is true. Notification codes are part of the client contract, so define them as constants (`session_events.go` uses 101, `daily_rewards.go` uses 1001).
- An authoritative match is registered with `initializer.RegisterMatch(name, factory)` and created with `nk.MatchCreate`. It is found with `nk.MatchList` by label or query, and receives server messages through `nk.MatchSignal`. Nakama calls the `runtime.Match` methods with per-instance state. That state lives in process memory and is lost if the process stops, so anything that must survive a stop is written to storage. `match_handler.go` is the reference. The `nakama-match` skill covers the procedure.

## Background work and shutdown

Nakama has no job scheduler. Recurring or deadline-driven work is a goroutine the plugin starts in `InitModule`, with its own `context.WithCancel`. Stop it from `initializer.RegisterShutdown`. That hook runs only when `shutdown_grace_sec` is greater than 0 in the server config, and `local.yml` does not set it, so add it when you add a worker. Work in progress when the process stops must be recoverable: persist the due work, claim it durably, and make applying it idempotent. A crash can happen between any two steps.

## Gotchas

- **Toolchain pinning.** The plugin must be built with the exact Go version and dependency versions of the Nakama binary that loads it. A mismatch fails at plugin open or at build time. The `go` line in `go.mod` must not exceed the builder's Go (1.27.3), because `GOTOOLCHAIN=local` means the builder will not download a newer one. A host toolchain newer than 1.27.3 will try to raise the `go` line during `go get` or `go mod tidy`, so check it after dependency commands. Use the `nakama-upgrade` skill to change any pin.
- **Vendoring.** After changing a dependency, run `go mod vendor`. The build uses only `vendor/`.
- **One runtime.** This server runs only the Go plugin. `local.yml` sets no JavaScript entrypoint and the Dockerfile copies only `backend.so`. Adding Lua or JavaScript modules would add a second rules engine that needs its own startup checks.
- **Overlap and retries.** RPCs for the same player run concurrently, and a client can retry after a commit it never heard about. Version checks catch a competing edit. A durable request receipt catches a repeat. Both are needed for commands that spend or grant.
- **In-memory state.** Package globals and match state are per process and vanish on restart. They are caches at best.

## What verification establishes

| Check | Establishes | Does not establish |
| --- | --- | --- |
| `make check` | Formatting, type-checking against the vendored interfaces, lint, and rule-function tests across boundaries and time inputs | That the plugin builds with the pinned toolchain; storage atomicity, permissions, wire format |
| Image build | The plugin compiles with the pinned builder | That Nakama loads it |
| Startup log | Migrations ran and `InitModule` registered everything | That a client can call it |
| Authenticated RPC or socket client | Dispatch, identity, payload format, durable effects | Behavior under concurrency unless tested for it |

Report which levels were run. A passing compile alone never shows that a feature works.

## Claude Code assets

| Name | Kind | Use for |
| --- | --- | --- |
| `nakama-feature` | skill | Adding an RPC, hook, event, or storage-backed command |
| `nakama-match` | skill | Adding or changing an authoritative match |
| `nakama-upgrade` | skill | Changing the Nakama, `nakama-common`, Go, or protobuf pins |
| `nakama-verify` | skill (user-invoked) | Runtime verification against a running server. Uses Docker, so offer it rather than running containers. |
| `land` | skill (user-invoked) | Ship the current `feature/` branch: commit, `make check`, push, PR, wait for CI, squash-merge, delete the branch, sync `master` |
| `new-game` | skill (user-invoked) | Creating a game document on a genre and recording its decisions |
| `nakama-runtime-expert` | agent | Questions about pinned Nakama behavior the vendored interfaces don't settle. Delegate to it before relying on an unconfirmed statement in this document. It keeps confirmed facts in its project memory. |
| `nakama-reviewer` | agent | A review of a change against this document and the active genre. It keeps recurring defect patterns in its project memory. |
| `engineering` | rule | Always loaded: `feature/` branches, tests with code, `make check`, golangci-lint usage, `/land` to ship |
| `pins-and-vendor`, `protobuf-api` | rules | Load automatically when `go.mod`, `vendor/`, the `Dockerfile`, or `api/` are touched |
| `nakama-build` | workflow | Plan, implement, check, and review a feature end to end with subagents. Returns `needs_decisions` when the plan depends on the user's choices: ask, then rerun with `args.decisions`. |
| `nakama-review` | workflow | Multi-lens review of a change against this document and the active genre, with adversarial verification |

[Architecture overview](https://heroiclabs.com/docs/nakama/getting-started/architecture/) · [Go runtime](https://heroiclabs.com/docs/nakama/server-framework/go-runtime/) · [Go dependencies](https://heroiclabs.com/docs/nakama/server-framework/go-runtime/go-dependencies/) · [Storage](https://heroiclabs.com/docs/nakama/concepts/storage/collections/) · [Authoritative matches](https://heroiclabs.com/docs/nakama/concepts/multiplayer/authoritative/)
