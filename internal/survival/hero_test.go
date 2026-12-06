package survival

import (
	"errors"
	"reflect"
	"testing"
)

// richBase is a base that can afford a lot of recruiting and levelling.
func richBase(t *testing.T) (base, tuning) {
	t.Helper()
	b, rules := freshBase(t)
	for _, res := range rules.Resources {
		b.Balances[res] = 100_000_000
	}
	return b, rules
}

func TestRecruit(t *testing.T) {
	t.Run("charges the cost and adds a new idle hero at level 1", func(t *testing.T) {
		b, rules := richBase(t)
		next, out, err := recruit(b, recruitRequest{RequestID: "r1"}, at(0), rules, 7)
		if err != nil {
			t.Fatal(err)
		}
		for res, c := range rules.RecruitCost {
			if next.Balances[res] != b.Balances[res]-c {
				t.Fatalf("%s = %d, want %d", res, next.Balances[res], b.Balances[res]-c)
			}
		}
		st, owned := next.Heroes[out.HeroID]
		if !owned || !out.New || st.Level != 1 || st.Stars != 0 || st.Status != heroIdle || out.Shards != 0 || next.Items[heroShardID(out.HeroID)] != 0 {
			t.Fatalf("outcome %+v, hero %+v owned=%v", out, st, owned)
		}
		def, _ := heroDefByID(out.HeroID, rules)
		if def.Rarity != out.Rarity {
			t.Fatalf("outcome says %q but the hero is %q", out.Rarity, def.Rarity)
		}
		if len(b.Heroes) != 0 {
			t.Fatal("recruit modified the base it was given")
		}
	})

	t.Run("the same base and seed give the same result", func(t *testing.T) {
		b, rules := richBase(t)
		for seed := int64(0); seed < 100; seed++ {
			a, outA, _ := recruit(b, recruitRequest{}, at(0), rules, seed)
			c, outC, _ := recruit(b, recruitRequest{}, at(0), rules, seed)
			if outA != outC || !reflect.DeepEqual(a, c) {
				t.Fatalf("seed %d is not repeatable", seed)
			}
		}
	})

	t.Run("a duplicate gives shards instead of a second hero", func(t *testing.T) {
		b, rules := richBase(t)
		_, first, _ := recruit(b, recruitRequest{}, at(0), rules, 5)
		b.Heroes[first.HeroID] = heroState{Level: 3, Stars: 1, Status: heroIdle}
		b.Items[heroShardID(first.HeroID)] = 4
		// Find a seed that draws the same hero again.
		for seed := int64(0); seed < 10_000; seed++ {
			next, out, err := recruit(b, recruitRequest{}, at(0), rules, seed)
			if err != nil || out.HeroID != first.HeroID {
				continue
			}
			def, _ := heroDefByID(out.HeroID, rules)
			wantShards := 4 + rules.Rarities[def.Rarity].DuplicateShards
			st := next.Heroes[out.HeroID]
			if out.New || next.Items[heroShardID(out.HeroID)] != wantShards || out.Shards != wantShards || st.Level != 3 || st.Stars != 1 || len(next.Heroes) != 1 {
				t.Fatalf("duplicate: outcome %+v, hero %+v", out, st)
			}
			if b.Items[heroShardID(first.HeroID)] != 4 {
				t.Fatal("recruit modified the base it was given")
			}
			return
		}
		t.Fatal("no seed drew the same hero twice")
	})

	t.Run("cannot afford: one short of either resource", func(t *testing.T) {
		rules := defaultTuning()
		for res, c := range rules.RecruitCost {
			b, _ := richBase(t)
			b.Balances[res] = c - 1
			before := cloneBase(b)
			next, _, err := recruit(b, recruitRequest{}, at(0), rules, 1)
			if !errors.Is(err, errCannotAfford) || !reflect.DeepEqual(next, before) {
				t.Fatalf("one short of %s: err = %v", res, err)
			}
		}
	})

	t.Run("exactly affordable succeeds", func(t *testing.T) {
		b, rules := freshBase(t)
		for res, c := range rules.RecruitCost {
			b.Balances[res] = c
		}
		next, _, err := recruit(b, recruitRequest{}, at(0), rules, 1)
		if err != nil {
			t.Fatal(err)
		}
		for res := range rules.RecruitCost {
			if next.Balances[res] != 0 {
				t.Fatalf("%s = %d, want 0", res, next.Balances[res])
			}
		}
	})
}

