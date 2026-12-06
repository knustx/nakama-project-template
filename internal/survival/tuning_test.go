package survival

import (
	"fmt"
	"regexp"
	"testing"
)

// A title renames resources and buildings in the vocabulary block of tuning.go. These tests catch
// the mistakes that renaming invites: a table that names a resource the list does not have (its
// entries would be silently ignored or charged against nothing), and two names that collide.

var wireID = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func TestResourceNamesAreUsableIDs(t *testing.T) {
	rules := defaultTuning()
	seen := map[string]bool{}
	for _, res := range rules.Resources {
		if !wireID.MatchString(res) {
			t.Errorf("resource %q is not a lowercase letter, digits, and underscores ID", res)
		}
		if seen[res] {
			t.Errorf("resource %q is listed twice", res)
		}
		seen[res] = true
	}
	if len(rules.Resources) == 0 {
		t.Fatal("a tuning with no resources has nothing to produce or spend")
	}
	for name := range rules.Buildings {
		if !wireID.MatchString(name) {
			t.Errorf("building %q is not a lowercase letter, digits, and underscores ID", name)
		}
	}
}

func TestTuningNamesOnlyListedResources(t *testing.T) {
	rules := defaultTuning()
	known := map[string]bool{}
	for _, res := range rules.Resources {
		known[res] = true
	}
	check := func(where string, m map[string]int64) {
		t.Helper()
		for res, n := range m {
			if !known[res] {
				t.Errorf("%s names %q, which is not in Resources %v", where, res, rules.Resources)
			}
			if n < 0 {
				t.Errorf("%s has %q = %d: amounts are never negative", where, res, n)
			}
		}
	}

	if !known[rules.UpkeepResource] {
		t.Errorf("UpkeepResource %q is not in Resources %v", rules.UpkeepResource, rules.Resources)
	}
	check("StartBalances", rules.StartBalances)
	check("VaultProtected", rules.VaultProtected)
	check("TrainCost", rules.TrainCost)
	check("HealCost", rules.HealCost)
	check("RecruitCost", rules.RecruitCost)
	check("LevelCost", rules.LevelCost)
	check("AllianceCreateCost", rules.AllianceCreateCost)
	for name, b := range rules.Buildings {
		check("building "+name+" Cost", b.Cost)
		check("building "+name+" Produces", b.Produces)
		check("building "+name+" CapBonus", b.CapBonus)
	}
	for _, e := range rules.Enemies {
		check("enemy "+e.ID+" Loot", e.Loot)
	}
	for _, p := range rules.AllianceProjects {
		check("project "+p.ID+" Target", p.Target)
	}
	for name := range rules.StartBuildings {
		if _, ok := rules.Buildings[name]; !ok {
			t.Errorf("StartBuildings names %q, which has no building rule", name)
		}
	}

	items := map[string]bool{}
	for _, it := range rules.Items {
		items[it.ID] = true
	}
	for _, h := range rules.Heroes {
		items[heroShardID(h.ID)] = true
	}
	checkReward := func(where string, r reward) {
		t.Helper()
		check(where+" reward", r.Resources)
		for id, n := range r.Items {
			if !items[id] {
				t.Errorf("%s reward names item %q, which no item table entry or hero defines", where, id)
			}
			if n < 0 {
				t.Errorf("%s reward has item %q = %d: amounts are never negative", where, id, n)
			}
		}
		if r.Workers < 0 {
			t.Errorf("%s reward has %d workers: amounts are never negative", where, r.Workers)
		}
	}
	checkGate := func(where string, reqs []requirement) {
		t.Helper()
		for _, req := range reqs {
			if _, ok := rules.Buildings[req.Building]; !ok {
				t.Errorf("%s requires building %q, which has no building rule", where, req.Building)
			}
			if req.Level < 1 {
				t.Errorf("%s requires %q at level %d: a gate below 1 gates nothing", where, req.Building, req.Level)
			}
		}
	}
	for i, s := range rules.Stages {
		where := fmt.Sprintf("stage %d", i+1)
		checkReward(where, s.Reward)
		checkGate(where, s.Requires)
	}
	for _, mt := range rules.MissionTypes {
		checkGate("mission type "+mt.ID, mt.Requires)
		for i, lv := range mt.Levels {
			for _, r := range lv.Rewards {
				checkReward(fmt.Sprintf("mission type %s level %d", mt.ID, i+1), r)
			}
		}
	}
}

// Every resource must be reachable: something produces it, so a title that adds or renames one
// does not ship a currency nobody can earn.
func TestEveryResourceCanBeProduced(t *testing.T) {
	rules := defaultTuning()
	for _, res := range rules.Resources {
		produced := false
		for _, b := range rules.Buildings {
			if b.Produces[res] > 0 {
				produced = true
			}
		}
		if !produced {
			t.Errorf("no building produces %q", res)
		}
	}
}

// The map holds every resource, however many a title has.
func TestTilesCoverEveryResource(t *testing.T) {
	rules := defaultTuning()
	seen := map[string]bool{}
	for x := 0; x < rules.MapSize; x++ {
		for y := 0; y < rules.MapSize; y++ {
			seen[newTile(x, y, rules).Resource] = true
		}
	}
	for _, res := range rules.Resources {
		if !seen[res] {
			t.Errorf("no tile on the map holds %q", res)
		}
	}
	if len(seen) != len(rules.Resources) {
		t.Errorf("tiles hold %d resources, the tuning lists %d", len(seen), len(rules.Resources))
	}
}
