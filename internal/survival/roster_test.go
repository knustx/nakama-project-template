package survival

import "testing"

// The shipped placeholder roster has to be internally consistent, because recruit and
// combat rely on it: a draw that lands on a rarity with no hero is a tuning bug.
func TestDefaultRosterIsConsistent(t *testing.T) {
	rules := defaultTuning()

	t.Run("rarities", func(t *testing.T) {
		var prevPower, prevWeight int64 = 0, 1 << 62
		for _, name := range rules.RarityOrder {
			r, ok := rules.Rarities[name]
			if !ok {
				t.Fatalf("rarity %q is in the order but has no rule", name)
			}
			if r.Weight <= 0 || r.MaxLevel <= 0 || r.MaxStars <= 0 || r.DuplicateShards <= 0 || r.PowerPct <= 0 {
				t.Errorf("rarity %q has a non-positive field: %+v", name, r)
			}
			if r.PowerPct <= prevPower {
				t.Errorf("rarity %q is not stronger than the one before it", name)
			}
			if r.Weight >= prevWeight {
				t.Errorf("rarity %q is not rarer than the one before it", name)
			}
			prevPower, prevWeight = r.PowerPct, r.Weight
		}
		if len(rules.Rarities) != len(rules.RarityOrder) {
			t.Errorf("%d rules for %d ranked rarities", len(rules.Rarities), len(rules.RarityOrder))
		}
		if rarityRank(rules.PityMinRarity, rules) < 0 {
			t.Errorf("pity rarity %q is not a rarity", rules.PityMinRarity)
		}
	})

	t.Run("heroes", func(t *testing.T) {
		seen := map[string]bool{}
		perRarity := map[string]int{}
		for _, h := range rules.Heroes {
			if seen[h.ID] {
				t.Errorf("duplicate hero ID %q", h.ID)
			}
			seen[h.ID] = true
			if _, ok := rules.Classes[h.Class]; !ok {
				t.Errorf("hero %q has unknown class %q", h.ID, h.Class)
			}
			if _, ok := rules.Rarities[h.Rarity]; !ok {
				t.Errorf("hero %q has unknown rarity %q", h.ID, h.Rarity)
			}
			if h.Attack <= 0 || h.Defense <= 0 || h.Health <= 0 || h.Name == "" {
				t.Errorf("hero %q has an empty or non-positive field", h.ID)
			}
			perRarity[h.Rarity]++
		}
		for _, name := range rules.RarityOrder {
			if perRarity[name] == 0 {
				t.Errorf("no hero has rarity %q, so a draw of it would fail", name)
			}
		}
		for class := range rules.Classes {
			found := false
			for _, h := range rules.Heroes {
				found = found || h.Class == class
			}
			if !found {
				t.Errorf("no hero has class %q", class)
			}
		}
	})

	t.Run("enemies", func(t *testing.T) {
		resources := map[string]bool{}
		for _, r := range rules.Resources {
			resources[r] = true
		}
		seen := map[string]bool{}
		tiers := map[int]int{}
		maxTier := 0
		for _, e := range rules.Enemies {
			if seen[e.ID] {
				t.Errorf("duplicate enemy ID %q", e.ID)
			}
			seen[e.ID] = true
			if e.Tier < 1 || e.Attack <= 0 || e.Defense <= 0 || e.Health <= 0 || e.Name == "" || e.Type == "" {
				t.Errorf("enemy %q has an empty or non-positive field", e.ID)
			}
			for res := range e.Loot {
				if !resources[res] {
					t.Errorf("enemy %q drops unknown resource %q", e.ID, res)
				}
			}
			tiers[e.Tier]++
			maxTier = max(maxTier, e.Tier)
		}
		for tier := 1; tier <= maxTier; tier++ {
			if tiers[tier] == 0 {
				t.Errorf("tier %d has no enemy, but a higher tier exists", tier)
			}
		}
	})

	t.Run("costs name real resources", func(t *testing.T) {
		resources := map[string]bool{}
		for _, r := range rules.Resources {
			resources[r] = true
		}
		for name, costs := range map[string]map[string]int64{"recruit": rules.RecruitCost, "level": rules.LevelCost, "train": rules.TrainCost, "heal": rules.HealCost} {
			for res := range costs {
				if !resources[res] {
					t.Errorf("%s cost names unknown resource %q", name, res)
				}
			}
		}
	})
}
