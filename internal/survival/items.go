package survival

// Items and rewards.
//
// An item is anything a player holds a count of that is not a produced resource: a hero's
// shards, wildcard shards, a premium currency, a token. The base keeps the counts in Items, by
// item ID. Every item is defined in the tuning (tuning.Items) except a hero's shards, which
// exist for every hero in the roster and need no entry (heroShardID names them).
//
// A reward is the bundle a rule pays out: resources, items, and workers. Every source of gain
// (a duplicate recruit, a stage cleared, a mission claimed) pays through grant, so a title that
// adds a kind of gain adds it to reward once and every source can pay it.

// Item kinds: what the rules do with an item.
const (
	itemPlain     = "plain"      // held and counted, with no rule of its own: a currency, a token
	itemHeroShard = "hero_shard" // one hero's shards: unlock the hero, then star it
	itemWildShard = "wild_shard" // stands in for the shards of any hero of one rarity, when starring
)

// itemDef is one kind of item.
type itemDef struct {
	ID     string
	Kind   string
	HeroID string // itemHeroShard: whose shards
	Rarity string // itemWildShard: the rarity it stands in for
}

// heroShardID is the item ID of a hero's shards.
func heroShardID(heroID string) string { return heroShardPrefix + heroID }

// wildShardFor returns the wildcard shard that stands in for heroes of a rarity, if the tuning
// has one.
func wildShardFor(rarity string, rules tuning) (string, bool) {
	for _, it := range rules.Items {
		if it.Kind == itemWildShard && it.Rarity == rarity {
			return it.ID, true
		}
	}
	return "", false
}

// reward is what a rule grants. Amounts are positive: a reward never takes anything away.
// Resources are milli-units, items are counts.
type reward struct {
	Resources map[string]int64 `json:"resources,omitempty"`
	Items     map[string]int64 `json:"items,omitempty"`
	Workers   int64            `json:"workers,omitempty"`
}

// empty reports whether the reward grants nothing.
func (r reward) empty() bool {
	for _, n := range r.Resources {
		if n > 0 {
			return false
		}
	}
	for _, n := range r.Items {
		if n > 0 {
			return false
		}
	}
	return r.Workers <= 0
}

// clone deep-copies the reward, so an outcome never shares a map with the tuning.
func (r reward) clone() reward {
	return reward{Resources: copyMapOrNil(r.Resources), Items: copyMapOrNil(r.Items), Workers: r.Workers}
}

// grant adds a reward to b and returns it. b must be the caller's own copy (from cloneBase):
// its maps are changed in place. Resources are credited above the storage cap, as loot is: a
// cap limits what production adds, not what a player is given. Amounts that are not positive
// are ignored, so a mistuned table can never take from a player; the tuning tests reject them.
func grant(b base, r reward) base {
	for res, n := range r.Resources {
		if n > 0 {
			b.Balances[res] += n
		}
	}
	if len(r.Items) > 0 && b.Items == nil {
		b.Items = map[string]int64{}
	}
	for id, n := range r.Items {
		if n > 0 {
			b.Items[id] += n
		}
	}
	if r.Workers > 0 {
		b.Workers += r.Workers
	}
	return b
}
