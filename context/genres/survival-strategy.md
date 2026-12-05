# Persistent survival strategy

@../core/nakama-go.md

This document holds the constructs shared by persistent survival-strategy games on Nakama: settlements that produce while players are offline, timed queues, expeditions on a shared map, alliances, and encounters. It builds on the core document's storage, commit, and exposure rules and does not repeat them. A title owns its resource names, formulas, tables, combat rules, and timing policy, and records them in `context/games/<title>.md`. Collection, key, and RPC names below are illustrative.

## Decisions a title records before implementing

Ask the user for any of these that the game document does not settle and that the feature depends on. Record the answers in the game document.

| Decision | Why it matters |
| --- | --- |
| World identity and key scheme | Every shared record key includes the world ID, so worlds never collide. |
| Time unit and rounding | Production and queue math must give the same result whether settled once or many times. |
| Fractional-production representation | Integer milli-units or similar. Floats drift. |
| Simultaneous-event order and tie-break | Two events due at the same instant must resolve the same way every time. |
| Due-event store for shared deadlines | A server-owned storage collection queried through a storage index, or a custom table with its own migrations. Affects crash recovery. |
| Payload encoding | JSON structs or `api/*.proto`. |
| Client exposure policy | Which built-in client APIs stay open (see below). |
| Receipt retention window | How long a repeated request ID returns the original outcome. |

## Records and ownership

| Construct | Owner and permissions | Notes |
| --- | --- | --- |
| Settlement (balances, workers, buildings, queues, last settlement time) | Player-owned, read 1, write 0 | One object while size and contention allow, so a command commits one version-checked write. |
| Command receipt | Player-owned, read 0 or 1, write 0 | Key `<request_id>`, created with version `"*"`. Stores the operation, a hash of its arguments, and the outcome. |
| Map tile | System-owned, read 2, write 0 | Key includes world and coordinates. Holds the occupant, remaining stock, and revision. |
| Expedition | System-owned (or player-owned), write 0 | Independent identity. Phase, units, destination, deadlines, cargo, revision. |
| Due event | System-owned, write 0 | Due time, target record and revision, claim owner and claim expiry. |
| Alliance | Nakama Group for membership and roles | Treasury and projects are system-owned records keyed by group ID. |
| Encounter outcome | System-owned, write 0 | Keyed by encounter ID, so settlement applies once. |

Return only what the caller may see. Never return another player's full settlement or hidden map state.

**Exposure policy for this genre.** Clients change game state only through RPCs. Block client storage writes and deletes to every game collection, and block authoritative leaderboard writes. If alliances have rules about creation, joining, or roles, route those operations through RPCs and block the direct group APIs. The `survival-command` skill covers the hook code.

## Commands

A command is an authenticated RPC that expresses intent: a queue slot and quantity, not a price or a finish time. The handler derives the actor from the context, then:

1. Reads the settlement and other affected records, along with their versions.
2. Settles elapsed production and due private jobs up to `now`, with the rules below.
3. Validates the transition and computes costs, durations, and finish times on the server.
4. Commits the new state and the receipt in one batch (`MultiUpdate` if a wallet changes).
5. On a repeated request ID, returns the recorded outcome. On a version conflict, reloads and goes back to step 1, a bounded number of times.
6. Sends notifications only after the commit. A client that misses one recovers from durable state.

Rules are plain Go functions such as `settle(state, now) state` and `startBuild(state, req, now) (state, cost, error)`, with no `nk` or clock inside. The same function then serves a player command, a scheduled event, and a test. The `survival-command` skill is the procedure.

## Mechanics

| System | Durable state | How the server advances it |
| --- | --- | --- |
| Population and production | Workers, assignments, balances, caps, rate inputs, last settlement time | Accrue elapsed production before any read or command that depends on a balance. Before changing a rate, cap, or assignment, settle up to that moment with the old inputs. Split the interval at due upgrades, cap hits, and shortages. Carry fractional remainders so many small settlements equal one large one. |
| Construction, research, training, healing | Queue entry: job ID, target, quantity, reserved resources, finish time, rule revision | Start charges resources and takes a slot in one commit. Completion applies the grant and removes the entry in the same write. Speed-up and cancel settle due work first, then check the job ID and state before charging or refunding. |
| Expeditions and gathering | Expedition phase, units, destination, deadlines, cargo; tile occupant and stock | Dispatch reserves units and creates the expedition together. Arrival decides tile ownership. Recall or depletion settles gathered amounts against rate, stock, and capacity. Return credits the settlement and releases units exactly once. Every transition version-checks every record it touches. |
| Alliances | Group membership and roles; treasury and project records | Check membership and role on the server at commit time. A contribution debits the contributor and advances the project in one commit. Check the project's phase and remaining capacity, so concurrent donations complete it only once. |
| Encounters | Participants, commitments, encounter ID; outcome record | An automatic encounter resolves from the state at its effective time, using the title's rules. An interactive one uses an authoritative match (`nakama-match` skill) to validate inputs and broadcast. Either way, the result is applied in one settlement keyed by encounter ID, and the title defines recovery if the match stops before settling. |
| Shared map and reconnect | Tile and expedition records with revisions | Send updates only to clients that can see the region. Publish only committed changes. A reconnecting client fetches a fresh snapshot or reconciles from a known revision. A disconnected player cannot block an arrival from resolving. |

## Deadlines

**Private deadlines** (a player's own queues and production) settle on access: every operation that depends on the settlement first advances it to the effective time of each due event, in order. Late processing must use the state as of each event's due time. If an attack was due at 10:00 and training completed at 10:01, resolving the attack at 10:02 uses the 10:00 garrison.

**Shared deadlines** (arrivals, sieges, world events) must resolve even when every player involved is offline, so they need a durable due-event record and a worker:

- The due event is written in the same commit as the transition that schedules it.
- The worker (a goroutine from `InitModule`, stopped in the shutdown hook) claims due events with a version-checked write and a claim expiry, applies them, and marks them done in the same commit as their effect.
- Before applying an event, the worker checks the target's phase and revision. An arrival made stale by a recall is discarded.
- Events that touch the same tile are applied one at a time, in the title's order. A version check only picks which write wins; it does not order events.
- On startup the worker settles overdue events, and expired claims are taken over by the next pass.

The `survival-deadline` skill is the procedure.

## What to verify

- **Rule tests with a controlled clock:** online and offline production agree across a rate change; a queue completes just before, at, and after its deadline; simultaneous events resolve in the recorded order.
- **Command tests:** the same request ID twice gives one effect; two concurrent spends against one balance give one success; a stale-version retry recomputes.
- **Worker tests:** a crash after commit but before acknowledgment gives one outcome after restart; two arrivals racing for one tile resolve in order; a recalled expedition's stale arrival is discarded.
- **Live tests (with the `nakama-verify` skill, when the user asks):** authenticated RPC calls change durable state as specified; a reconnecting client recovers state it missed.

## Skills

| Skill | Use for |
| --- | --- |
| `survival-command` | Any settlement command: settle, validate, commit with receipt, retry |
| `survival-deadline` | Scheduling and resolving shared deadlines with due events and a worker |

The core skills and workflows apply as well. When the `nakama-review` workflow runs, it reviews against this document too.
