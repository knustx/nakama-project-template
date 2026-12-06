---
name: survival-encounter
description: Extend or adapt survival-strategy fights (guardians and enemies, the exploration path of stages, the mission board, attacks between players, protection, rallies, and interactive live battles) with casualties, wounded units, and apply-once results. Use when the active context imports context/genres/survival-strategy.md and participants' state is decided by a contest.
---

# Fights

The compiled reference is `internal/survival/combat.go`, `attack.go`, `attack_due.go`, `battle.go`, `encounter.go`, `encounter_rpc.go`, and `battle_match.go`. Read the pure files first. The invariants here are I7, I8, I10, I13, and I14. Every fight, however it is started, ends in the same place: casualties split into dead and wounded, loot, wounded heroes, a party that marches home as an ordinary returning expedition, and a result applied once.

## Kinds of fight

| Kind | Started by | Decided by | Applied by |
| --- | --- | --- | --- |
| **Guardian**, automatic | a gathering party arriving at a guarded tile | `resolveCombat`, from a seed | `arrive`, with the arrival |
| **Guardian**, interactive | the same, sent with `interactive: true` | a live match, `battleRound` each round | `finishEncounter`, by the match or the timeout |
| **Attack** | `attack` against another player | `strike`: both garrisons and parties | `resolveAttack`, from the worker, writing both bases |
| **Rally** | alliance members, one joint attack (`survival-alliance`) | `strike` on the combined party | `resolveRally`, from the worker |
| **Exploration stage** | `explore`, the next stage on the path | a fixed power check, no roll | `explore`, in the command's one commit |
| **Mission**, from the base | `start_mission` | a fixed power check, no roll | `startMission`, in the command's one commit |
| **Mission**, at the end of a march | `start_mission` on a march mission | a fixed power check on arrival | `arriveMission`, from the worker; the reward is granted on the return |

`strike` and `resolveCombat` share one casualty formula (`casualtiesFor`): the winner loses little when the win was overwhelming and up to half when it was narrow, the loser at least half and at most nine tenths, a medic hero removes a share, and `WoundedPct` of the loss is wounded (healable with `heal`) rather than dead.

## Guardians and enemies

An enemy has a type (beast, raider, giant), a tier, stats, and loot. `guardianFor` is a fixed function of tile position, with no randomness: tiles near the base are unguarded, the tier rises with distance, and the enemy within a tier is chosen by position. A win takes the loot and holds the guardian down for `GuardianRespawnSeconds`; a defeat or a retreat gathers nothing and leaves it standing.

## The exploration path

A fixed list of stages (`tuning.Stages`, `explore.go`) that a player clears in order, to make them keep growing. Each stage has a power, optional building-level gates (`requirement`, usually the headquarters), and a reward paid once, on the first clear. `base.ExploreStage` is the highest stage cleared.

- **Nothing is lost.** The party is every ready unit plus an optional idle hero; no unit or hero leaves the base, dies, or is wounded, so the stage needs no march, due work, or shared record.
- **No roll.** The party wins when `partyPower` reaches the stage's power. A loss is free, so a random swing would only reward retrying; a fixed check makes the next stage a target to grow towards. A defeat is an outcome (`victory: false`, both powers), not an error, so the client can show how far short the party was.
- **A reward is a `reward`** (`items.go`): any resources, items (shards, wildcards, currencies), or workers the title defines. It is copied into the outcome, never shared with the tuning.
- **A title replaces the table.** `defaultStages` is a placeholder formula; a title lists its own stages, and `TestTuningNamesOnlyListedResources` checks each reward and gate against the tuning.

## The mission board

A building (`MissionBuilding`, the tower) offers missions (`mission.go`): `MissionSlots` by its level, refilled on a calendar. Every mission is a battle that can be lost and never costs a unit or a hero, decided like an exploration stage. A lost mission stays until it expires, so the player can grow and retry; a won one pays and frees its slot.

- **A type** (`missionType`) says what opens it (`requirement`s, usually tower levels), its draw weight, whether it is fought at the end of a march (`March`: the party leaves with the units the player sends) or from the base (every ready unit), whether a hero fights it alone (`HeroOnly`), and per tower level its power and the rewards one of which a mission pays. The template's four (beast, cache, survivors, journey) are placeholders.
- **Refill is a step of `advance`.** At each multiple of `MissionRefillSeconds`, expired missions nobody is fighting leave and empty slots fill from the types open at that second; a tower level finishing fills the board at once. At one second the order is a world event, a finished job, then the refill. The draws come from `BoardSeed` and `BoardSerial`, so advancing once or in pieces draws the same missions (I3), and every mission ID is unique.
- **Everything that decides an offer is copied into it** (power, reward, march, spot), so a retune never changes a mission already offered.
- **A march mission is held** (`ExpeditionID`) while its party is out: it cannot expire, and a second party cannot go. A defeat on arrival or a recall frees it.

