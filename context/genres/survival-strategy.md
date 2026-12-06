# Persistent survival strategy

@../core/nakama-go.md

This document holds the constructs shared by persistent survival-strategy games on Nakama: bases that produce and consume while their players are offline, timed queues, expeditions on a shared map, heroes, alliances, fights, and world events. It builds on the core document's storage, commit, receipt, and exposure rules without repeating them. A title owns its names, formulas, tables, and timing policy, and records them in `context/games/<title>.md`. Names below are illustrative.

## Terms

| Term | Meaning |
| --- | --- |
| Base | A player's own durable record. A title names it (camp, outpost, vault). |
| Advance | Catching a base up to a time: production, upkeep, and finished jobs. |
| Apply | Committing a result (an arrival, a fight, a payout) exactly once. |
| Due work | A durable item the worker applies at a time (`internal/duework`). |
| Receipt | The record that makes a command safe to retry (`internal/receipt`). |
| Hero | A character with a rarity (strength, odds, growth cap), a class (its perk), and a status (idle, away, wounded). Enemies have a type and a tier. |
| Item | Anything a player holds a count of that is not a produced resource: a hero's shards (held before the hero is owned), wildcard shards, tokens, a currency kept in the base. |
| Exploration path | A fixed list of stages, each stronger than the last, that a player clears in order with no losses, for a reward on the first clear. It makes a player keep growing. |
| Mission board | A building that offers a few missions at a time, refilled on a timer. Its level opens slots and mission types. Missions are battles that can be lost but cost nothing; some are fought at the end of a march, some from the base, some by a hero alone. |
| Requirement | A gate on how far a base has grown: a building at a level (its count). Stages, and anything else that opens up as the base grows, use it. |
| Reward | The bundle every source of gain pays through one function: resources, items, and workers. A title defines each source's bundle in its tuning. |
| Revision | A counter on a record that bumps on every change, so a stale reference is detectable. |
| Effective time | When an event takes effect, not when the server processes it. |

## Decisions a title records before implementing

Ask the user for any row the game document does not settle and that the feature depends on. "Needed for" names the mechanic that makes the row relevant: record `n/a` when the title doesn't use it.

| Decision | Needed for |
| --- | --- |
| World identity and key scheme (every shared key includes the world ID) | always |
| Time unit and rounding | always |
| Fractional representation: integer scale for rates and remainders | always |
| Simultaneous-event order and the source of `seq` | always |
| Tuning source, and whether an in-flight job keeps the rule revision that priced it | always |
| Payload encoding (JSON structs or `api/*.proto`) | always |
| Request ID format: charset, maximum length, who generates it (`receipt.ValidRequestID` is the default) | always |
| Receipt retention window and cleanup method | always |
| Command conflict retry limit | always |
| Persist-on-read: does a read RPC write the advanced base | always |
| Base layout: one object, or when to split it | always |
| Client exposure policy | always |
| Resource set: how many resources, what each is called (its wire ID), which one is the upkeep resource, and which building produces each | always |
| Upkeep and shortage effect | pressure |
| Casualties, the wounded pool, healing capacity and its overflow rule | pressure, encounters |
| Hero roster: rarities (odds, caps, strength), classes and their perks, hero stats | heroes |
| Recruit cost and odds, the pity rule, what a duplicate gives | heroes |
| Hero growth: level and star costs and effects, wound recovery time | heroes |
| Item table: which items exist, which currencies are items in the base and which live in the Nakama wallet, and what shards unlock and whether wildcards may be spent | heroes, exploration |
| Enemy roster (types, tiers, loot), where guardians stand and how they respawn | encounters |
| Exploration path: the stages (power, building gates, reward) and who fights (units, heroes) | exploration |
| Mission board: the building, slots by level, refill period and expiry, the mission types (what opens each, weight, march or not, hero-only or not, power and rewards by level), and whether a lost mission can be retried | missions |
| Combat model: power formula, roll spread, casualty and wounded split | encounters |
| Protection: what grants it, what breaks it, what it blocks | pressure, encounters |
| Speed-up and cancel/refund policy | queues |
| Worker tick, claim expiry, retry limit, and what happens to parked items | deadlines |
| Which outcomes are due work (must land while the player is offline) and which wait for their next request | deadlines |
| Map model, tile key scheme, region size | map |
| Visibility model: fog, scouting, what a march reveals | map |
| Update transport and reconcile model (snapshot by revision is the default) | map |
| Where an expedition lives: in the owner's base, or as a shared record | expeditions |
| Expedition limits, recall rules, arrival-conflict rule | expeditions |
| Gathering rate, capacity, depletion and respawn | expeditions |
| Alliance admission, how long before a member sees allies' positions, roles and what each may do, rejoin cooldown after a removal, leadership transfer, projects and what they give | alliances |
| Encounter mode per type, and the randomness source (a recorded seed) | encounters |
| Interactive-encounter recovery: void and refund, auto-resolve from commitments, or rematch | encounters |
| Siege and rally rules: window, size, who leads | sieges |
| World-event calendar: periods, durations, modifiers, which events are waves and what they send | world events |

