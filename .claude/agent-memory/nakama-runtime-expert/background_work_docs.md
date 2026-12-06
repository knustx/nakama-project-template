---
name: background-work-docs
description: What the official Nakama docs say about scheduled/background/deferred work, goroutines, custom SQL, and storage index limits (docs read 2026-12-05; pins 3.42.0 / v1.49.0)
metadata:
  type: reference
---

Docs read 2026-12-05 (markdown form: append `llm.md` to a docs page URL). Applies to Nakama 3.42.0 / nakama-common v1.49.0. Docs are intent only; source wins. Related: [[storage-index]], [[shutdown-and-hooks]], [[storage-list]].

**No job scheduler** (confirmed, vendored runtime.go): `Initializer` has no schedule/delay/timer registration. Only timed callbacks: `RegisterLeaderboardReset` (385), `RegisterTournamentEnd` (379), `RegisterTournamentReset` (382). `nk.CronNext`/`CronPrev` (1263-1264) only compute timestamps.

**Reset callbacks are not durable** (confirmed, server/leaderboard_scheduler.go at v3.42.0): in-process `time.NewTimer` loop (152-217); `lastSeenTs` starts at process start, so deadlines passed while the server was down are not replayed; callback error is only logged (`"Failed to invoke leaderboard reset callback"`, ~391). Docs do not discuss using them as a general scheduler.

**Docs discourage background jobs** (server-framework/introduction/#background-jobs): "background jobs should be avoided in favor of an event driven route" (client RPC when the user returns); "any job would be limited to one Nakama instance, requiring either duplication across all instances or a non-homogenous workload across instances." The guide guides/server-framework/background-jobs/ recommends "a Just-In-Time (JIT) approach" via an after-auth hook or custom RPC.

**Docs discourage goroutines and shared state** (server-framework/go-runtime/ "Single threaded", "Global state"): goroutines "discouraged due to difficulties of implementation in a multi-node environment"; sharing state "not supported in multi-node environments".

**But best practices describe deferred goroutines** (server-framework/introduction/best-practices/ "Use a background context for deferred work"): work that outlives the handler "must use its own context"; "Route failures to a retry queue, dead-letter, or alert." No InitModule-worker or RegisterShutdown guidance anywhere.

**Custom SQL discouraged** (best practices "Use the storage engine"): "Don't execute hand-written SQL through the `db` handle or create custom tables with DDL... forfeit upgrade compatibility, clustering support, the object permission model, and schema management." StorageList and storage indexes are named as sanctioned.

**Storage index** (concepts/storage/search/ "Consistency and scale"): "Treat indices as bounded search structures, not a complete view of a collection"; in a cluster "a query can return stale hits". Docs say indices populate "asynchronously... a few milliseconds"; pinned source shows a synchronous post-commit update on the writing node (see [[storage-index]]).

**Docs silent on**: external cron calling an RPC with the http key (server-to-server is documented, cron use is not), matches as tickers, storage as a queue, Satori/Hiro as a scheduler, whether each cluster node runs InitModule.
