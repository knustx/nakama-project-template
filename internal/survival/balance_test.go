package survival

import (
	"testing"
	"time"
)

// Balance sanity. These do not prove the game is fun: they pin down the design intent behind
// the placeholder numbers, so a retune that breaks the early game fails here instead of in
// front of players. When you retune on purpose, change the assertion with it and say why.

func hours(h int64) time.Time { return at(h * 3600) }

func TestAFreshBaseDoesNotStarve(t *testing.T) {
	b, rules := freshBase(t)
	for res, rate := range netRates(b, rules) {
		if rate <= 0 {
			t.Errorf("%s runs at %d/h from the start: a new player would starve or stall", res, rate)
		}
	}
	if got := advance(b, hours(24*7), rules); got.ShortageSecs != 0 {
		t.Errorf("an untouched base was short of %s for %d seconds in a week", rules.UpkeepResource, got.ShortageSecs)
	}
}

func TestAnIdleBaseFillsItsStorage(t *testing.T) {
	b, rules := freshBase(t)
	got := advance(b, hours(48), rules)
	caps := storageCaps(b, rules)
	for _, res := range rules.Resources {
		if got.Balances[res] != caps[res] {
			t.Errorf("%s = %d after two idle days, want the cap %d: storage should fill, not run on for ever or never arrive", res, got.Balances[res], caps[res])
		}
	}
}

// foodHoursFor is how many idle hours it takes a base to earn cost units of food.
func foodHoursFor(t *testing.T, cost int64) int64 {
	t.Helper()
	b, rules := freshBase(t)
	b.Balances[resourceFood] = 0
	for h := int64(1); h <= 24*14; h++ {
		if advance(b, hours(h), rules).Balances[resourceFood] >= cost {
			return h
		}
	}
	t.Fatalf("a base never earns %d food", cost)
	return 0
}

func TestProductionPacesTheEarlyGame(t *testing.T) {
	rules := defaultTuning()

	t.Run("an hour of idle food buys at least a unit", func(t *testing.T) {
		if h := foodHoursFor(t, rules.TrainCost[resourceFood]); h > 1 {
			t.Fatalf("one unit takes %d hours of food: training would feel stuck", h)
		}
	})

	t.Run("a second recruit is within half a day", func(t *testing.T) {
		var most int64
		for res, cost := range rules.RecruitCost {
			b := newBase(at(0), rules)
			b.Balances = map[string]int64{resourceFood: 0, resourceWood: 0}
			for h := int64(1); h <= 24*14; h++ {
				if advance(b, hours(h), rules).Balances[res] >= cost {
					most = max(most, h)
					break
				}
			}
		}
		if most == 0 || most > 12 {
			t.Fatalf("saving for a recruit from nothing takes %d hours", most)
		}
	})

	t.Run("the first building is affordable at once", func(t *testing.T) {
		b := newBase(at(0), rules)
		for name, rule := range rules.Buildings {
			cheapest := true
			for res, c := range rule.Cost {
				if b.Balances[res] < c {
					cheapest = false
				}
			}
			if name == producerFood && !cheapest {
				t.Fatalf("a new player cannot afford a %s", name)
			}
		}
	})
}

// A fight a party of this size cannot lose or cannot win, whatever the roll.
func alwaysWins(units int64, e enemyDef, rules tuning) bool {
	for seed := int64(0); seed < 300; seed++ {
		if !resolveCombat(party{Units: units}, e, seed, rules).Victory {
			return false
		}
	}
	return true
}

func neverWins(units int64, e enemyDef, rules tuning) bool {
	for seed := int64(0); seed < 300; seed++ {
		if resolveCombat(party{Units: units}, e, seed, rules).Victory {
			return false
		}
	}
	return true
}

func TestGuardianTiersAreAProgression(t *testing.T) {
	rules := defaultTuning()
	b := newBase(at(0), rules)
	idleFoodPerHour := netRates(b, rules)[resourceFood]
	perUnit := rules.TrainCost[resourceFood]
	// The units a player could have after saving all their idle food for some days.
	forceAfter := func(days int64) int64 {
		return rules.StartUnits + (b.Balances[resourceFood]+days*24*idleFoodPerHour/1000*1000)/perUnit
	}
	day0, day3 := rules.StartUnits, forceAfter(3)

	for _, e := range rules.Enemies {
		switch e.Tier {
		case 1:
			if !alwaysWins(day0, e, rules) {
				t.Errorf("the starting force can lose to a tier 1 %s: the first guardians should be a safe first win", e.ID)
			}
		default:
			if !neverWins(day0, e, rules) {
				t.Errorf("the starting force can beat a tier %d %s: it must take growth to get there", e.Tier, e.ID)
			}
			if !alwaysWins(day3, e, rules) {
				t.Errorf("even %d units (three days of saving) cannot reliably beat a tier %d %s: it would be out of reach", day3, e.Tier, e.ID)
			}
		}
	}
}