## Records

| Construct | Owner, read/write | Required fields |
| --- | --- | --- |
| Base | Owner = player, 0/0: clients read it through `get_base`, which omits the board's seed (I14); only the server writes | position, balances, remainders, caps, workers, buildings, units (ready, wounded, away), items, heroes, highest exploration stage cleared, mission board (offers, seed, serial, last refill), queue, expeditions, `protected_until`, incoming attacks, reports, alliance cache, `advanced_at`, `revision` |
| Receipt | Owner = player, 0/0, version `"*"` | op, args hash, outcome, created-at |
| Tile | System, 0/0 | resource, stock, guardian-down time, revision |
| Expedition | Inside the owner's base while only they need it; system, 0/0, owner ID in the value once others must see it | phase, units, origin, destination, deadlines, cargo, revision |
| Due work | System, 0/0 (`internal/duework`) | kind, due time, `seq`, payload with target key and revision |
| Alliance | System, 0/0, keyed by group ID. The truth for membership and roles; the Nakama group only mirrors it | leader, admins, roster, rejoin bars, level, project, revision |
| Rally | System, 0/0 | leader, target, deadline, members and their units, tuning revision |
| Marker | System, 0/0 | a base's or march's place, for map views; nothing that may not be shown |
| Hero | Inside the base (heroes by ID; their shards are items in the base, so they exist before the hero does) | level, stars, status, wounded-until |
| Encounter | System, 0/0 (the seed must never reach a client) | frozen party, seed, enemy, deadline, match |
| Report | Inside the defender's base (the newest ten) | who attacked, outcome, losses, loot |

Shared records are read-0 on purpose: other players see them only through RPCs that filter by visibility (I12). A record whose read permission is public cannot hide anything. World events are not records: they are a calendar in the tuning, a pure function of time.

## Invariants

Reviews cite these by number.

1. **Intent only.** Clients send intent (a slot and a quantity), never a price, duration, or outcome. The server derives the actor, costs, and times.
2. **Advance first.** Every command, read, and event advances the base to its effective time before it reads a balance or changes an input, using the old inputs, and splits the interval at each completion, cap hit, upkeep shortage, protection change, and world-event change.
3. **Additive.** Advancing once or many times gives the same result: integer units, carried remainders, no floats.
4. **One commit per transition.** Every touched record (version-checked), the receipt, and any scheduled due work commit together or not at all.
5. **Receipts.** A repeated request ID returns the recorded outcome. The same ID with different arguments is rejected (code 3).
6. **Revisions.** Every shared record carries a revision. Due work records the revision it was scheduled against, and a stale item is discarded.
7. **Due-time state.** Late processing uses the state as of the due time, in order: an attack due at 10:00 meets the 10:00 garrison even if processed at 10:02. So a base is never advanced past a due step that has not been applied (a command waits for it), including an attack marching on it.
8. **Apply once.** Each result has one record whose phase changes under a version check in the same commit as its effects.
9. **Order.** The worker tries due work in `(due, seq, id)` order, but a failed item is retried later, so a later item can overtake it. Work that must not overtake another is one item, or errors until the earlier one is applied. A version check picks the winner of a write; it does not order events.
10. **Reservations.** Whatever a command reserves (resources, units, slots) is released or consumed exactly once, including on cancel, recall, and failure.
11. **Membership at commit.** Membership and role are read from the alliance record, and written back under that version, in the commit that depends on them. Operations with alliance rules go only through RPCs.
12. **Per viewer.** Output is filtered for the viewer, published after the commit, and pushes are hints: a client that misses one recovers from a snapshot.
13. **Pressure and protection at effective time.** Upkeep, shortage, and protection are evaluated at the event's effective time, not the processing time.
14. **Seeded randomness.** Any random outcome comes from a seed recorded before the outcome, so a retry or a replay gives the same result.

