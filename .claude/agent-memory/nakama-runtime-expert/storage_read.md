---
name: storage-read-empty-userid
description: nk.StorageRead with UserID "" maps to nil UUID (system-owned), reads server-written objects incl. read 0/write 0; runtime reads ignore read permission
metadata:
  type: reference
---

Applies to Nakama 3.42.0 / nakama-common v1.49.0 (confirmed 2026-12-05, read at tag v3.42.0).

**Claim 1 (confirmed):** `nk.StorageRead` with `UserID: ""` maps to `uuid.Nil` (system-owned) and returns an object written via `nk.StorageWrite` with `UserID: ""`, including PermissionRead 0 / PermissionWrite 0. It is neither an error nor "any user".
- `server/runtime_go_nakama.go` `RuntimeGoNakamaModule.StorageRead` (~L2235): `uid := uuid.Nil; if read.UserID != "" { uid, err = uuid.FromString(...) }` then `UserId: uid.String()`. Non-UUID gives `errors.New("expects an empty or valid user id")`. Empty Collection or Key gives an error. Empty input slice returns an empty slice.
- Write side, same file `StorageWrite`: `if write.UserID == "" { op.OwnerID = uuid.Nil.String() }`. Symmetric with the read.
- `server/core_storage.go` `StorageReadObjects` (L428): empty `user_id` becomes `reqUid` zero value (nil UUID) and the SQL matches `user_id = <nil uuid>` exactly.

**Claim 2 (confirmed):** the runtime read passes `caller = uuid.Nil`: `StorageReadObjects(ctx, n.logger, n.db, uuid.Nil, reads)`. In `StorageReadObjects` the permission filter is wrapped in `if caller != uuid.Nil { ... (read = 2 or (read = 1 and storage.user_id = $4)) }` (~L539-548), so with a nil caller there is no read-permission filter and read 0 objects are returned. The same applies to `StorageWriteWithRetries` (L690) and `StorageWriteRetry`.

**Gotcha:** returned `api.StorageObject.UserId` for a system object is the string "00000000-0000-0000-0000-000000000000", not "". Compare against that, not "".

Also: a missing object is not an error. It is simply absent from the returned slice, so check `len` or match by key.
