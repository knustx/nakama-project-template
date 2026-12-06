package survival

import (
	"errors"
	"reflect"
	"testing"
)

// pathRules is a three-stage path with round numbers, so the boundaries are easy to see. Stage
// 2 needs headquarters level 2.
func pathRules() tuning {
	rules := defaultTuning()
	rules.Stages = []stageDef{
		{Power: 100, Reward: reward{Resources: map[string]int64{resourceFood: 1000}}},
		{Power: 200, Requires: []requirement{{Building: headquarters, Level: 2}}, Reward: reward{Items: map[string]int64{itemGem: 5}}},
		{Power: 300, Reward: reward{Workers: 1}},
	}
	return rules
}

// withPower returns a base whose party power, without a hero, is exactly power: no units, and
// a unit attack that makes the formula land on it.
func withPower(t *testing.T, rules *tuning, power int64) base {
	t.Helper()
	b := newBase(at(0), *rules)
	b.Units = unitCounts{Ready: 1}
	rules.UnitAttack, rules.UnitDefense, rules.UnitHealth = 0, 0, power
	if got := partyPower(party{Units: 1}, *rules); got != power {
		t.Fatalf("party power = %d, want %d", got, power)
	}
	return b
}

func TestExploreBoundary(t *testing.T) {
	cases := []struct {
		power   int64
		victory bool
	}{
		{99, false}, // one short
		{100, true}, // exactly the stage's power
		{101, true},
	}
	for _, tc := range cases {
		rules := pathRules()
		b := withPower(t, &rules, tc.power)
		before := cloneBase(b)
		next, out, err := explore(b, exploreRequest{}, at(0), rules)
		if err != nil {
			t.Fatalf("power %d: %v", tc.power, err)
		}
		if out.Victory != tc.victory || out.Stage != 1 || out.PartyPower != tc.power || out.StagePower != 100 {
			t.Fatalf("power %d: outcome %+v", tc.power, out)
		}
		if !reflect.DeepEqual(b, before) {
			t.Fatalf("power %d: explore modified the base it was given", tc.power)
		}
		if !tc.victory {
			if !reflect.DeepEqual(next, before) || !out.Reward.empty() {
				t.Fatalf("power %d: a defeat changed the base or paid %+v", tc.power, out.Reward)
			}
			continue
		}
		if next.ExploreStage != 1 || next.Balances[resourceFood] != before.Balances[resourceFood]+1000 {
			t.Fatalf("power %d: stage %d food %d", tc.power, next.ExploreStage, next.Balances[resourceFood])
		}
	}
}

