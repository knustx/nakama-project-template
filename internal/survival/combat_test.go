package survival

import (
	"testing"
)

func TestGuardianFor(t *testing.T) {
	rules := defaultTuning()
	min, step := rules.GuardianMinDistance, rules.GuardianTierStep

	t.Run("no guardian near the base", func(t *testing.T) {
		for _, c := range [][2]int{{0, 0}, {1, 1}, {min - 1, 0}, {0, min - 1}} {
			if e, ok := guardianFor(c[0], c[1], rules); ok {
				t.Errorf("(%d,%d) has guardian %q, want none", c[0], c[1], e.ID)
			}
		}
	})

	t.Run("the tier rises with distance and is capped", func(t *testing.T) {
		for _, tc := range []struct {
			dist, tier int
		}{{min, 1}, {min + step - 1, 1}, {min + step, 2}, {min + 2*step, 3}, {min + 20*step, 3}} {
			e, ok := guardianFor(tc.dist, 0, rules)
			if !ok || e.Tier != tc.tier {
				t.Errorf("distance %d: got %+v ok=%v, want tier %d", tc.dist, e, ok, tc.tier)
			}
		}
	})

	t.Run("it is a fixed function of position", func(t *testing.T) {
		a, _ := guardianFor(3, 5, rules)
		b, _ := guardianFor(3, 5, rules)
		if a.ID != b.ID {
			t.Fatal("the same tile must always have the same guardian")
		}
	})

	t.Run("every enemy of a tier guards some tile", func(t *testing.T) {
		seen := map[string]bool{}
		for x := 0; x < rules.MapSize; x++ {
			for y := 0; y < rules.MapSize; y++ {
				if e, ok := guardianFor(x, y, rules); ok {
					seen[e.ID] = true
				}
			}
		}
		for _, e := range rules.Enemies {
			if !seen[e.ID] {
				t.Errorf("enemy %q guards no tile on a %dx%d map", e.ID, rules.MapSize, rules.MapSize)
			}
		}
	})

	t.Run("a missing tier falls back to the nearest lower one", func(t *testing.T) {
		r := rules
		r.Enemies = nil
		for _, e := range rules.Enemies {
			if e.Tier != 2 {
				r.Enemies = append(r.Enemies, e)
			}
		}
		e, ok := guardianFor(min+step, 0, r)
		if !ok || e.Tier != 1 {
			t.Fatalf("got %+v ok=%v, want a tier 1 enemy", e, ok)
		}
	})

	t.Run("no enemies means no guardians", func(t *testing.T) {
		r := rules
		r.Enemies = nil
		if _, ok := guardianFor(9, 9, r); ok {
			t.Fatal("an empty roster guards nothing")
		}
	})
}

func heroParty(t *testing.T, id string, level, stars int, units int64) party {
	t.Helper()
	rules := defaultTuning()
	def, ok := heroDefByID(id, rules)
	if !ok {
		t.Fatalf("no hero %q", id)
	}
	return party{Units: units, HasHero: true, Hero: def, HeroState: heroState{Level: level, Stars: stars, Status: heroIdle}}
}

func TestPartyPower(t *testing.T) {
	rules := defaultTuning()
	unit := power(rules.UnitAttack, rules.UnitDefense, rules.UnitHealth)

	if got := partyPower(party{Units: 5}, rules); got != 5*unit {
		t.Fatalf("5 units = %d, want %d", got, 5*unit)
	}
	if got := partyPower(party{}, rules); got != 0 {
		t.Fatalf("an empty party = %d", got)
	}

	base := partyPower(party{Units: 5}, rules)
	guard := heroParty(t, "guard", 1, 0, 5) // a common vanguard
	withHero := partyPower(guard, rules)
	if withHero <= base {
		t.Fatal("a hero must add power")
	}

	t.Run("level and stars add power", func(t *testing.T) {
		lv := partyPower(heroParty(t, "guard", 10, 0, 5), rules)
		st := partyPower(heroParty(t, "guard", 1, 3, 5), rules)
		if lv <= withHero || st <= withHero {
			t.Fatalf("level 10 = %d, 3 stars = %d, plain = %d", lv, st, withHero)
		}
	})

	t.Run("a rarer hero of equal stats is stronger", func(t *testing.T) {
		rare, common := heroParty(t, "guard", 1, 0, 0), heroParty(t, "guard", 1, 0, 0)
		rare.Hero.Rarity = rarityLegendary
		if partyPower(rare, rules) <= partyPower(common, rules) {
			t.Fatal("the rarity multiplier must raise power")
		}
	})

	t.Run("the vanguard class adds its bonus to the whole party", func(t *testing.T) {
		v, r := heroParty(t, "guard", 1, 0, 5), heroParty(t, "guard", 1, 0, 5)
		r.Hero.Class = classRanger // same stats, no combat bonus
		want := partyPower(r, rules)
		want += want * rules.Classes[classVanguard].PowerBonusPct / 100
		if got := partyPower(v, rules); got != want {
			t.Fatalf("vanguard power = %d, want %d", got, want)
		}
	})
}