func TestRecruitDrawFollowsTheRarityWeights(t *testing.T) {
	b, rules := freshBase(t)
	rules.RecruitCost = nil
	rules.PityThreshold = 1 << 30 // pity off, so this measures the plain draw

	const draws = 20_000
	counts := map[string]int{}
	var total int64
	for _, name := range rules.RarityOrder {
		total += rules.Rarities[name].Weight
	}
	for seed := int64(1); seed <= draws; seed++ {
		_, out, err := recruit(b, recruitRequest{}, at(0), rules, seed)
		if err != nil {
			t.Fatal(err)
		}
		counts[out.Rarity]++
	}
	for _, name := range rules.RarityOrder {
		want := float64(draws) * float64(rules.Rarities[name].Weight) / float64(total)
		got := float64(counts[name])
		// Five standard deviations of a binomial: loose enough never to flake on a fixed
		// seed range, tight enough to catch a wrong weight.
		sd := (want * (1 - want/draws))
		tol := 5 * sqrt(sd)
		if got < want-tol || got > want+tol {
			t.Errorf("%s: %d draws of %d, expected about %.0f (+-%.0f)", name, counts[name], draws, want, tol)
		}
	}
}

// sqrt keeps the test free of a math import for one call.
func sqrt(x float64) float64 {
	z := x
	if z == 0 {
		return 0
	}
	for i := 0; i < 40; i++ {
		z = (z + x/z) / 2
	}
	return z
}

