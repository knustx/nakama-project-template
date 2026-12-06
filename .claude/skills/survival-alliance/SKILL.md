---
name: survival-alliance
description: Extend or adapt survival-strategy alliances (roster, roles, joint projects, rallies and sieges, removing members, leadership, closing the direct group APIs). Use when the active context imports context/genres/survival-strategy.md and players act together as a group.
---

# Alliances and rallies

The compiled reference is `internal/survival/alliance.go` (pure rules), `alliance_rpc.go` (the Nakama glue), `rally.go` (pure), and `rally_rpc.go`. Read them first. Follow `survival-command` for the command shape. The invariants this leans on are I4, I7, I8, I10, I11, and I13.

## The model: the record is the truth

The alliance record (`allianceRecord`) holds who belongs and what role each has: the roster, the leader, the admins, and the players barred from rejoining. **Every change to any of it is one commit of that record under the version it was read at.** Competing changes (two joins for the last place, a removal racing a contribution, two promotions of the same member) therefore serialize on the record by construction, and nothing needs retry ordering to stay right.

The Nakama group is a **mirror**: it is kept in line by durable due work (`alliance_mirror`, `alliance_mirror.go`) that each roster change schedules in the same commit, and used only for what groups are for (chat, a roster a client can list). The worker reconciles the group to the record as it stands when the item runs (`mirrorPlan`, a pure function: add the missing members, raise the leader, then remove the unlisted), so a crash between commit and call loses nothing, a repeated or late item does no harm, and a failing group call fails the item, which is retried and finally parked instead of being forgotten. Nothing in the game asks the group who is a member or what they may do. This is deliberate: an earlier design made the group the truth, and since a group call cannot be committed with our records it produced real races (a removed player rejoining at once, a promotion applied twice, an orphan group).

A base's `AllianceID` is a cache that says where to look. Every command checks the caller against the record, never against the cache.

## What exists

| RPC | Role | Does |
| --- | --- | --- |
| `create_alliance` | none | Makes (or finds, by request ID) a mirror group, the record with the caller as leader, and caches it; costs resources |
| `join_alliance` | none | Adds the caller to the roster unless barred or full; joining twice is a no-op, so a repeat completes |
| `leave_alliance` | member | Removes the caller. The leader may only leave alone, which dissolves the alliance; otherwise they transfer leadership first |
| `kick_member` | admin | Removes a member the caller outranks, bars them from rejoining for a cooldown, and clears their cache, in one commit |
| `promote_member`, `demote_member` | leader | Member to admin and back. A repeat changes nothing, so two requests give one admin however they interleave |
| `transfer_leadership` | leader | Hands leadership to a member; the old leader becomes an admin and can then leave |
| `start_project`, `contribute` | admin, member | A joint project that completes exactly once; each resource is capped at what is still needed and only that is charged |
| `launch_rally`, `join_rally`, `cancel_rally` | admin, member, leader or officer | A joint attack; see below |
| `get_alliance` | member | The roster with roles, the level, the project |

Roles map to what each may do through `tuning.AllianceRoleLimit`: each action names the highest role allowed to do it (0 leader, 1 admin, 2 member).

## Rallies

A rally is a joint attack assembled during a join window, then fought once. Its ID is a hash of the leader and the request ID with a `rally~` prefix (`rallyIDFor`): two leaders who pick the same request ID never collide, it fits Nakama's 128-byte key limit however long the request ID, and a client cannot choose it as an expedition ID, because a request ID cannot contain `~`. A rally ID from a client is checked with `validRallyID` before it is used as a key. Launching, joining, and cancelling as an officer rewrite the alliance record unchanged under the version they read it at (`guardAlliance`), so a demotion or a removal that lands in between makes the commit fail and the command run again, instead of being overtaken.

- `launch_rally` commits the leader's units and marks the target's base incoming until the deadline, so the target is not advanced past it (I7). Each member's committed units sit in their own base as a `mustering` expedition, due at the deadline, so reserving units and heroes and the settling rule work as for any expedition. A member can only join if they could reach the target before the deadline.
- **The target can never join its own rally**, nor can an ally of the target: joining is checked as launching is. Otherwise one base would be both a member and the defender, written twice in one commit.
- At the deadline one fight resolves for everyone (`resolveRally`, from the worker), under the tuning the rally launched with. The strongest hero among the members leads and gives its class perk. **Casualties and loot are split by committed units with exact integer rounding, and the total lost is split first**, so nothing is created or lost and no member loses more than they sent (`splitCasualties`). Every base involved, and the rally's removal, commit together, each under the version it was read at (I4).
- `cancel_rally` returns everyone's units at once, and is refused from the deadline on: the rally is due, and calling it off then would let the target escape an attack that was already due. It does not advance other players' bases; it only changes their mustering expedition.
- A rally's size is `RallyBaseMembers` plus one per alliance level above 1. Units already committed stay committed if the member leaves or is removed.

## Closing the direct group APIs

A client could otherwise create, join, administer, and delete groups with no rules. `registerAlliance` denies every group-changing before-hook (`exposure.Deny`): create, update, delete, join, leave, add, ban, kick, promote, demote. The list hooks stay open so a client can find an alliance to join. Before-hooks fire only for client calls, so the worker's own `nk.Group*` calls are unaffected.

## Scouting: allies are shown only after a trust period

`join_alliance` takes anyone who is not barred, and an ally's bases and marches are shown to allies wherever they are. Left alone, that is a scouting tool: join, read every ally's positions, leave. So a member sees their allies only once they have belonged for `AllianceTrustSeconds` (`viewerOf`, from the join date the base caches in `alliance_since_unix`, set by `joinedBase` and cleared by `leaveAlliance`). Until then they are shown what a stranger at their position would be. A repeat join keeps the original date, and leaving then rejoining starts the wait again. Zero turns the delay off (the smoke profile does). A title that wants invitations or applications as well adds them as commands; the delay does not depend on them.

Other rules worth keeping: a rally has a deadline, and a cancelled or kicked member's party is brought home by due work, so nothing waits on a player who is offline.
