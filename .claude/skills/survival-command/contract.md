# The survival core's client contract

This is what a client can rely on. A game records its own changes to it in the game document's Client contract table, and renames the constructs (resources, buildings, units) through its Vocabulary. Ids and shapes here are the template's defaults.

## Rules that apply to every command

- **Request ID.** Every command carries `request_id`: 1 to 64 characters of letters, digits, `-` and `_`. Sending the same request again, with the same arguments, returns the first outcome and applies nothing, so a client that lost a response may simply resend. Reusing an ID with different arguments is rejected (code 3).
- **Identity.** The player is the authenticated caller. No request names its own player, and server-to-server calls are refused.
- **Errors.** gRPC codes: 3 invalid argument, 5 not found, 6 already exists, 7 permission denied, 9 failed precondition (a rule said no: cannot afford, queue full, shielded), 10 aborted (**retry**: a competing write, or results of an earlier step are still being applied), 13 internal.
- **Quantities.** Resources are integer milli-units; items are plain counts. Times are Unix seconds.
- **Items.** `items` in the base maps item ID to count. A hero's shards are the item `shard_<hero id>`, held whether or not the hero is owned; a wildcard shard is `wild_shard_<rarity>`. A **reward** (from any source) is `resources`, `items`, and `workers`, each omitted when empty.
- **Reads** never write. `get_base` and `get_region` show a view as of a time. If a due step has not been applied yet, `get_base` shows the base as of that step and sets `"settling": true`.

## RPCs