func TestNewPlayersAreShieldedLongEnoughToDefendThemselves(t *testing.T) {
	rules := defaultTuning()
	// A typical early attack is ten units. A new player has the starting units and must train
	// the rest from idle food. With a safety factor of two, the shield has to outlast that.
	const earlyAttack = 10
	missing := earlyAttack - rules.StartUnits
	hoursToTrain := foodHoursFor(t, missing*rules.TrainCost[resourceFood])
	need := 2 * (hoursToTrain*3600 + missing*rules.TrainSecondsPerUnit)
	if rules.StartProtectionSeconds < need {
		t.Fatalf("a new base is shielded for %dh but needs about %dh to field %d units", rules.StartProtectionSeconds/3600, need/3600, earlyAttack)
	}
}

func TestHealingIsWorthDoing(t *testing.T) {
	rules := defaultTuning()
	for res, heal := range rules.HealCost {
		if train := rules.TrainCost[res]; heal >= train {
			t.Errorf("healing a unit costs %d %s and training one %d: nobody would heal", heal, res, train)
		}
	}
	if rules.HealSecondsPerUnit > rules.TrainSecondsPerUnit {
		t.Error("healing a unit takes longer than training a new one")
	}
	if rules.WoundedPct <= 50 {
		t.Errorf("only %d%% of casualties are wounded: most losses would be permanent", rules.WoundedPct)
	}
}

func TestARaidCannotBankruptItsVictim(t *testing.T) {
	rules := defaultTuning()
	if rules.LootPct > 25 {
		t.Errorf("a raid takes %d%% of what is above the vault: a few of them would ruin a player", rules.LootPct)
	}
	if rules.HitProtectionSeconds <= 0 {
		t.Error("a raided base is not shielded, so it can be raided again at once")
	}
	for _, res := range rules.Resources {
		if rules.VaultProtected[res] <= 0 {
			t.Errorf("nothing of %s is protected from raids", res)
		}
		if rules.VaultProtected[res] > rules.BaseCap {
			t.Errorf("the %s vault (%d) is bigger than storage (%d)", res, rules.VaultProtected[res], rules.BaseCap)
		}
	}
}

func TestRarityIsWorthWanting(t *testing.T) {
	rules := defaultTuning()
	// A hero of each rarity at level 1 brings more power than the one before.
	var prev int64
	for _, rarity := range rules.RarityOrder {
		best := int64(0)
		for _, h := range rules.Heroes {
			if h.Rarity == rarity {
				best = max(best, partyPower(party{HasHero: true, Hero: h, HeroState: heroState{Level: 1}}, rules))
			}
		}
		if best <= prev {
			t.Errorf("the best %s hero (%d) is no stronger than the best of the rarity below (%d)", rarity, best, prev)
		}
		prev = best
	}
	// And levels and stars are worth buying: a maxed common hero must not outclass an unlevelled legendary
	// by so much that rarity stops mattering, nor fall so short that growth is pointless.
	maxed := func(h heroDef) int64 {
		r := rules.Rarities[h.Rarity]
		return partyPower(party{HasHero: true, Hero: h, HeroState: heroState{Level: r.MaxLevel, Stars: r.MaxStars}}, rules)
	}
	fresh := func(h heroDef) int64 {
		return partyPower(party{HasHero: true, Hero: h, HeroState: heroState{Level: 1}}, rules)
	}
	common, legendary := rules.Heroes[0], rules.Heroes[len(rules.Heroes)-1]
	if maxed(common) <= fresh(common) {
		t.Error("levelling a hero adds nothing")
	}
	if maxed(common) >= maxed(legendary) {
		t.Errorf("a maxed common hero (%d) is as strong as a maxed legendary (%d): rarity would not matter", maxed(common), maxed(legendary))
	}
}