func TestRecruitPity(t *testing.T) {
	rules := defaultTuning()
	minRank := rarityRank(rules.PityMinRarity, rules)

	t.Run("the recruit that reaches the threshold is at least the pity rarity", func(t *testing.T) {
		for seed := int64(0); seed < 500; seed++ {
			b, _ := richBase(t)
			b.RecruitPity = rules.PityThreshold - 1
			next, out, err := recruit(b, recruitRequest{}, at(0), rules, seed)
			if err != nil {
				t.Fatal(err)
			}
			if rarityRank(out.Rarity, rules) < minRank {
				t.Fatalf("seed %d: a pity recruit drew %q", seed, out.Rarity)
			}
			if next.RecruitPity != 0 || out.Pity != 0 {
				t.Fatalf("pity after a hit = %d, want 0", next.RecruitPity)
			}
		}
	})

	t.Run("one before the threshold it is not guaranteed", func(t *testing.T) {
		sawLow := false
		for seed := int64(0); seed < 500 && !sawLow; seed++ {
			b, _ := richBase(t)
			b.RecruitPity = rules.PityThreshold - 2
			_, out, _ := recruit(b, recruitRequest{}, at(0), rules, seed)
			sawLow = rarityRank(out.Rarity, rules) < minRank
		}
		if !sawLow {
			t.Fatal("never drew below the pity rarity: the guarantee is firing too early")
		}
	})

	t.Run("a miss counts up and a hit resets", func(t *testing.T) {
		b, _ := richBase(t)
		miss, hit := false, false
		for seed := int64(0); seed < 2000 && (!miss || !hit); seed++ {
			b.RecruitPity = 3
			next, out, _ := recruit(b, recruitRequest{}, at(0), rules, seed)
			if rarityRank(out.Rarity, rules) < minRank {
				miss = miss || next.RecruitPity == 4
				if next.RecruitPity != 4 {
					t.Fatalf("miss left pity at %d, want 4", next.RecruitPity)
				}
			} else {
				hit = hit || next.RecruitPity == 0
				if next.RecruitPity != 0 {
					t.Fatalf("hit left pity at %d, want 0", next.RecruitPity)
				}
			}
		}
		if !miss || !hit {
			t.Fatalf("did not observe both a miss and a hit (miss=%v hit=%v)", miss, hit)
		}
	})

	t.Run("a roster with no hero of the drawn rarity fails loudly", func(t *testing.T) {
		b, r := richBase(t)
		r.Heroes = nil
		before := cloneBase(b)
		next, _, err := recruit(b, recruitRequest{}, at(0), r, 1)
		if !errors.Is(err, errNoHeroesForDraw) || !reflect.DeepEqual(next, before) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestLevelHero(t *testing.T) {
	b, rules := richBase(t)
	b.Heroes = map[string]heroState{"guard": {Level: 3, Status: heroIdle}}

	t.Run("costs the per-level price times the current level", func(t *testing.T) {
		next, out, err := levelHero(b, levelHeroRequest{HeroID: "guard"}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		for res, perLevel := range rules.LevelCost {
			if out.Cost[res] != perLevel*3 || next.Balances[res] != b.Balances[res]-perLevel*3 {
				t.Fatalf("%s: cost %d, balance %d", res, out.Cost[res], next.Balances[res])
			}
		}
		if next.Heroes["guard"].Level != 4 || out.Level != 4 || b.Heroes["guard"].Level != 3 {
			t.Fatalf("level = %d (input %d)", next.Heroes["guard"].Level, b.Heroes["guard"].Level)
		}
	})

	rejections := []struct {
		name  string
		setup func(*base)
		id    string
		want  error
	}{
		{"a hero you do not own", func(*base) {}, "warlord", errHeroNotOwned},
		{"a hero that is not in the roster", func(*base) {}, "nobody", errHeroNotOwned},
		{"at the rarity's maximum level", func(b *base) { b.Heroes["guard"] = heroState{Level: rules.Rarities[rarityCommon].MaxLevel} }, "guard", errHeroMaxLevel},
		{"one short of the cost", func(b *base) {
			for res, perLevel := range rules.LevelCost {
				b.Balances[res] = perLevel*3 - 1
			}
		}, "guard", errCannotAfford},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			bb := cloneBase(b)
			tc.setup(&bb)
			before := cloneBase(bb)
			next, _, err := levelHero(bb, levelHeroRequest{HeroID: tc.id}, at(0), rules)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(next, before) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("one below the maximum level is allowed", func(t *testing.T) {
		bb := cloneBase(b)
		bb.Heroes["guard"] = heroState{Level: rules.Rarities[rarityCommon].MaxLevel - 1}
		if _, _, err := levelHero(bb, levelHeroRequest{HeroID: "guard"}, at(0), rules); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStarHero(t *testing.T) {
	b, rules := richBase(t)
	need := func(stars int) int64 { return rules.StarShardBase * int64(stars+1) }
	shard := heroShardID("guard")
	wild, ok := wildShardFor(rarityCommon, rules)
	if !ok {
		t.Fatal("the default tuning has no common wildcard shard")
	}
	b.Heroes = map[string]heroState{"guard": {Level: 1, Stars: 1, Status: heroIdle}}
	b.Items[shard] = need(1) + 3

	t.Run("spends the next star's shards", func(t *testing.T) {
		next, out, err := starHero(b, starHeroRequest{HeroID: "guard"}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if st := next.Heroes["guard"]; st.Stars != 2 || next.Items[shard] != 3 || out.Stars != 2 || out.Shards != 3 || out.WildSpent != 0 {
			t.Fatalf("hero %+v outcome %+v", st, out)
		}
		if b.Heroes["guard"].Stars != 1 || b.Items[shard] != need(1)+3 {
			t.Fatal("starHero modified the base it was given")
		}
	})

	t.Run("exactly the shards needed succeeds, one fewer does not", func(t *testing.T) {
		exact := cloneBase(b)
		exact.Items[shard] = need(1)
		if _, _, err := starHero(exact, starHeroRequest{HeroID: "guard"}, at(0), rules); err != nil {
			t.Fatalf("exact: %v", err)
		}
		short := cloneBase(b)
		short.Items[shard] = need(1) - 1
		before := cloneBase(short)
		next, _, err := starHero(short, starHeroRequest{HeroID: "guard"}, at(0), rules)
		if !errors.Is(err, errNotEnoughShards) || !reflect.DeepEqual(next, before) {
			t.Fatalf("short: err = %v", err)
		}
	})

	t.Run("wildcards cover the shortfall only when asked", func(t *testing.T) {
		bb := cloneBase(b)
		bb.Items[shard] = need(1) - 4
		bb.Items[wild] = 10

		before := cloneBase(bb)
		if next, _, err := starHero(bb, starHeroRequest{HeroID: "guard"}, at(0), rules); !errors.Is(err, errNotEnoughShards) || !reflect.DeepEqual(next, before) {
			t.Fatalf("without use_wild: err = %v", err)
		}

		next, out, err := starHero(bb, starHeroRequest{HeroID: "guard", UseWild: true}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Items[shard] != 0 || next.Items[wild] != 6 || out.WildSpent != 4 || out.Shards != 0 || next.Heroes["guard"].Stars != 2 {
			t.Fatalf("items %v outcome %+v", next.Items, out)
		}
	})

	t.Run("own shards are spent before wildcards", func(t *testing.T) {
		bb := cloneBase(b)
		bb.Items[wild] = 100
		next, out, err := starHero(bb, starHeroRequest{HeroID: "guard", UseWild: true}, at(0), rules)
		if err != nil || out.WildSpent != 0 || next.Items[wild] != 100 || next.Items[shard] != 3 {
			t.Fatalf("err %v items %v outcome %+v", err, next.Items, out)
		}
	})

	t.Run("wildcards of another rarity do not count", func(t *testing.T) {
		bb := cloneBase(b)
		bb.Items[shard] = 0
		otherWild, _ := wildShardFor(rarityLegendary, rules)
		bb.Items[otherWild] = 1 << 20
		before := cloneBase(bb)
		if next, _, err := starHero(bb, starHeroRequest{HeroID: "guard", UseWild: true}, at(0), rules); !errors.Is(err, errNotEnoughShards) || !reflect.DeepEqual(next, before) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("rejects an unowned hero and a hero at its maximum stars", func(t *testing.T) {
		if _, _, err := starHero(b, starHeroRequest{HeroID: "warlord"}, at(0), rules); !errors.Is(err, errHeroNotOwned) {
			t.Fatalf("unowned: %v", err)
		}
		maxed := cloneBase(b)
		maxed.Heroes["guard"] = heroState{Level: 1, Stars: rules.Rarities[rarityCommon].MaxStars}
		maxed.Items[shard] = 1 << 20
		if _, _, err := starHero(maxed, starHeroRequest{HeroID: "guard"}, at(0), rules); !errors.Is(err, errHeroMaxStars) {
			t.Fatalf("maxed: %v", err)
		}
	})
}

func TestUnlockHero(t *testing.T) {
	b, rules := freshBase(t)
	need := rules.Rarities[rarityLegendary].UnlockShards
	shard := heroShardID("warlord")

	t.Run("enough shards bring an unowned hero in at level 1", func(t *testing.T) {
		bb := cloneBase(b)
		bb.Items[shard] = need + 2
		next, out, err := unlockHero(bb, unlockHeroRequest{HeroID: "warlord"}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		st, owned := next.Heroes["warlord"]
		if !owned || st.Level != 1 || st.Stars != 0 || st.Status != heroIdle || next.Items[shard] != 2 || out.Shards != 2 {
			t.Fatalf("hero %+v items %v outcome %+v", st, next.Items, out)
		}
		if _, touched := bb.Heroes["warlord"]; touched || bb.Items[shard] != need+2 {
			t.Fatal("unlockHero modified the base it was given")
		}
	})

	t.Run("one shard short is refused, exactly enough is not", func(t *testing.T) {
		short := cloneBase(b)
		short.Items[shard] = need - 1
		before := cloneBase(short)
		if next, _, err := unlockHero(short, unlockHeroRequest{HeroID: "warlord"}, at(0), rules); !errors.Is(err, errNotEnoughShards) || !reflect.DeepEqual(next, before) {
			t.Fatalf("short: err = %v", err)
		}
		exact := cloneBase(b)
		exact.Items[shard] = need
		if _, _, err := unlockHero(exact, unlockHeroRequest{HeroID: "warlord"}, at(0), rules); err != nil {
			t.Fatalf("exact: %v", err)
		}
	})

	t.Run("wildcards never unlock a hero", func(t *testing.T) {
		bb := cloneBase(b)
		wild, _ := wildShardFor(rarityLegendary, rules)
		bb.Items[wild] = 1 << 20
		if _, _, err := unlockHero(bb, unlockHeroRequest{HeroID: "warlord"}, at(0), rules); !errors.Is(err, errNotEnoughShards) {
			t.Fatalf("err = %v", err)
		}
	})

	rejections := []struct {
		name  string
		setup func(*base, *tuning)
		id    string
		want  error
	}{
		{"a hero not in the roster", func(*base, *tuning) {}, "nobody", errNoSuchHero},
		{"a hero already owned", func(b *base, _ *tuning) { b.Heroes["warlord"] = heroState{Level: 1, Status: heroIdle} }, "warlord", errHeroOwned},
		{"a rarity with no unlock price", func(_ *base, r *tuning) {
			rr := r.Rarities[rarityLegendary]
			rr.UnlockShards = 0
			r.Rarities = map[string]rarityRule{rarityLegendary: rr}
		}, "warlord", errNotUnlockable},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			bb, r := cloneBase(b), defaultTuning()
			bb.Items[shard] = 1 << 20
			tc.setup(&bb, &r)
			before := cloneBase(bb)
			next, _, err := unlockHero(bb, unlockHeroRequest{HeroID: tc.id}, at(0), r)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(next, before) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestHeroRecovery(t *testing.T) {
	rules := defaultTuning()
	b, _ := freshBase(t)
	b.Heroes = map[string]heroState{
		"hurt":  {Level: 1, Status: heroWounded, WoundedUntilUnix: t0 + 100},
		"idle":  {Level: 1, Status: heroIdle},
		"away":  {Level: 1, Status: heroAway},
		"later": {Level: 1, Status: heroWounded, WoundedUntilUnix: t0 + 5000},
	}

	if got := advance(b, at(99), rules).Heroes["hurt"]; got.Status != heroWounded {
		t.Fatalf("one second before recovery: %+v", got)
	}
	got := advance(b, at(100), rules)
	if h := got.Heroes["hurt"]; h.Status != heroIdle || h.WoundedUntilUnix != 0 {
		t.Fatalf("at the recovery time: %+v", h)
	}
	if got.Heroes["idle"].Status != heroIdle || got.Heroes["away"].Status != heroAway || got.Heroes["later"].Status != heroWounded {
		t.Fatalf("other heroes must be untouched: %+v", got.Heroes)
	}
	if b.Heroes["hurt"].Status != heroWounded {
		t.Fatal("advance modified the base it was given")
	}

	// Advancing in pieces gives the same result as advancing once.
	once := advance(b, at(9000), rules)
	for _, cut := range []int64{50, 100, 101, 4999, 5000} {
		if twice := advance(advance(b, at(cut), rules), at(9000), rules); !reflect.DeepEqual(once, twice) {
			t.Fatalf("via t+%d differs", cut)
		}
	}
}