func TestHeroStat(t *testing.T) {
	rules := defaultTuning()
	common, rare := rules.Rarities[rarityCommon], rules.Rarities[rarityRare]
	tests := []struct {
		name string
		base int64
		st   heroState
		r    rarityRule
		want int64
	}{
		{"level 1, no stars, common: the base stat", 100, heroState{Level: 1}, common, 100},
		{"each level adds the growth percent", 100, heroState{Level: 11}, common, 100 * (100 + 10*rules.LevelGrowthPct) / 100},
		{"each star adds the star percent", 100, heroState{Level: 1, Stars: 2}, common, 100 * (100 + 2*rules.StarBonusPct) / 100},
		{"rarity multiplies the base first", 100, heroState{Level: 1}, rare, 100 * rare.PowerPct / 100},
		{"level 0 is treated as level 1", 100, heroState{Level: 0}, common, 100},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := heroStat(tc.base, tc.st, tc.r, rules); got != tc.want {
				t.Fatalf("heroStat = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestResolveCombat(t *testing.T) {
	rules := defaultTuning()
	wolf := rules.Enemies[0]
	giant := rules.Enemies[4]

	t.Run("the same seed gives the same fight", func(t *testing.T) {
		p := party{Units: 8}
		for seed := int64(0); seed < 50; seed++ {
			first := resolveCombat(p, wolf, seed, rules)
			second := resolveCombat(p, wolf, seed, rules)
			if first != second {
				t.Fatalf("seed %d gave two different results: %+v and %+v", seed, first, second)
			}
		}
	})

	t.Run("the roll stays within the spread and varies with the seed", func(t *testing.T) {
		seen := map[int64]bool{}
		for seed := int64(0); seed < 500; seed++ {
			res := resolveCombat(party{Units: 8}, wolf, seed, rules)
			if res.RollPct < -rules.RollSpreadPct || res.RollPct > rules.RollSpreadPct {
				t.Fatalf("roll %d outside +-%d", res.RollPct, rules.RollSpreadPct)
			}
			seen[res.RollPct] = true
		}
		if len(seen) < int(rules.RollSpreadPct) {
			t.Fatalf("only %d distinct rolls in 500 seeds: the seed is not driving the roll", len(seen))
		}
	})

	t.Run("a much stronger party always wins and loses little", func(t *testing.T) {
		for seed := int64(0); seed < 200; seed++ {
			res := resolveCombat(party{Units: 20}, wolf, seed, rules)
			if !res.Victory || res.HeroWounded {
				t.Fatalf("seed %d: %+v", seed, res)
			}
			if lost := res.UnitsDead + res.UnitsWounded; lost > 20*50/100 {
				t.Fatalf("seed %d: lost %d of 20 in a rout", seed, lost)
			}
		}
	})

	t.Run("a much weaker party always loses and loses at least half", func(t *testing.T) {
		for seed := int64(0); seed < 200; seed++ {
			res := resolveCombat(party{Units: 10}, giant, seed, rules)
			if res.Victory {
				t.Fatalf("seed %d won against a giant: %+v", seed, res)
			}
			if lost := res.UnitsDead + res.UnitsWounded; lost < 10*50/100-1 || lost > 10 {
				t.Fatalf("seed %d: lost %d of 10 in a defeat", seed, lost)
			}
		}
	})

	t.Run("casualties never exceed the party and split by the wounded share", func(t *testing.T) {
		for units := int64(1); units <= 40; units++ {
			for seed := int64(0); seed < 30; seed++ {
				for _, e := range rules.Enemies {
					res := resolveCombat(party{Units: units}, e, seed, rules)
					lost := res.UnitsDead + res.UnitsWounded
					if res.UnitsDead < 0 || res.UnitsWounded < 0 || lost > units {
						t.Fatalf("%d units vs %s seed %d: %+v", units, e.ID, seed, res)
					}
					if res.UnitsWounded != lost*rules.WoundedPct/100 {
						t.Fatalf("wounded %d of %d casualties, want %d%%", res.UnitsWounded, lost, rules.WoundedPct)
					}
				}
			}
		}
	})

	t.Run("exactly as strong wins, one point weaker loses", func(t *testing.T) {
		r := rules
		r.RollSpreadPct = 0 // no swing, so the comparison is exact
		p := party{Units: 7}
		pp := partyPower(p, r)
		equal := enemyDef{ID: "equal", Attack: 0, Defense: 0, Health: pp}
		tougher := enemyDef{ID: "tougher", Attack: 0, Defense: 0, Health: pp + 1}
		if !resolveCombat(p, equal, 1, r).Victory {
			t.Fatal("equal power must win")
		}
		if resolveCombat(p, tougher, 1, r).Victory {
			t.Fatal("one point short must lose")
		}
	})

	t.Run("only a defeated hero is wounded", func(t *testing.T) {
		win := resolveCombat(heroParty(t, "warlord", 20, 3, 20), wolf, 1, rules)
		lose := resolveCombat(heroParty(t, "trapper", 1, 0, 1), giant, 1, rules)
		if win.HeroWounded || !lose.HeroWounded || lose.Victory {
			t.Fatalf("win %+v, lose %+v", win, lose)
		}
		if res := resolveCombat(party{Units: 1}, giant, 1, rules); res.HeroWounded {
			t.Fatal("a party with no hero has no hero to wound")
		}
	})

	t.Run("a medic hero cuts casualties, other classes do not", func(t *testing.T) {
		medic, ranger := heroParty(t, "orderly", 1, 0, 30), heroParty(t, "orderly", 1, 0, 30)
		ranger.Hero.Class = classRanger // identical stats, no medic perk
		strictlyFewer := false
		for seed := int64(0); seed < 200; seed++ {
			m, r := resolveCombat(medic, giant, seed, rules), resolveCombat(ranger, giant, seed, rules)
			mLost, rLost := m.UnitsDead+m.UnitsWounded, r.UnitsDead+r.UnitsWounded
			if mLost > rLost {
				t.Fatalf("seed %d: medic lost %d, other class %d", seed, mLost, rLost)
			}
			strictlyFewer = strictlyFewer || mLost < rLost
		}
		if !strictlyFewer {
			t.Fatal("the medic perk never reduced casualties")
		}
	})
}
