package survival

import (
	"math/rand/v2"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Heroes: named characters a player recruits, levels, and stars. A hero has a rarity
// (how strong, how rare, how far it can grow), a class (what it is good at), and a
// status (idle, away on an expedition, or wounded and recovering). The definitions are
// roster.go; this file is the rules.

const (
	heroIdle    = "idle"
	heroAway    = "away"
	heroWounded = "wounded"
)

var (
	errHeroNotOwned    = runtime.NewError("you do not have that hero", 5)                   // NOT_FOUND
	errHeroBusy        = runtime.NewError("that hero is away or wounded", 9)                // FAILED_PRECONDITION
	errHeroMaxLevel    = runtime.NewError("that hero is at its maximum level", 9)           // FAILED_PRECONDITION
	errHeroMaxStars    = runtime.NewError("that hero is at its maximum stars", 9)           // FAILED_PRECONDITION
	errNotEnoughShards = runtime.NewError("not enough shards", 9)                           // FAILED_PRECONDITION
	errNoHeroesForDraw = runtime.NewError("the roster has no hero of the drawn rarity", 13) // INTERNAL: a tuning bug
	errNoSuchHero      = runtime.NewError("no such hero", 5)                                // NOT_FOUND
	errHeroOwned       = runtime.NewError("you already have that hero", 6)                  // ALREADY_EXISTS
	errNotUnlockable   = runtime.NewError("that hero cannot be unlocked with shards", 9)    // FAILED_PRECONDITION
)

// heroState is one owned hero. Its shards are not here: they are an item (heroShardID), held
// whether or not the player owns the hero yet.
type heroState struct {
	Level            int    `json:"level"`
	Stars            int    `json:"stars"`
	Status           string `json:"status"`
	WoundedUntilUnix int64  `json:"wounded_until_unix,omitempty"`
}

// newRand returns a deterministic generator for a seed. The seed is made on the server
// from a secure source and recorded before the outcome it decides (I14); the generator
// itself only has to be repeatable, so a replay gives the same result.
func newRand(seed int64) *rand.Rand {
	return rand.New(rand.NewPCG(uint64(seed), 0x9E3779B97F4A7C15)) //nolint:gosec // Deterministic by design; the seed comes from crypto/rand.
}

// heroDefByID returns the roster entry for id.
func heroDefByID(id string, rules tuning) (heroDef, bool) {
	for _, h := range rules.Heroes {
		if h.ID == id {
			return h, true
		}
	}
	return heroDef{}, false
}

// rarityRank is the position of a rarity in the order, rarest highest, or -1 if unknown.
func rarityRank(rarity string, rules tuning) int {
	for i, r := range rules.RarityOrder {
		if r == rarity {
			return i
		}
	}
	return -1
}

// heroStat scales a base stat for a hero's rarity, level, and stars, in integer percent
// so the result is exact and repeatable.
func heroStat(base int64, st heroState, rarity rarityRule, rules tuning) int64 {
	scaled := base * rarity.PowerPct / 100
	growth := 100 + int64(max(st.Level-1, 0))*rules.LevelGrowthPct + int64(st.Stars)*rules.StarBonusPct
	return scaled * growth / 100
}

type recruitRequest struct {
	RequestID string `json:"request_id"`
}

type recruitOutcome struct {
	HeroID string `json:"hero_id"`
	Rarity string `json:"rarity"`
	New    bool   `json:"new"`    // false: a duplicate, which gave shards instead
	Shards int64  `json:"shards"` // the hero's shards after this recruit
	Pity   int    `json:"pity"`   // recruits since the last pity-rarity hero, after this one
}

// drawRarity picks a rarity by weight among the eligible ones, in roster order.
func drawRarity(r *rand.Rand, eligible []string, rules tuning) string {
	var total int64
	for _, name := range eligible {
		total += rules.Rarities[name].Weight
	}
	if total <= 0 {
		return eligible[len(eligible)-1]
	}
	roll := r.Int64N(total)
	for _, name := range eligible {
		roll -= rules.Rarities[name].Weight
		if roll < 0 {
			return name
		}
	}
	return eligible[len(eligible)-1]
}

// recruit draws a hero, on a base already advanced to now. The draw is by rarity weight,
// with a pity guarantee: once PityThreshold recruits in a row have missed PityMinRarity,
// the next one is at least that rarity. A hero the player already has gives shards
// instead. The cost is charged whatever the draw gives. seed decides the draw; the same
// seed and base give the same result. A rejection leaves the base unchanged.
func recruit(b base, _ recruitRequest, _ time.Time, rules tuning, seed int64) (base, recruitOutcome, error) {
	for res, c := range rules.RecruitCost {
		if b.Balances[res] < c {
			return b, recruitOutcome{}, errCannotAfford
		}
	}

	minRank := rarityRank(rules.PityMinRarity, rules)
	eligible := rules.RarityOrder
	if b.RecruitPity+1 >= rules.PityThreshold && minRank >= 0 {
		eligible = rules.RarityOrder[minRank:]
	}

	r := newRand(seed)
	rarity := drawRarity(r, eligible, rules)
	var pool []heroDef
	for _, h := range rules.Heroes {
		if h.Rarity == rarity {
			pool = append(pool, h)
		}
	}
	if len(pool) == 0 {
		return b, recruitOutcome{}, errNoHeroesForDraw
	}
	picked := pool[r.IntN(len(pool))]

	next := cloneBase(b)
	for res, c := range rules.RecruitCost {
		next.Balances[res] -= c
	}
	shardID := heroShardID(picked.ID)
	_, owned := next.Heroes[picked.ID]
	if owned {
		next = grant(next, reward{Items: map[string]int64{shardID: rules.Rarities[rarity].DuplicateShards}})
	} else {
		next.Heroes[picked.ID] = heroState{Level: 1, Status: heroIdle}
	}

	if rarityRank(rarity, rules) >= minRank {
		next.RecruitPity = 0
	} else {
		next.RecruitPity++
	}
	return next, recruitOutcome{HeroID: picked.ID, Rarity: rarity, New: !owned, Shards: next.Items[shardID], Pity: next.RecruitPity}, nil
}

type levelHeroRequest struct {
	RequestID string `json:"request_id"`
	HeroID    string `json:"hero_id"`
}

type levelHeroOutcome struct {
	HeroID string           `json:"hero_id"`
	Level  int              `json:"level"`
	Cost   map[string]int64 `json:"cost"`
}

// levelHero raises an owned hero one level for resources, up to its rarity's cap, on a
// base already advanced to now. The cost grows with the level the hero has. A rejection
// leaves the base unchanged.
func levelHero(b base, req levelHeroRequest, _ time.Time, rules tuning) (base, levelHeroOutcome, error) {
	st, ok := b.Heroes[req.HeroID]
	def, known := heroDefByID(req.HeroID, rules)
	if !ok || !known {
		return b, levelHeroOutcome{}, errHeroNotOwned
	}
	if st.Level >= rules.Rarities[def.Rarity].MaxLevel {
		return b, levelHeroOutcome{}, errHeroMaxLevel
	}
	cost := make(map[string]int64, len(rules.LevelCost))
	for res, perLevel := range rules.LevelCost {
		cost[res] = perLevel * int64(st.Level)
	}
	for res, c := range cost {
		if b.Balances[res] < c {
			return b, levelHeroOutcome{}, errCannotAfford
		}
	}

	next := cloneBase(b)
	for res, c := range cost {
		next.Balances[res] -= c
	}
	st.Level++
	next.Heroes[req.HeroID] = st
	return next, levelHeroOutcome{HeroID: req.HeroID, Level: st.Level, Cost: cost}, nil
}

type starHeroRequest struct {
	RequestID string `json:"request_id"`
	HeroID    string `json:"hero_id"`
	// UseWild lets the star spend the wildcard shards of the hero's rarity for whatever its own
	// shards do not cover. The player opts in each time, so a scarce wildcard is never spent
	// without asking.
	UseWild bool `json:"use_wild,omitempty"`
}

type starHeroOutcome struct {
	HeroID    string `json:"hero_id"`
	Stars     int    `json:"stars"`
	Shards    int64  `json:"shards"`               // the hero's own shards left after paying
	WildSpent int64  `json:"wild_spent,omitempty"` // wildcard shards spent on this star
}

// starHero spends shards to give an owned hero its next star, up to its rarity's cap, on a
// base already advanced to now. The next star costs StarShardBase x (stars + 1) shards, paid
// from the hero's own shards first and then, if the request allows it, from the wildcard shard
// of its rarity. A rejection leaves the base unchanged.
func starHero(b base, req starHeroRequest, _ time.Time, rules tuning) (base, starHeroOutcome, error) {
	st, ok := b.Heroes[req.HeroID]
	def, known := heroDefByID(req.HeroID, rules)
	if !ok || !known {
		return b, starHeroOutcome{}, errHeroNotOwned
	}
	if st.Stars >= rules.Rarities[def.Rarity].MaxStars {
		return b, starHeroOutcome{}, errHeroMaxStars
	}
	need := rules.StarShardBase * int64(st.Stars+1)
	shardID := heroShardID(req.HeroID)
	fromOwn := min(b.Items[shardID], need)
	fromWild := need - fromOwn
	wildID, hasWild := wildShardFor(def.Rarity, rules)
	if fromWild > 0 && (!req.UseWild || !hasWild || b.Items[wildID] < fromWild) {
		return b, starHeroOutcome{}, errNotEnoughShards
	}

	next := cloneBase(b)
	next.Items[shardID] -= fromOwn
	if fromWild > 0 {
		next.Items[wildID] -= fromWild
	}
	st.Stars++
	next.Heroes[req.HeroID] = st
	return next, starHeroOutcome{HeroID: req.HeroID, Stars: st.Stars, Shards: next.Items[shardID], WildSpent: fromWild}, nil
}

type unlockHeroRequest struct {
	RequestID string `json:"request_id"`
	HeroID    string `json:"hero_id"`
}

type unlockHeroOutcome struct {
	HeroID string `json:"hero_id"`
	Shards int64  `json:"shards"` // the hero's shards left after paying
}

// unlockHero turns a hero's shards into the hero, on a base already advanced to now: a hero the
// player does not own joins at level 1 for its rarity's UnlockShards. Only the hero's own
// shards count; wildcards are for stars. A rarity with no UnlockShards is obtained only by
// recruiting. A rejection leaves the base unchanged.
func unlockHero(b base, req unlockHeroRequest, _ time.Time, rules tuning) (base, unlockHeroOutcome, error) {
	def, known := heroDefByID(req.HeroID, rules)
	if !known {
		return b, unlockHeroOutcome{}, errNoSuchHero
	}
	if _, owned := b.Heroes[req.HeroID]; owned {
		return b, unlockHeroOutcome{}, errHeroOwned
	}
	need := rules.Rarities[def.Rarity].UnlockShards
	if need <= 0 {
		return b, unlockHeroOutcome{}, errNotUnlockable
	}
	shardID := heroShardID(req.HeroID)
	if b.Items[shardID] < need {
		return b, unlockHeroOutcome{}, errNotEnoughShards
	}

	next := cloneBase(b)
	next.Items[shardID] -= need
	next.Heroes[req.HeroID] = heroState{Level: 1, Status: heroIdle}
	return next, unlockHeroOutcome{HeroID: req.HeroID, Shards: next.Items[shardID]}, nil
}

// recoverHeroes returns wounded heroes whose recovery time has come to idle. It depends
// only on the time it is advanced to, so advancing in pieces gives the same result as
// advancing once.
func recoverHeroes(b base, t int64) base {
	for id, h := range b.Heroes {
		if h.Status == heroWounded && h.WoundedUntilUnix <= t {
			h.Status = heroIdle
			h.WoundedUntilUnix = 0
			b.Heroes[id] = h
		}
	}
	return b
}