| RPC | Request | Response |
| --- | --- | --- |
| `get_base` | none | the caller's base (balances, items, `explore_stage`, `missions`, units, heroes, queue, expeditions, incoming, reports, protection, alliance) |
| `start_build` | `request_id`, `building` | `job_id`, `building`, `finish_unix`, `cost` |
| `train` | `request_id`, `quantity` | `job_id`, `quantity`, `finish_unix`, `cost` |
| `heal` | `request_id`, `quantity` | `job_id`, `quantity`, `finish_unix`, `cost` |
| `cancel_job` | `request_id`, `job_id` | `job_id`, `refunded` |
| `recruit_hero` | `request_id` | `hero_id`, `rarity`, `new`, `shards` (the hero's shard count after this draw), `pity` |
| `level_hero` | `request_id`, `hero_id` | `hero_id`, `level`, `cost` |
| `star_hero` | `request_id`, `hero_id`, `use_wild?` (let the rarity's wildcard shards cover what the hero's own do not) | `hero_id`, `stars`, `shards` (the hero's own left), `wild_spent` |
| `unlock_hero` | `request_id`, `hero_id` | `hero_id`, `shards` (left). Code 6 if already owned, 9 if short of shards or the rarity is recruit-only |
| `explore` | `request_id`, `hero_id?` | `stage`, `victory`, `party_power`, `stage_power`, `reward` (empty on a defeat; a defeat costs nothing). Code 9 when the path is complete or the stage needs a higher building |
| `start_mission` | `request_id`, `mission_id`, `units?` (a march mission only: how many go), `hero_id?` (required for a hero-only mission) | `mission_id`, `type`, `mission_power`, and either, from the base, `victory`, `party_power`, `reward` (a defeat costs nothing and the mission stays), or, for a march, `expedition` (decided on arrival). Code 9 if expired or already being fought |
| `dispatch_expedition` | `request_id`, `x`, `y`, `units`, `hero_id?`, `interactive?` | the expedition |
| `recall_expedition` | `request_id`, `expedition_id` | the expedition |
| `attack` | `request_id`, `target_user_id`, `units`, `hero_id?` | the expedition |
| `create_alliance` | `request_id`, `name` | `alliance_id` |
| `join_alliance` | `request_id`, `alliance_id` | `alliance_id` |
| `leave_alliance` | `request_id`, `alliance_id` | `{}` |
| `kick_member`, `promote_member`, `demote_member`, `transfer_leadership` | `request_id`, `target_user_id` | `target_user_id`, `role` (`leader`, `admin`, `member`, or `removed`) |
| `get_alliance` | none | `alliance_id`, `level`, `leader`, `admins`, `members`, `my_role`, `project`, `completed` |
| `get_events` | none | `now`, `events`: those active now and those beginning in the next 48 hours (`id`, `name`, `start_unix`, `end_unix`, `active`, `wave`) |
| `start_project` | `request_id`, `project_id` | `project_id` |
| `contribute` | `request_id`, `resources` (resource to amount) | `contributed`, `completed`, `level` |
| `launch_rally` | `request_id`, `target_user_id`, `units`, `hero_id?` | `rally_id` (an opaque string starting `rally~`: treat it as a token, never parse it), `join_deadline_unix` |
| `join_rally` | `request_id`, `rally_id`, `units`, `hero_id?` | `rally_id`, `join_deadline_unix` |
| `cancel_rally` | `request_id`, `rally_id` | `rally_id` |
| `start_battle` | `expedition_id` | `match_id`, `deadline_unix` (join the match over the socket). A battle is opened once: asking again returns the same match while it is alive, and a lost one answers code 9 (its result is decided at the deadline) |
| `get_region` | `rx`, `ry` | `rx`, `ry`, `as_of_unix`, `tiles`, `markers` (a member's allies appear, flagged `ally`, only after the alliance trust period; before it they are shown like strangers) |
| `watch_region`, `unwatch_region` | `rx`, `ry` | `{}` (**socket only**; only a region that contains a tile in the caller's sight, else code 7) |

A **mission** on the board is `id`, `type`, `level`, `power`, `reward`, `march`, `hero_only`, `x`, `y` (a march's spot), `expires_unix`, and `expedition_id` while a party is on its way. The board refills on a calendar; an expired mission may still be listed until the next refill, but cannot be started.

An **expedition** is `id`, `phase` (`marching`, `mustering`, `engaged`, `returning`), `kind` (`gather`, `attack`, `rally`, `mission`), `units`, `hero_id`, `x`, `y`, `start_unix`, `arrive_unix`, `home_unix`, `deadline_unix`, and once it has landed `outcome` (`unopposed`, `victory`, `defeat`, `retreat`, `blocked`, `cancelled`), `enemy_id`, `dead`, `wounded`, `hero_wounded`, `resource`, `cargo`, `loot`, and for a mission march `mission_id` and, once won, the `reward` it carries home. A fight's seed is never in any response.

## Notifications (persistent)

| Code | When | Content |
| --- | --- | --- |
| 1003 | a gathering party reached its tile | `expedition_id`, `outcome`, `enemy_id`, `resource`, `cargo`, `dead`, `wounded` |
| 1004 | a party is home | `expedition_id`, `resource`, `cargo` |
| 1005 | your attack landed | `expedition_id`, `outcome`, `dead`, `wounded`, `loot` |
| 1006 | your base was attacked | `attacker_id`, `outcome` |
| 1007 | your alliance's rally landed | `rally_id`, `outcome`, `dead`, `wounded`, `loot` |
| 1008 | your party met a guardian and is engaged: open the battle | `expedition_id`, `enemy_id`, `deadline_unix` |
| 1009 | a fight was decided (played out or timed out) | `expedition_id`, `outcome`, `dead`, `wounded`, `loot` |
| 1010 | your party fought its mission | `expedition_id`, `mission_id`, `outcome`, `reward` (on a victory; granted when the party is home) |

A client that misses a notification loses nothing: it reads `get_base`. Attacks on a base, and the waves that hit every base, are listed in its `reports` (the newest ten; a wave's `attacker_id` is `wave:<event id>`). (1001 is the daily reward, 1002 a matured deposit, and 101 a second device signing in.)

## The battle match (`survival_battle`)

Join the match returned by `start_battle` over the socket. Only the player whose fight it is may join, on one connection at a time. All messages are JSON.

| Op | Direction | Payload |
| --- | --- | --- |
| 1 | client to server | `{"stance": "assault" \| "guard" \| "retreat"}`, one move taken per tick |
| 2 | server to client | the battle state after each round, and on joining: `round`, `party_hp`, `party_max_hp`, `enemy_hp`, `enemy_max_hp`, `done`, `outcome` |
| 3 | server to client | `{"outcome", "dead", "wounded"}` once the result has been applied; `{"outcome": "decided_elsewhere"}` if the deadline decided the fight first |

If the match is lost or never joined, the fight is decided for the player when `deadline_unix` passes.

## Region streams

`watch_region` joins a hidden subscription. A stream message (`stream_data`, mode 100, label `<world>:<rx>:<ry>`) is a **hint only**: `{"rx", "ry", "as_of_unix"}`. On a hint, or after a reconnect, call `get_region`.