## Attacks and protection

- An attack writes an `incoming` mark onto the defender's base in the same commit as the dispatch. The settling rule (`settle.go`) then stops the defender's base from being advanced past the arrival, so the attack meets the garrison as it stood at its arrival time even if the worker applies it later (I7). The mark is removed on landing, on recall, and on cancel.
- **Protection** is checked at the arrival second, not the processing time (I13): a shield that ends exactly then is down. A new base is shielded for `StartProtectionSeconds`, a raided base for `HitProtectionSeconds` (a raid never shortens a longer shield), and attacking or joining a rally breaks the attacker's own shield. Attacking an ally is refused.
- The defending party is every ready unit led by the strongest idle hero (the lowest ID on a tie, never map order). A win takes `LootPct` of each resource above the vault, bounded by what the survivors can carry. The defender is told by a report (the newest ten are kept).
- A recalled attack never lands, and clears the defender's mark in the same commit.

## Interactive fights

An expedition sent as interactive does not have its guardian fight decided on arrival. It becomes **engaged**: an encounter record freezes the party as it stood and a seed (read-0, so the seed never reaches a client), and a timeout is scheduled for `EncounterWindowSeconds`. The player opens a battle with `start_battle` and plays it over the socket.

- **The match** relays one stance per tick (`assault`, `guard`, `retreat`) into the pure `battleRound` and tells the player the state. It owns nothing durable. Client messages: op 1 `{"stance": ...}`; server messages: op 2 the battle state, op 3 the result.
- **One result, applied once.** A finished battle and the timeout both go through `encounterCommit`, which also deletes the encounter record under the version it was read at (I8). Whichever lands second finds the record gone and does nothing.
- **Recovery is the timeout.** A match lives in memory and is lost on a restart, and a player may never come. The timeout then decides the fight from the frozen party and seed, and the result is exactly what an ordinary arrival from that seed would have given (a test pins this).
- **A battle is opened once.** A player may rejoin its match while it is alive, but a lost match is not started again from the first round: replaying the same seed would let a player use what the first attempt showed them, so `start_battle` answers a lost battle with "its result is decided at the deadline".
- **The battle's randomness is independent of the automatic fight's.** Each round's roll is mixed from the seed and the round number (`battleRoll`), on a stream of its own. If the first round rolled what the timeout's fight rolls, a client could read the roll off its damage, see whether letting the timeout decide would win, and play only when it would lose. A test pins the independence (I14).
- **The match has an empty label**, because a label is visible to clients that list matches and the encounter's ID contains the player's user ID.

## Decisions to record

The power and damage formulas, the roll spread, the stance table, the casualty split, how heroes affect fights, guardian placement and respawn, the exploration stage table (powers, gates, rewards), the mission types, slots, refill and expiry, shield lengths, loot share and the vault, and whether interactive fights exist for each kind of encounter. All are tuning or rows in the genre document's Decisions table.

## Tests to keep passing

Casualty formula exactly in close fights (a flipped winner and loser coincide in lopsided ones); a shield ending at the arrival second; the defender's incoming mark's whole life; conservation of units and resources across both bases through an attack's return; the same seed gives the same fight; the timeout equals an ordinary arrival; a retreat gathers nothing; an engaged party is conserved to home; the match ignores other players, bad stances, and extra moves in a tick; an exploration stage at its power exactly, one short, and one over, in order, gated, paid once, and never costing a unit or a hero; the mission board fills at its refill and at a tower level, opens types with the tower, expires only what nobody is fighting, and is additive across advances; a mission's boundary, its hero-only party, its march won, lost, and recalled.

## Done means

- [ ] A result is applied once, in a commit that also removes or flips its record under a version (I8).
- [ ] Anything a client could exploit if it could see it (a seed) lives only in a read-0 record.
- [ ] Both bases of a two-player fight are written together, each under its version (I4).
- [ ] Protection and the garrison are evaluated at the effective time (I7, I13).
- [ ] Every fight kind has a recovery path that does not depend on a match or a client.

## Incoming marks: held while their cause lives

A defender's base waits for an attack that is due at or before the moment their own command runs (I7). The mark is written in the same commit as the attack's due work (I4) and cleared in the same commit that applies it (I8), so a live mark always has a worker item that will land it, however late: **a mark is never dropped for being old**, because that would lose an attack the worker was merely slow to apply. The one way a mark outlives its cause is a fault outside the rules (records deleted by hand). So a command or a read that finds an overdue mark checks its cause (`dropOrphanedIncoming`): an attack mark needs its attacker's expedition still marching as an attack (`attackStillPending`), a rally mark needs the rally record. A mark with no cause is removed in that command's commit (or ignored by a read), so the defender is never locked by something that can no longer land. The check reads storage only when a mark is overdue. Watch parked due work (`survival-deadline`): an item that keeps failing is the one case where a defender still waits, and it is an operations alarm, not a rule.
