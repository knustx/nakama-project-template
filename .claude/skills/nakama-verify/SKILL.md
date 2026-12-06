---
name: nakama-verify
description: Runtime verification of the Nakama Go plugin — build the image, start the stack, check startup registrations, and call RPCs as an authenticated test player. Starts and rebuilds Docker containers, so it runs only when the user invokes it.
disable-model-invocation: true
---

# Verify against a running server

This skill uses Docker. It runs only because the user asked for it. Report each level reached, and stop at the first failure with the relevant log lines.

## 1. Build and start

```bash
docker compose up -d --build nakama
```

A build failure is a toolchain or code problem. `go: go.mod requires go >= X` means the `go` line exceeds the builder's Go version (see the core document's pinning gotcha).

## 2. Startup log

```bash
docker compose ps
docker compose logs nakama 2>&1 | grep -E '"level":"(error|fatal)"|Registered|Startup done'
```

Pass: `Startup done` appears, no `error` or `fatal` lines appear after the plugin loads, and there is a `Registered ...` line for every RPC, hook, event, and match the change added. If the container is in a restart loop, the fatal line before the restart is the cause.

## 3. Call RPCs as a test player

`scripts/rpc.sh` authenticates a device (a new random one, or a fixed ID to act as the same player again) and calls an RPC:

```bash
.claude/skills/nakama-verify/scripts/rpc.sh <rpc_id> '<json payload>' [device_id]
```

For example, `rpc.sh rewards ''` should return `{"coins_received":500}` the first time a device claims and `0` on a second call with the same `device_id`.

To check receipts and due work, give a device some coins first (`rewards` grants 500), then use a fixed `device_id` (Nakama requires 10-128 bytes) and the same request ID twice:

```bash
.claude/skills/nakama-verify/scripts/rpc.sh rewards '' verify-device-1
.claude/skills/nakama-verify/scripts/rpc.sh open_deposit '{"request_id":"r1","amount":100}' verify-device-1   # debits 100
.claude/skills/nakama-verify/scripts/rpc.sh open_deposit '{"request_id":"r1","amount":100}' verify-device-1   # same outcome, no second debit
```

The deposit matures after the term in `internal/deposit` (60 seconds by default). Afterwards the wallet shows the payout and a `Your deposit has matured!` notification is stored, even though the player made no call. To check shutdown, run `docker compose stop nakama` and look for the worker stopping rather than a kill; the startup log of the next start shows the first worker pass.

For each feature under test, check:
- The success path returns the specified response.
- Invalid input returns the specified error code, not 13.
- The durable effect: read it back with a follow-up RPC, or in the console at http://127.0.0.1:7351 (Storage and Accounts pages, `admin` / `password`).
- Repeating the same request ID gives one effect, for commands that use receipts.
- Two concurrent calls (run `rpc.sh` twice in the background with the same device) give one success, for spends and grants.

## 3b. The survival core, end to end

The survival features (alliances, attacks, rallies, interactive battles, the map and its streams, the exploration path, hero unlocks and wildcard stars, the mission board) cannot be reached at the shipped numbers in any reasonable time: a new base is shielded for 72 hours, and an alliance costs more than a new base has. Run the server with the `smoke` tuning profile instead, on a fresh database, then run the script:

```bash
docker compose -f docker-compose.yml -f docker-compose.smoke.yml up -d --build nakama
node .claude/skills/nakama-verify/scripts/survival-smoke.mjs
```

The script plays new players through the real RPCs and a real socket and prints each check. It also uses the console API (`admin` / `password`, port 7351) to delete records by hand and prove that a mark whose attack no longer exists cannot lock a base, and it waits out the smoke profile's six-second alliance trust period. It exits 1 if any fails, and 2 if it could not run. It needs no dependencies (Node 22+). Afterwards, `docker compose down -v` wipes the database, which is required before running the shipped numbers again, because bases keep the starting state they were created with. The smoke profile is selected by the `SURVIVAL_TUNING` runtime environment variable and logs a warning at startup; a mistyped name stops startup.

## 4. Report

State which levels passed: build, startup, RPC dispatch, durable effect, concurrency. List anything not exercised, such as realtime or match behavior, which needs a socket client. Leave the stack running unless the user asks to stop it (`docker compose down`; add `-v` only if they want the database wiped).
