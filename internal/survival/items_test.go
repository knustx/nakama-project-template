package survival

import (
	"reflect"
	"testing"
)

func TestGrant(t *testing.T) {
	t.Run("adds resources, items, and workers", func(t *testing.T) {
		b, rules := freshBase(t)
		b.Items[itemGem] = 3
		r := reward{
			Resources: map[string]int64{resourceFood: 5000, resourceMetal: 7000},
			Items:     map[string]int64{itemGem: 2, heroShardID("warlord"): 10},
			Workers:   1,
		}
		next := grant(cloneBase(b), r)
		if next.Balances[resourceFood] != b.Balances[resourceFood]+5000 || next.Balances[resourceMetal] != b.Balances[resourceMetal]+7000 {
			t.Fatalf("balances %v", next.Balances)
		}
		if next.Items[itemGem] != 5 || next.Items[heroShardID("warlord")] != 10 || next.Workers != rules.StartWorkers+1 {
			t.Fatalf("items %v workers %d", next.Items, next.Workers)
		}
	})

	t.Run("credits above the storage cap, as loot does", func(t *testing.T) {
		b, rules := freshBase(t)
		capped := storageCaps(b, rules)[resourceWood]
		b.Balances[resourceWood] = capped
		next := grant(cloneBase(b), reward{Resources: map[string]int64{resourceWood: 1000}})
		if next.Balances[resourceWood] != capped+1000 {
			t.Fatalf("wood = %d, want %d", next.Balances[resourceWood], capped+1000)
		}
	})

	t.Run("never takes anything away", func(t *testing.T) {
		b, _ := freshBase(t)
		b.Items[itemGem] = 3
		next := grant(cloneBase(b), reward{
			Resources: map[string]int64{resourceFood: -5000},
			Items:     map[string]int64{itemGem: -3},
			Workers:   -1,
		})
		if !reflect.DeepEqual(next, b) {
			t.Fatalf("a negative reward changed the base: %s", describeBase(next))
		}
	})

	t.Run("a base saved before items existed can still be granted items", func(t *testing.T) {
		b, _ := freshBase(t)
		b.Items = nil
		next := grant(b, reward{Items: map[string]int64{itemGem: 1}})
		if next.Items[itemGem] != 1 {
			t.Fatalf("items %v", next.Items)
		}
	})
}

func TestRewardEmpty(t *testing.T) {
	cases := []struct {
		r    reward
		want bool
	}{
		{reward{}, true},
		{reward{Resources: map[string]int64{resourceFood: 0}, Items: map[string]int64{itemGem: 0}}, true},
		{reward{Resources: map[string]int64{resourceFood: 1}}, false},
		{reward{Items: map[string]int64{itemGem: 1}}, false},
		{reward{Workers: 1}, false},
	}
	for _, tc := range cases {
		if got := tc.r.empty(); got != tc.want {
			t.Errorf("%+v empty = %v, want %v", tc.r, got, tc.want)
		}
	}
}

func TestRewardCloneSharesNoMaps(t *testing.T) {
	r := reward{Resources: map[string]int64{resourceFood: 1}, Items: map[string]int64{itemGem: 1}}
	c := r.clone()
	c.Resources[resourceFood] = 99
	c.Items[itemGem] = 99
	if r.Resources[resourceFood] != 1 || r.Items[itemGem] != 1 {
		t.Fatal("clone shares a map with the original")
	}
}

func TestItemTableIsConsistent(t *testing.T) {
	rules := defaultTuning()
	seen := map[string]bool{}
	for _, it := range rules.Items {
		if !wireID.MatchString(it.ID) {
			t.Errorf("item %q is not a lowercase letter, digits, and underscores ID", it.ID)
		}
		if seen[it.ID] {
			t.Errorf("item %q is listed twice", it.ID)
		}
		seen[it.ID] = true
		switch it.Kind {
		case itemPlain:
		case itemWildShard:
			if _, ok := rules.Rarities[it.Rarity]; !ok {
				t.Errorf("wildcard %q stands in for rarity %q, which does not exist", it.ID, it.Rarity)
			}
		case itemHeroShard:
			t.Errorf("item %q: hero shards are derived from the roster, not listed", it.ID)
		default:
			t.Errorf("item %q has unknown kind %q", it.ID, it.Kind)
		}
	}
	for _, h := range rules.Heroes {
		id := heroShardID(h.ID)
		if seen[id] {
			t.Errorf("item %q collides with hero %q's shards", id, h.ID)
		}
		if !wireID.MatchString(id) {
			t.Errorf("hero %q's shard item %q is not a valid ID", h.ID, id)
		}
	}
	rarities := map[string]bool{}
	for _, it := range rules.Items {
		if it.Kind == itemWildShard {
			if rarities[it.Rarity] {
				t.Errorf("rarity %q has two wildcard shards: which one a star spends would be arbitrary", it.Rarity)
			}
			rarities[it.Rarity] = true
		}
	}
}
