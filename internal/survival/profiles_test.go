package survival

import (
	"errors"
	"reflect"
	"testing"
)

// withProfile runs f with a profile selected, and puts the shipped one back after.
func withProfile(t *testing.T, name string, f func()) {
	t.Helper()
	oldProfile, oldHistory := activeProfile, tuningHistory[currentRevision]
	defer func() { activeProfile, tuningHistory[currentRevision] = oldProfile, oldHistory }()
	if err := UseProfile(name); err != nil {
		t.Fatal(err)
	}
	f()
}

func TestUseProfile(t *testing.T) {
	t.Run("the default profile is the shipped numbers", func(t *testing.T) {
		withProfile(t, "", func() {
			if !reflect.DeepEqual(defaultTuning(), baseTuning()) {
				t.Fatal("the empty profile must be the shipped tuning")
			}
		})
		withProfile(t, "default", func() {
			if !reflect.DeepEqual(defaultTuning(), baseTuning()) {
				t.Fatal(`"default" must be the shipped tuning`)
			}
		})
	})

	t.Run("smoke changes what the profile says and the revision follows it", func(t *testing.T) {
		withProfile(t, ProfileSmoke, func() {
			got := defaultTuning()
			if got.StartProtectionSeconds != 0 || got.RallyWindowSeconds >= baseTuning().RallyWindowSeconds {
				t.Fatalf("not the smoke tuning: %+v", got.RallyWindowSeconds)
			}
			if r, ok := rulesAt(currentRevision); !ok || r.StartProtectionSeconds != 0 {
				t.Fatal("work in flight must resolve under the profile too: rulesAt must follow it")
			}
		})
		if defaultTuning().StartProtectionSeconds == 0 {
			t.Fatal("selecting a profile in one test leaked into the next")
		}
	})

	t.Run("an unknown profile is an error, not a silent fallback", func(t *testing.T) {
		old := activeProfile
		defer func() { activeProfile = old }()
		if err := UseProfile("typo"); err == nil {
			t.Fatal("a mistyped profile name must fail startup, not quietly run the real numbers")
		}
		if !reflect.DeepEqual(activeProfile(), old()) {
			t.Fatal("a failed selection must change nothing")
		}
	})
}

func TestEveryProfileIsInternallyConsistent(t *testing.T) {
	for _, name := range []string{"default", ProfileSmoke} {
		t.Run(name, func(t *testing.T) {
			withProfile(t, name, func() {
				TestDefaultRosterIsConsistent(t)
				TestDefaultAllianceTuning(t)
				TestTuningNamesOnlyListedResources(t)
				TestItemTableIsConsistent(t)
				TestMissionTableIsConsistent(t)
			})
		})
	}
}

// The smoke profile exists to make every feature reachable in a minute. If a retune breaks that,
// a verification run would fail for a reason that has nothing to do with the code.
func TestSmokeMakesEveryFeatureReachable(t *testing.T) {
	withProfile(t, ProfileSmoke, func() {
		rules := defaultTuning()
		b := newBase(at(0), rules)

		if b.ProtectedUntilUnix > t0 {
			t.Error("a new base is shielded: nobody could be attacked")
		}
		if err := func() error { _, e := charge(b, rules.AllianceCreateCost); return e }(); err != nil {
			t.Errorf("a new base cannot found an alliance: %v", err)
		}
		afford := b
		for res, c := range rules.RecruitCost {
			if afford.Balances[res] < c {
				t.Errorf("a new base cannot recruit a hero: %s", res)
			}
		}
		if b.Units.Ready < 10 {
			t.Errorf("a new base has %d units: too few for a rally and an attack", b.Units.Ready)
		}
		// The longest march on the map, so a rally can always be launched.
		longest := marchSeconds(0, 0, rules.MapSize-1, rules.MapSize-1, rules)
		if rules.RallyWindowSeconds < longest {
			t.Errorf("a rally window of %ds is shorter than the longest march, %ds: a rally could not be launched", rules.RallyWindowSeconds, longest)
		}
		if rules.EncounterWindowSeconds < 20 {
			t.Errorf("an interactive fight has only %ds: too short to play", rules.EncounterWindowSeconds)
		}
		if rules.RallyWindowSeconds > 60 || rules.EncounterWindowSeconds > 120 || rules.AllianceRejoinCooldownSeconds > 120 {
			t.Error("a smoke timer is long enough that a verification run would crawl")
		}
		// Costs must stay below the cap, or nothing could ever be afforded.
		for res, bal := range b.Balances {
			if bal > rules.BaseCap {
				t.Errorf("starting %s (%d) is over the cap (%d)", res, bal, rules.BaseCap)
			}
		}
	})
}

// The smoke script plays exploration, an unlock, a wildcard star, and two missions on a new base,
// expecting exact counts. This plays the same path through the rules, so a retune that breaks the
// script's expectations fails here first.
func TestSmokeReachesTheNewFeatures(t *testing.T) {
	withProfile(t, ProfileSmoke, func() {
		rules := defaultTuning()
		b := newBase(at(0), rules)

		for stage := 1; stage <= 10; stage++ {
			next, out, err := explore(b, exploreRequest{}, at(0), rules)
			if err != nil || !out.Victory {
				t.Fatalf("a new smoke base cannot clear stage %d: err %v outcome %+v", stage, err, out)
			}
			b = next
		}
		want := map[string]int64{itemGem: 10, wildShardPrefix + rarityCommon: 10, heroShardID("warlord"): 10, wildShardPrefix + rarityLegendary: 5}
		for id, n := range want {
			if b.Items[id] != n {
				t.Errorf("after stage 10, %s = %d, the script expects %d", id, b.Items[id], n)
			}
		}
		if _, _, err := explore(b, exploreRequest{}, at(0), rules); !errors.Is(err, errStageLocked) {
			t.Errorf("stage 11 on a new base: %v, the script expects it locked", err)
		}

		b, unlocked, err := unlockHero(b, unlockHeroRequest{HeroID: "warlord"}, at(0), rules)
		if err != nil || unlocked.Shards != 5 {
			t.Fatalf("unlock: err %v outcome %+v, the script expects 5 shards left", err, unlocked)
		}
		if _, _, err := starHero(b, starHeroRequest{HeroID: "warlord"}, at(0), rules); !errors.Is(err, errNotEnoughShards) {
			t.Errorf("a star without use_wild: %v, the script expects it refused", err)
		}
		if _, starred, err := starHero(b, starHeroRequest{HeroID: "warlord", UseWild: true}, at(0), rules); err != nil || starred.WildSpent != 5 || starred.Shards != 0 {
			t.Errorf("a star with use_wild: err %v outcome %+v, the script expects 5 wildcards spent", err, starred)
		}

		if s := rules.Buildings[missionTower].BuildSeconds; s > 10 {
			t.Errorf("the tower takes %ds to build: the script waits 20s for the board", s)
		}
		if rules.MissionRefillSeconds > 30 || rules.MissionExpireSeconds < 120 {
			t.Errorf("refill %ds, expiry %ds: the script waits for a cache and a beast within two minutes", rules.MissionRefillSeconds, rules.MissionExpireSeconds)
		}
		for _, mt := range rules.MissionTypes {
			units := b.Units.Ready // a cache is fought with every ready unit
			if mt.ID == missionBeast {
				units = 10 // the script sends ten
			}
			if mt.ID == missionBeast || mt.ID == missionCache {
				if p := partyPower(party{Units: units}, rules); p < mt.Levels[0].Power {
					t.Errorf("%s level 1 needs %d, the script's party has %d", mt.ID, mt.Levels[0].Power, p)
				}
			}
		}
	})
}
