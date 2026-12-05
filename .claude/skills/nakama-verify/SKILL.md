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

For each feature under test, check:
- The success path returns the specified response.
- Invalid input returns the specified error code, not 13.
- The durable effect: read it back with a follow-up RPC, or in the console at http://127.0.0.1:7351 (Storage and Accounts pages, `admin` / `password`).
- Repeating the same request ID gives one effect, for commands that use receipts.
- Two concurrent calls (run `rpc.sh` twice in the background with the same device) give one success, for spends and grants.

## 4. Report

State which levels passed: build, startup, RPC dispatch, durable effect, concurrency. List anything not exercised, such as realtime or match behavior, which needs a socket client. Leave the stack running unless the user asks to stop it (`docker compose down`; add `-v` only if they want the database wiped).
