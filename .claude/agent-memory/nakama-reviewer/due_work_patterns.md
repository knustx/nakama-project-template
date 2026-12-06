---
name: due-work-patterns
description: Recurring weak spots in the template's due-work worker (duework.go) and deposit flow; check these first on any change to them
metadata:
  type: project
---

Reviewed 2026-12-05 (duework.go, deposits.go). Atomicity itself held up: effect + versioned delete of the claimed record in one MultiUpdate, so no double payout. Weak spots were around liveness:

- Parking is permanent (state failed is excluded from the query, no re-drive) and attempts are burned by anything that abandons a claim, including shutdown ctx cancel and book version conflicts. For money items this means debited-never-paid.
- Discovery is index-only. Index update errors are logged and swallowed and eviction/startup load are capped, so an item can be invisible until restart. Core says the index is not the system of record; look for a periodic StorageList sweep.
- The due query excludes only `failed`, so unexpired claimed items sit at the head of the due_at order and can fill the batch (limit 50) and stall other items for the claim TTL.
- Comments promising (due, seq, id) ordering are not true once an item is skipped for failure.
- Book-style records that keep paid/finished entries forever grow without bound.

Not defects (verified): receipt "*" race on duplicate request returns bare ErrStorageRejectedVersion and retry hits the receipt; delete version mismatch in MultiUpdate is a plain error but still rolls the whole tx back, so it is safe.
