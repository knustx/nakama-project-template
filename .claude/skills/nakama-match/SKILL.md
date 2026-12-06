---
name: nakama-match
description: Add or change a Nakama authoritative match (runtime.Match) in the Go plugin — lifecycle methods, labels, op codes, dispatcher broadcasts, and durable commit of results. Use when a feature needs server-run realtime gameplay.
---

# Add an authoritative match

The reference is `match_handler.go` (lifecycle, label, op codes), `match_rpc.go` (find or create) and `ai.go` (a server-side participant). Check signatures against `runtime.Match` and `runtime.MatchDispatcher` in the vendored `runtime.go`.

## Decide first

- **Is a match needed?** Turn-based or offline-resolved interactions are usually RPCs plus durable state. Use a match when several connected clients need server-validated, low-latency exchange.
- **Tick rate.** The lowest rate that meets the latency the gameplay needs. Every handler call runs once per tick.
- **Op codes.** A const block, shared with the client as part of the wire contract. Define the payload of each op code.
- **Label.** A JSON object with the fields `MatchList` queries filter on (for example `open`, `mode`). Keep it under 2048 bytes. Update it with `dispatcher.MatchLabelUpdate` when those fields change.
- **What is durable.** Match state lives in memory and dies with the process. Decide which result must be persisted, its record key (the match or encounter ID), and what happens if the process stops before settling.

## Implement

1. **Factory.** `initializer.RegisterMatch(name, func(...) (runtime.Match, error) { return &Handler{...}, nil })` in `InitModule`. Each match gets a new handler. Keep per-match data in the state value, not in the handler or in globals.
2. **`MatchInit(params)`** validates the params and returns `(state, tickRate, label)`.
3. **`MatchJoinAttempt`** returns `(state, accept bool, reason string)`. Check capacity, permission, and reservations. Don't trust client metadata.
4. **`MatchJoin` and `MatchLeave`** track presences. A leave may be a disconnect: keep the player's slot for a grace period if the game supports rejoining, and send the full current state to a rejoining presence.
5. **`MatchLoop(messages)`** validates each message's sender, op code, and payload against the state, applies legal inputs, and broadcasts with `dispatcher.BroadcastMessage(opCode, data, presences, nil, true)`. Return `nil` to end the match, for example after the empty-tick limit in the reference.
6. **`MatchTerminate`** runs on server shutdown with `graceSeconds`, but only when `shutdown_grace_sec` is greater than 0 (`local.yml` sets it). The match keeps running until it returns a nil state or the grace period ends, so return nil once state is persisted. Persist recoverable state there, and also as the match goes, because a crash gives no terminate call.
7. **`MatchSignal`** lets other server code send data to the match through `nk.MatchSignal(ctx, matchID, data)`. Return `(state, response)`.
8. **Committing the result.** When the outcome is final, apply it with one atomic, idempotent commit keyed by match ID (the `nakama-feature` skill, step 3). Only then broadcast the result.
9. **Finding matches.** An RPC calls `nk.MatchList` with a label query, and `nk.MatchCreate(ctx, name, params)` if none fits. Close the client's direct `MatchCreate` realtime message with `RegisterBeforeRt("MatchCreate", ...)` if clients must not create matches.

## Check and report

`make check`, with unit tests for the pure parts (win checks, input validation, state transitions). Only a socket client against a running server proves join, input, and broadcast behavior: offer `/nakama-verify` and say plainly if it wasn't run.