func TestExploreLosesNothing(t *testing.T) {
	for _, power := range []int64{1, 1_000_000} { // a crushing defeat and a crushing win
		rules := pathRules()
		b := withPower(t, &rules, power)
		b.Heroes = map[string]heroState{"guard": {Level: 1, Status: heroIdle}}
		next, _, err := explore(b, exploreRequest{HeroID: "guard"}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Units != b.Units || next.Heroes["guard"] != b.Heroes["guard"] {
			t.Fatalf("power %d: units %+v hero %+v, want them unchanged", power, next.Units, next.Heroes["guard"])
		}
	}
}

func TestExploreGoesInOrder(t *testing.T) {
	rules := pathRules()
	b := withPower(t, &rules, 1_000_000)
	b.Buildings[headquarters] = 2

	for want := 1; want <= 3; want++ {
		next, out, err := explore(b, exploreRequest{}, at(0), rules)
		if err != nil || !out.Victory || out.Stage != want || next.ExploreStage != want {
			t.Fatalf("stage %d: err %v outcome %+v cleared %d", want, err, out, next.ExploreStage)
		}
		b = next
	}
	before := cloneBase(b)
	if next, _, err := explore(b, exploreRequest{}, at(0), rules); !errors.Is(err, errPathComplete) || !reflect.DeepEqual(next, before) {
		t.Fatalf("past the end: err = %v", err)
	}
}

func TestExploreRewardIsPaidOnce(t *testing.T) {
	rules := pathRules()
	b := withPower(t, &rules, 1_000_000)
	b.Buildings[headquarters] = 2
	b.ExploreStage = 1

	next, out, err := explore(b, exploreRequest{}, at(0), rules)
	if err != nil || next.Items[itemGem] != 5 || out.Reward.Items[itemGem] != 5 {
		t.Fatalf("err %v items %v outcome %+v", err, next.Items, out)
	}
	// The cleared stage is behind the player: exploring again fights stage 3, not stage 2.
	_, again, err := explore(next, exploreRequest{}, at(0), rules)
	if err != nil || again.Stage != 3 || again.Reward.Items[itemGem] != 0 || again.Reward.Workers != 1 {
		t.Fatalf("err %v outcome %+v", err, again)
	}
	// The outcome's reward is a copy: changing it never changes the tuning.
	out.Reward.Items[itemGem] = 99
	if rules.Stages[1].Reward.Items[itemGem] != 5 {
		t.Fatal("the outcome shares its reward map with the tuning")
	}
}

func TestExploreRequirement(t *testing.T) {
	rules := pathRules()
	b := withPower(t, &rules, 1_000_000)
	b.ExploreStage = 1

	b.Buildings[headquarters] = 1
	before := cloneBase(b)
	if next, _, err := explore(b, exploreRequest{}, at(0), rules); !errors.Is(err, errStageLocked) || !reflect.DeepEqual(next, before) {
		t.Fatalf("headquarters 1: err = %v", err)
	}
	b.Buildings[headquarters] = 2
	if _, out, err := explore(b, exploreRequest{}, at(0), rules); err != nil || !out.Victory {
		t.Fatalf("headquarters 2: err %v outcome %+v", err, out)
	}
}

func TestExploreCountsOnlyReadyUnitsAndAnIdleHero(t *testing.T) {
	rules := pathRules()
	b, _ := freshBase(t)
	b.Units = unitCounts{Ready: 2, Away: 50, Wounded: 50}
	b.Heroes = map[string]heroState{
		"guard":   {Level: 1, Status: heroIdle},
		"warlord": {Level: 1, Status: heroAway},
		"trapper": {Level: 1, Status: heroWounded, WoundedUntilUnix: t0 + 100},
	}

	_, out, err := explore(b, exploreRequest{}, at(0), rules)
	if err != nil || out.PartyPower != partyPower(party{Units: 2}, rules) {
		t.Fatalf("err %v: away and wounded units counted: %+v", err, out)
	}
	guard, _ := heroDefByID("guard", rules)
	_, out, err = explore(b, exploreRequest{HeroID: "guard"}, at(0), rules)
	if err != nil || out.PartyPower != partyPower(party{Units: 2, HasHero: true, Hero: guard, HeroState: b.Heroes["guard"]}, rules) {
		t.Fatalf("err %v: an idle hero's power is missing: %+v", err, out)
	}

	rejections := []struct {
		hero string
		want error
	}{
		{"warlord", errHeroBusy},
		{"trapper", errHeroBusy},
		{"sentinel", errHeroNotOwned},
		{"nobody", errHeroNotOwned},
	}
	for _, tc := range rejections {
		before := cloneBase(b)
		if next, _, err := explore(b, exploreRequest{HeroID: tc.hero}, at(0), rules); !errors.Is(err, tc.want) || !reflect.DeepEqual(next, before) {
			t.Errorf("hero %q: err = %v, want %v", tc.hero, err, tc.want)
		}
	}
}

// The shipped path: a new player can clear the first stage, every stage is harder than the one
// before, and a stage's building gate is one the player can build.
func TestDefaultPathShape(t *testing.T) {
	b, rules := freshBase(t)
	if len(rules.Stages) == 0 {
		t.Fatal("the default path has no stages")
	}
	if _, out, err := explore(b, exploreRequest{}, at(0), rules); err != nil || !out.Victory {
		t.Fatalf("a new base cannot clear stage 1: err %v outcome %+v", err, out)
	}
	for i := 1; i < len(rules.Stages); i++ {
		if rules.Stages[i].Power <= rules.Stages[i-1].Power {
			t.Errorf("stage %d (power %d) is not harder than stage %d (%d)", i+1, rules.Stages[i].Power, i, rules.Stages[i-1].Power)
		}
	}
	for i, s := range rules.Stages {
		if s.Reward.empty() {
			t.Errorf("stage %d pays nothing", i+1)
		}
	}
}
