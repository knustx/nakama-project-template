---
name: survival-hero
description: Extend or adapt survival-strategy heroes (rarity, class, status, recruit odds and pity, levels, stars, and how a hero affects expeditions and fights). Use when the active context imports context/genres/survival-strategy.md and a feature changes the hero roster, how heroes are obtained or grown, or what they do.
---

# Heroes

The compiled reference is `internal/survival/roster.go` (the data), `hero.go` (the rules), `items.go` (shards as items, and the reward bundle), and `combat.go` (what a hero does in a fight). Read them first. Follow `survival-command` for commands. The invariants it leans on are I1, I4, I5, I10, and I14.

## The concepts

| Concept | Where | What it is |
| --- | --- | --- |
| Rarity | `rarityRule`, `RarityOrder` | Recruit weight, level cap, star cap, shards a duplicate gives, shards that unlock a hero (zero: recruit only), and a stat multiplier. The order ranks them, rarest last. |
| Class | `classRule` | One kind of advantage: power in a fight (vanguard), carry capacity (ranger), or fewer casualties (medic). |
| Hero | `heroDef` | A roster entry: name, class, rarity, and level-1 stats. |
| Owned hero | `heroState` in `base.Heroes` | Level, stars, status, and wounded-until. |
| Shards | `base.Items[heroShardID(id)]` | A hero's shards are an item, held whether or not the hero is owned, so any reward can grant them. Enough of them unlock the hero; after that they buy stars. |
| Wildcard shard | an `itemWildShard` in `tuning.Items` | Stands in for any hero's shards of one rarity, for stars only, and only when the request sets `use_wild`. |
| Status | `heroIdle`, `heroAway`, `heroWounded` | Idle heroes can lead an expedition. Away is on one. Wounded is recovering until a time, and `advance` returns it to idle then. |
| Enemy | `enemyDef` | Type (beast, raider, giant), tier, stats, and loot. See `survival-encounter`. |

Every name and number in `roster.go` and `tuning.go` is a placeholder. The shapes are the genre's; a title replaces the entries and records them in the game document.

## Commands

| RPC | Rule | Does |
| --- | --- | --- |
| `recruit_hero` | `recruit` | Charges the cost, draws a rarity by weight (guaranteed at least the pity rarity after `PityThreshold` misses), picks a hero of that rarity, and adds it or, for a duplicate, adds shards |
| `level_hero` | `levelHero` | One level for `LevelCost x current level`, up to the rarity's cap |
| `star_hero` | `starHero` | One star for `StarShardBase x (stars + 1)` shards, up to the rarity's cap: the hero's own first, then its rarity's wildcards if `use_wild` |
| `unlock_hero` | `unlockHero` | An unowned hero joins at level 1 for its rarity's `UnlockShards` of its own shards |
| `dispatch_expedition` | `dispatch` | An optional `hero_id` sends an idle hero with the party (`survival-expedition`) |

All are `survival-command` commands: pure rules, a receipt, one atomic commit.

## Randomness (I14)

`recruit` takes a `seed` argument, and the same base and seed give the same result. The adapter (`recruitRule`) makes the seed from `crypto/rand` on the server each attempt. A retry after a conflict draws again, which is fine because nothing was committed, and a repeat of a committed request returns its receipt without drawing. The outcome recorded in the receipt is the record of what was drawn.

The fight's seed is different: it decides an outcome that happens later and that a client could exploit if it could see it (recall before a predicted defeat). It is therefore made at dispatch and kept only in the due-work record, which clients cannot read. Never put such a seed in the base or in a response.

## What a hero does

- **In a fight:** its stats, scaled by rarity, level, and stars, are added to the party's. A vanguard adds a percentage to the whole party's power. A medic removes a percentage of the casualties. A hero on the losing side is wounded for `HeroWoundSeconds`.
- **On a march:** a ranger raises the party's carry capacity.

## Extending it

- **New class or perk:** add the constant and its `classRule`, apply the perk in one place (`partyPower`, `resolveCombat`, or `arrive`), and test it against a hero of identical stats with another class, as `TestResolveCombat` does for the medic.
- **New rarity:** add it to `RarityOrder` (the order is the rank) and `Rarities`, and give it at least one hero. `TestDefaultRosterIsConsistent` fails if a rarity has no hero, because a draw of it would fail.
- **A different recruit model** (event banners, summon tickets): keep the draw a pure function of the base and a seed.
- **A new source of shards** (a story mission, a stage reward, a shop): grant them as a `reward` with `Items: {heroShardID(id): n}`. Never write shards anywhere else.

## Tests to keep passing

- The roster is consistent: rarer means stronger and less likely, every rarity and class has a hero, every class a hero uses exists.
- `recruit`: cost and affordability at the boundary, a new hero versus a duplicate's shards, the same seed gives the same result, the draw follows the weights over many seeds, pity fires exactly at the threshold and not before, and pity resets on a hit.
- `levelHero` and `starHero`: the cost at the boundary, the caps, an unowned hero, and a rejection leaves the base unchanged. Wildcards: only with `use_wild`, only the hero's rarity, and only after its own shards.
- `unlockHero`: exactly enough and one short, already owned, a recruit-only rarity, and wildcards never unlock.
- The item table: valid unique IDs, known kinds, one wildcard per rarity, and no collision with a hero's shard ID (`TestItemTableIsConsistent`).
- Status: dispatch sends the hero away, away and wounded heroes cannot lead, a hero comes home idle after a win and wounded after a defeat, recovery is exactly at its time, and advancing in pieces equals advancing once.

## Done means

- [ ] Each rule is pure, with a seed argument if it draws, and its rejection leaves the base unchanged.
- [ ] A seed that decides a later outcome is stored where clients cannot read it (I14).
- [ ] Hero state changes commit with the base, one version-checked write (I4).
- [ ] The roster, odds, pity rule, growth, and wound time are rows in the game document.
