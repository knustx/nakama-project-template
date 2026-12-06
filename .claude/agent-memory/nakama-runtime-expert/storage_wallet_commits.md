---
name: storage-wallet-commits
description: Confirmed 3.42.0 behavior of StorageWrite/MultiUpdate version conflicts, wallet negative rejection, delete versions
metadata:
  type: reference
---

Applies to Nakama 3.42.0 / nakama-common v1.49.0. Source: raw.githubusercontent.com/heroiclabs/nakama/v3.42.0/server/. Confidence: confirmed (read). Date 2026-12-05.

**Version conflict error is bare.**
- `nk.StorageWrite` -> `StorageWriteObjects` (core_storage.go ~583-610): wraps in an internal `StatusError` then unwraps with `e.Cause()`, so the caller gets `runtime.ErrStorageRejectedVersion` itself.
- `nk.MultiUpdate` -> `MultiUpdate` (core_multi.go 27-78): `storageWriteObjects` returns bare `runtime.ErrStorageRejectedVersion`; ExecuteInTxPgx (db.go 420) passes it through; not a `*statusError`, so it is returned as is, but logged at Error level ("Error running multi update."). `errors.Is` is correct and sufficient.
- Triggers: `"*"` on existing row (unique violation), a concrete version on a missing row (no rows), version mismatch (core_storage.go 640-672).
- Whole batch is atomic: one failing op returns an error from the tx fn, so everything (account, storage, deletes, wallets) rolls back.
- Permission failure (non-authoritative only) is `ErrStorageRejectedPermission`; runtime writes are authoritative.

**Wallet negative.** `updateWallets` (core_wallet.go 188-199) returns `*runtime.WalletNegativeError{UserID, Path, Current, Amount}` (declared in vendored runtime.go:1075) when `current+delta < 0`. Rows are read `FOR UPDATE` in the same tx, so the check is atomic with concurrent wallet changes.
- `nk.WalletUpdate`: error returned as the `*WalletNegativeError`, `updated` and `previous` are nil. `UpdateWallets` (core_wallet.go 103) skips the Error log for this type.
- `MultiUpdate`: same error returned bare, whole tx rolled back, wallet results nil, but logged at Error.
- Use `errors.As(err, &wne)`. Unknown user: `WalletUpdate` returns `errors.New("user not found")`; in `MultiUpdate` a wallet update for a missing user is silently skipped (core_wallet.go 177-181).

**Delete version honoured in MultiUpdate.** `storageDeleteObjects` (core_storage.go 863-900): non-empty `Version` adds `AND version = $4`; zero rows affected returns `StatusError(InvalidArgument, ..., errors.New("Storage delete rejected - not found, version check failed, or permission denied."))`. `MultiUpdate` returns `e.Cause()`: a plain error, NOT `ErrStorageRejectedVersion`, not matchable with errors.Is. Whole tx rolls back. Delete with empty Version of a missing object is a silent no-op (authoritative). Version `"*"` is not special for deletes (compared literally, so it mismatches).
- Order inside MultiUpdate tx: account updates, storage writes, storage deletes, wallet updates.
