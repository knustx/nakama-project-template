# nakama-runtime-expert memory

Pins: Nakama 3.42.0, nakama-common v1.49.0, Go 1.27.3. Entries for other pins are stale.

## Open questions (unconfirmed in the core context)
- None currently. (Q1-Q9 from 2026-12-05 all confirmed below.)

## Confirmed facts (all 3.42.0 / v1.49.0)
- [Storage and wallet commits](storage_wallet_commits.md) — ErrStorageRejectedVersion returned bare; whole batch atomic; wallet negative is *runtime.WalletNegativeError; MultiUpdate delete mismatch is a plain error
- [Storage index](storage_index.md) — query `value.f:<=N`, order `value.f`/`-value.f`, sync post-commit update, eviction at 1.1x cap, load is key-order not recency; async load after InitModule, no parens in query
- [Storage list](storage_list.md) — nk.StorageList userID "" = all users (not system); callerID "" sees read 0; order read,key,user_id; keyset cursor; no max limit
- [Shutdown and hooks](shutdown_and_hooks.md) — grace flow, hook ctx deadline, MatchTerminate only when grace>0, before-hooks skip nk calls, BeforeRt "MatchCreate"
- `shutdown_grace_sec` is a top-level config key; hook fires when grace != 0 (doc says > 0; config rejects < 0), see shutdown_and_hooks.md
- [Streams](streams.md) — custom stream subject/subcontext must be UUIDs; join needs a live socket session (no HTTP RPC ctx session id); auto-removed on disconnect; client cannot self-join
- [Groups and group hooks](groups_and_group_hooks.md) — nk.Group* sync commit, states 0-3 (+4 banned), GroupUpdate always applies open, full before-hook list, none fire for nk calls
- [Storage read, empty UserID](storage_read.md) — "" maps to nil UUID (system-owned); runtime read ignores read perm 0; returned UserId is the nil-UUID string
- [Background work in the docs](background_work_docs.md) — no scheduler API; docs discourage background jobs/goroutines/custom SQL, prefer JIT on player request; reset callbacks not durable
