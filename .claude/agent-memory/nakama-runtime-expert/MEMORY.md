# nakama-runtime-expert memory

Pins: Nakama 3.42.0, nakama-common v1.49.0, Go 1.27.3. Entries for other pins are stale.

## Open questions (unconfirmed in the core context)
- Does the server reject a WalletUpdate / MultiUpdate wallet change that would make a balance negative? Which error?
- Does MultiUpdate return runtime.ErrStorageRejectedVersion directly or wrapped on a storage version conflict?
- StorageIndexList query and sort syntax for range filters on a numeric field (e.g. due_at <= now).

## Confirmed facts
- `shutdown_grace_sec` is a top-level config key; RegisterShutdown only fires when it is > 0 (runtime.go doc comment + server --help, 2026-12-05).
