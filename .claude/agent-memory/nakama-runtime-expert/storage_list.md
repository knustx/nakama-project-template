---
name: storage-list
description: Confirmed 3.42.0 nk.StorageList semantics for callerID/userID "", ordering, cursor, limit, system-owned objects
metadata:
  type: reference
---

Applies to Nakama 3.42.0 / nakama-common v1.49.0. Source at tag v3.42.0: server/runtime_go_nakama.go:2198 (StorageList), server/core_storage.go:122 (StorageListObjects), :177 (StorageListObjectsAll), :273 (StorageListObjectsUser), :368 (storageListObjects). Confidence: confirmed. Date 2026-12-05.

**Signature** (vendored runtime.go:1311): `StorageList(ctx, callerID, userID, collection string, limit int, cursor string) ([]*api.StorageObject, string, error)`.

- `callerID ""` = uuid.Nil = authoritative runtime call: no read-permission filter (read 0 included). Invalid non-empty id errors.
- `userID ""` = `uid == nil` = ALL users (StorageListObjectsAll), NOT the system user. System-owned objects have user_id = nil UUID, so they ARE included in an all-users listing, along with every real user's objects in that collection. To list only system-owned objects pass `"00000000-0000-0000-0000-000000000000"` (StorageListObjectsUser, `read >= 0` when authoritative). Returned `StorageObject.UserId` for system rows is the nil-UUID string (inferred from the Scan into string; not read in a test).
- Limit: `limit < 0` errors ("limit must not be negative"); `limit == 0` returns empty list and empty cursor (core_storage.go:123); no upper cap in the runtime path (the 1-100 cap is only the client API, api_storage.go:57-60). Query fetches limit+1 rows to decide whether a cursor exists.
- Order (all-users, authoritative): `ORDER BY read ASC, key ASC, user_id ASC`, so read-0 objects come first, then read-1, then read-2, key order inside each. Single-user listing: `ORDER BY read ASC, key ASC`. Not by update time.
- Cursor: base64url gob of {Key, Read, UserID}; keyset pagination `(collection, read, key, user_id) > (...)`, stable under concurrent writes (no offset). Empty returned cursor = end. Malformed cursor errors "Malformed cursor was used." Cursor carries no limit/collection check.
- Gotcha: ordering is not recency or due-time, so listing is a full scan for time-based work; use the storage index or a keyed scheme for due queries.