## Command and rule shapes

A command is an authenticated RPC with a request ID (`commandRPC`): read the base and receipt, check the receipt, advance, run the rule, commit once, notify after. Rules are plain Go with no `nk` and no clock:

- `advance(b base, now time.Time, rules tuning) base`
- `<cmd>(b base, req <cmd>Request, now time.Time, rules tuning) (base, <cmd>Outcome, error)`, the outcome carrying the cost charged
- `resolve<Kind>(in <kind>Input, dueAt time.Time, rules tuning) <kind>Result`, for a shared event, called with its due time

The same function serves a command, a due-work handler, and a test.

## Mechanics

| Mechanic | Durable state | Procedure |
| --- | --- | --- |
| Production, upkeep, shortage | balances, remainders, caps, workers | `survival-command` |
| Queues (build, research, train, heal), speed-up, cancel | queue entries: job ID, target, quantity, reserved, finish time, rule revision | `survival-command` |
| Shared deadlines | due work | `survival-deadline` |
| World events and threat waves | a calendar in the tuning; reports in the base | `survival-deadline` |
| Training, healing | queue entries of kind train and heal; ready, away, and wounded unit counts | `survival-command` |
| Heroes: recruit, unlock, level, star, status | heroes, shard items, pity counter | `survival-hero` |
| Items and rewards | items in the base; reward bundles in the tuning | `survival-hero` (shards), `survival-command` (granting) |
| Expeditions and gathering | expeditions, tile records | `survival-expedition` |
| Shared map and reconnect | tiles, markers; change hints on streams | `survival-map` |
| Alliances, projects, rallies | the alliance record, rally records | `survival-alliance` |
| Exploration path | highest stage cleared; the stage table in the tuning | `survival-encounter` |
| Mission board | the board in the base; mission types in the tuning; a march mission is an expedition | `survival-encounter`, `survival-expedition` |
| Fights: guardians, attacks, protection, interactive battles | encounter records, wounded pool, `protected_until`, incoming marks | `survival-encounter` |

## Exposure policy

Clients change game state only through RPCs. Add every game collection to the `exposure.Register` list in `main.go` (`internal/exposure`), which blocks client storage writes and deletes. Make rankings authoritative leaderboards (clients cannot write them) or block the write hook with `exposure.Deny`, and, if alliances have rules about creation, joining, or roles, block the direct group APIs (`survival-alliance`). Record which built-in APIs stay open in the game document.

## What to verify

- **Rules, with a controlled clock:** advancing at many points equals advancing once, across rate changes, shortage, and world events; a job completes just before, at, and after its deadline; simultaneous events resolve in the recorded order.
- **Commands:** the same request ID twice gives one effect, with other arguments it is rejected; a rejected command leaves every base unchanged; units, resources, and reservations are conserved, across every base a fight touches.
- **Due work:** a stale item is a no-op; applying one twice changes nothing; equal due times resolve by `seq`.
- **Live (`nakama-verify`, when the user asks):** a call changes durable state as specified, due work resolves with the player offline, and a reconnecting client recovers state it missed.

## Skills

| Skill | Use for |
| --- | --- |
| `survival-command` | A command that changes one base: build, train, research, assign, heal, speed up, cancel |
| `survival-deadline` | Something that must resolve on time with every involved player offline; the world-event calendar |
| `survival-expedition` | Dispatch, march, arrive, gather, recall, return |
| `survival-map` | Region reads, visibility, publishing changes, reconnect |
| `survival-alliance` | Roster and roles, projects, rallies, closing the group APIs |
| `survival-hero` | Heroes: rarity, class, recruit odds and pity, levels, stars, status |
| `survival-encounter` | Guardians, the exploration path, the mission board, attacks, protection, interactive battles, casualties |

The core skills and workflows apply as well. When the `nakama-review` workflow runs, it reviews against this document, citing invariants by number.
