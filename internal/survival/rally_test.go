package survival

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/knustx/nakama-project-template/internal/receipt"
)

func TestSplitProRata(t *testing.T) {
	t.Run("the shares always add up to the total", func(t *testing.T) {
		r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // A fixed seed so the test is repeatable.
		for i := 0; i < 5000; i++ {
			n := 1 + r.IntN(6)
			weights := make([]int64, n)
			var sum int64
			for j := range weights {
				weights[j] = int64(r.IntN(50))
				sum += weights[j]
			}
			total := int64(r.IntN(10_000))
			shares := splitProRata(total, weights)
			var got int64
			for _, s := range shares {
				got += s
			}
			if sum > 0 && got != total {
				t.Fatalf("total %d over %v gave %v (sum %d)", total, weights, shares, got)
			}
			if sum == 0 && got != 0 {
				t.Fatalf("no weight at all must give nothing: %v", shares)
			}
		}
	})

	for _, tc := range []struct {
		name    string
		total   int64
		weights []int64
		want    []int64
	}{
		{"even split", 10, []int64{1, 1}, []int64{5, 5}},
		{"proportional", 100, []int64{1, 3}, []int64{25, 75}},
		{"the left over goes to the largest remainder", 10, []int64{1, 1, 1}, []int64{4, 3, 3}},
		{"a tie goes to the earliest", 2, []int64{1, 1, 1}, []int64{1, 1, 0}},
		{"a larger remainder beats an earlier one", 5, []int64{10, 11}, []int64{2, 3}},
		{"a zero weight gets nothing", 7, []int64{0, 5}, []int64{0, 7}},
		{"nothing to split", 0, []int64{3, 4}, []int64{0, 0}},
		{"a single claimant gets all", 9, []int64{4}, []int64{9}},
		{"no claimants", 9, nil, []int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := splitProRata(tc.total, tc.weights); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("splitProRata(%d, %v) = %v, want %v", tc.total, tc.weights, got, tc.want)
			}
		})
	}
}

func TestMaxRallyMembers(t *testing.T) {
	rules := defaultTuning()
	for level, want := range map[int]int{0: 3, 1: 3, 2: 4, 5: 7} {
		if got := maxRallyMembers(level, rules); got != want {
			t.Errorf("level %d: %d members, want %d", level, got, want)
		}
	}
}

// rallyScene builds an alliance of three bases and a target 4 tiles from each, all
// unshielded. Members A, B, C have 10, 6, 4 ready units.
func rallyScene(t *testing.T) (members map[string]base, target base, rules tuning) {
	t.Helper()
	rules = defaultTuning()
	members = map[string]base{}
	for id, units := range map[string]int64{"A": 10, "B": 6, "C": 4} {
		b := newBase(at(0), rules)
		b.X, b.Y, b.AllianceID, b.ProtectedUntilUnix = 1, 1, "g1", 0
		b.Units.Ready = units
		b.Heroes = map[string]heroState{}
		members[id] = b
	}
	target = newBase(at(0), rules)
	target.X, target.Y, target.ProtectedUntilUnix, target.AllianceID = 3, 3, 0, "g2"
	target.Units.Ready = 3
	target.Balances = map[string]int64{resourceFood: 1000 * unitMilli, resourceWood: 1000 * unitMilli}
	return members, target, rules
}

// gathered opens a rally led by A and has B and C join it.
func gathered(t *testing.T) (map[string]base, base, rally, tuning) {
	t.Helper()
	members, target, rules := rallyScene(t)
	a, hit, r, err := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 10}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	members["A"], target = a, hit
	for id, units := range map[string]int64{"B": 6, "C": 4} {
		b, nr, err := joinRally(members[id], id, r, joinRallyRequest{RequestID: "j" + id, RallyID: rallyIDFor("A", "r1"), Units: units}, target, 5, at(10), rules)
		if err != nil {
			t.Fatalf("%s joining: %v", id, err)
		}
		members[id], r = b, nr
	}
	return members, target, r, rules
}

func TestNewRally(t *testing.T) {
	t.Run("commits the leader, marks the target until the deadline, and opens the window", func(t *testing.T) {
		members, target, rules := rallyScene(t)
		leader := members["A"]
		leader.ProtectedUntilUnix = t0 + 99999
		next, hit, r, err := newRally(leader, target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 7}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		deadline := t0 + rules.RallyWindowSeconds
		if r.JoinDeadlineUnix != deadline || r.LeaderID != "A" || r.AllianceID != "g1" || len(r.Members) != 1 || r.Members[0].Units != 7 || r.Revision != 1 {
			t.Fatalf("rally = %+v", r)
		}
		idx, ok := findExpedition(next, rallyIDFor("A", "r1"))
		if !ok {
			t.Fatal("the leader's units must be mustering")
		}
		if e := next.Expeditions[idx]; e.Phase != phaseMustering || e.Kind != expRally || e.ArriveUnix != deadline || e.Units != 7 {
			t.Fatalf("expedition = %+v", e)
		}
		if next.Units.Ready != 3 || next.Units.Away != 7 || next.ProtectedUntilUnix != 0 {
			t.Fatalf("leader: %s", describeBase(next))
		}
		if len(hit.Incoming) != 1 || hit.Incoming[0] != (incoming{ID: rallyIDFor("A", "r1"), AttackerID: "A", ArriveUnix: deadline}) {
			t.Fatalf("incoming = %+v", hit.Incoming)
		}
		if len(target.Incoming) != 0 || leader.Units.Ready != 10 {
			t.Fatal("newRally modified its inputs")
		}
	})

	rejections := []struct {
		name   string
		setup  func(leader, target *base)
		target string
		units  int64
		want   error
	}{
		{"no target", func(*base, *base) {}, "", 5, errNoSuchPlayer},
		{"yourself", func(*base, *base) {}, "A", 5, errAttackSelf},
		{"your own alliance", func(l, tg *base) { tg.AllianceID = l.AllianceID }, "T", 5, errFriendlyFire},
		{"a shield that outlasts the window", func(_, tg *base) { tg.ProtectedUntilUnix = t0 + defaultTuning().RallyWindowSeconds + 1 }, "T", 5, errTargetProtected},
		{"a target too far for the leader to reach in the window", func(l, _ *base) { l.X, l.Y = 0, 0 }, "T", 5, nil},
		{"more units than are ready", func(*base, *base) {}, "T", 11, errNotEnoughUnits},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			members, target, rules := rallyScene(t)
			leader := members["A"]
			if tc.want == nil { // a window too short for the march
				rules.MarchSecondsPerTile = rules.RallyWindowSeconds
				tc.want = errRallyWindow
			}
			tc.setup(&leader, &target)
			bl, bt := cloneBase(leader), cloneBase(target)
			nl, nt, _, err := newRally(leader, target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: tc.target, Units: tc.units}, at(0), rules)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(nl, bl) || !reflect.DeepEqual(nt, bt) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("a shield that ends exactly at the deadline is fine", func(t *testing.T) {
		members, target, rules := rallyScene(t)
		target.ProtectedUntilUnix = t0 + rules.RallyWindowSeconds
		if _, _, _, err := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 5}, at(0), rules); err != nil {
			t.Fatal(err)
		}
	})
}

func TestJoinRally(t *testing.T) {
	members, target, rules := rallyScene(t)
	_, _, r, err := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 5}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	join := func(id string, units int64, now int64, maxMembers int) (base, rally, error) {
		return joinRally(members[id], id, r, joinRallyRequest{RequestID: "j", RallyID: rallyIDFor("A", "r1"), Units: units}, target, maxMembers, at(now), rules)
	}

	t.Run("commits the member's units and adds them", func(t *testing.T) {
		b, nr, err := join("B", 4, 10, 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(nr.Members) != 2 || nr.Members[1] != (rallyMember{UserID: "B", Units: 4}) || nr.Revision != r.Revision+1 {
			t.Fatalf("rally = %+v", nr)
		}
		idx, _ := findExpedition(b, rallyIDFor("A", "r1"))
		if e := b.Expeditions[idx]; e.Phase != phaseMustering || e.ArriveUnix != r.JoinDeadlineUnix || e.Units != 4 {
			t.Fatalf("expedition = %+v", e)
		}
		if b.Units.Ready != 2 || b.Units.Away != 4 || len(r.Members) != 1 {
			t.Fatal("joinRally modified an input or committed the wrong units")
		}
	})

	t.Run("the window closes at the deadline second", func(t *testing.T) {
		if _, _, err := join("B", 4, rules.RallyWindowSeconds-1, 5); errors.Is(err, errRallyClosed) {
			t.Fatalf("one second before: %v", err)
		}
		if _, _, err := join("B", 4, rules.RallyWindowSeconds, 5); !errors.Is(err, errRallyClosed) {
			t.Fatalf("at the deadline: %v", err)
		}
	})

	t.Run("a member who could not arrive in time cannot join: exactly at the limit is fine", func(t *testing.T) {
		march := marchSeconds(members["B"].X, members["B"].Y, 3, 3, rules)
		latest := rules.RallyWindowSeconds - march
		if _, _, err := join("B", 4, latest, 5); err != nil {
			t.Fatalf("leaving at the last possible second: %v", err)
		}
		if _, _, err := join("B", 4, latest+1, 5); !errors.Is(err, errRallyTooLate) {
			t.Fatalf("one second later: %v", err)
		}
	})

	rejections := []struct {
		name string
		do   func() error
		want error
	}{
		{"someone already in it", func() error { _, _, err := join("A", 1, 10, 5); return err }, errAlreadyJoined},
		{"a full rally", func() error { _, _, err := join("B", 1, 10, 1); return err }, errRallyFull},
		{"another alliance", func() error {
			b := cloneBase(members["B"])
			b.AllianceID = "g9"
			_, _, err := joinRally(b, "B", r, joinRallyRequest{RallyID: rallyIDFor("A", "r1"), Units: 1}, target, 5, at(10), rules)
			return err
		}, errWrongAlliance},
		{"more units than are ready", func() error { _, _, err := join("B", 99, 10, 5); return err }, errNotEnoughUnits},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			if err := tc.do(); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestLeadingHero(t *testing.T) {
	members, target, rules := rallyScene(t)
	_, _, r, _ := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 5}, at(0), rules)
	r.Members = []rallyMember{{UserID: "A", Units: 5, HeroID: "guard"}, {UserID: "B", Units: 5, HeroID: "warlord"}, {UserID: "C", Units: 5}}
	for _, id := range []string{"A", "B"} {
		b := members[id]
		b.Heroes = map[string]heroState{"guard": {Level: 1}, "warlord": {Level: 1}}
		members[id] = b
	}

	id, p, ok := leadingHero(r, members, rules)
	if !ok || id != "B" || p.Hero.ID != "warlord" {
		t.Fatalf("lead = %q %+v %v, want B's warlord", id, p.Hero.ID, ok)
	}
	r.Members[1].HeroID = "guard" // now A and B bring identical heroes: the lowest user ID leads
	if id, _, _ := leadingHero(r, members, rules); id != "A" {
		t.Fatalf("a tie went to %q, want A", id)
	}
	r.Members = []rallyMember{{UserID: "C", Units: 5}}
	if _, _, ok := leadingHero(r, members, rules); ok {
		t.Fatal("no hero was brought")
	}
}

func TestResolveRally(t *testing.T) {
	deadlineOf := func(r rally) time.Time { return time.Unix(r.JoinDeadlineUnix, 0) }

	t.Run("one fight for the whole force, split by committed units", func(t *testing.T) {
		members, target, r, rules := gathered(t)
		due := deadlineOf(r)
		advanced := map[string]base{}
		for id, b := range members {
			advanced[id] = advance(b, due, rules)
		}
		def := advance(target, due, rules)
		next, nextDef, outcomes := resolveRally(r, advanced, &def, due, 5, rules)
		if len(outcomes) != 3 || nextDef == nil {
			t.Fatalf("outcomes %d, defender %v", len(outcomes), nextDef)
		}
		combined := strike(party{Units: 20}, def, due, 5, rules)
		var dead, wounded int64
		loot := map[string]int64{}
		for _, o := range outcomes {
			e := o.Expedition
			if e.Phase != phaseReturning || e.Outcome != outcomeVictory || e.Kind != expRally {
				t.Fatalf("%s: %+v", o.UserID, e)
			}
			dead += e.Dead
			wounded += e.Wounded
			for res, n := range e.Loot {
				loot[res] += n
			}
			if e.HomeUnix != r.JoinDeadlineUnix+marchSeconds(members[o.UserID].X, members[o.UserID].Y, 3, 3, rules) {
				t.Fatalf("%s home at +%d", o.UserID, e.HomeUnix-t0)
			}
		}
		if dead != combined.AttDead || wounded != combined.AttWounded {
			t.Fatalf("members lost %d dead %d wounded, the fight cost %d and %d", dead, wounded, combined.AttDead, combined.AttWounded)
		}
		if !reflect.DeepEqual(loot, combined.Loot) {
			t.Fatalf("members took %v, the fight's loot was %v", loot, combined.Loot)
		}
		if len(nextDef.Incoming) != 0 || len(nextDef.Reports) != 1 || nextDef.Reports[0].AttackerID != "A" {
			t.Fatalf("defender: %s, reports %+v", describeBase(*nextDef), nextDef.Reports)
		}
		for id, b := range members {
			if b.Expeditions[0].Phase != phaseMustering || next[id].Expeditions[0].Phase != phaseReturning {
				t.Fatalf("%s: resolveRally must update a copy", id)
			}
		}
	})

	t.Run("nothing is created or lost: units, resources, and incoming marks", func(t *testing.T) {
		for seed := int64(0); seed < 30; seed++ {
			members, target, r, rules := gathered(t)
			due := deadlineOf(r)
			unitsBefore := map[string]int64{}
			for id, b := range members {
				unitsBefore[id] = b.Units.Ready + b.Units.Away + b.Units.Wounded
			}
			advanced := map[string]base{}
			for id, b := range members {
				advanced[id] = advance(b, due, rules)
			}
			def := advance(target, due, rules)
			next, nextDef, outcomes := resolveRally(r, advanced, &def, due, seed, rules)

			var totalLoot int64
			memberLoot := map[string]map[string]int64{}
			for _, o := range outcomes {
				memberLoot[o.UserID] = o.Expedition.Loot
				for _, n := range o.Expedition.Loot {
					totalLoot += n
				}
			}
			var defTaken int64
			for _, res := range rules.Resources {
				defTaken += def.Balances[res] - nextDef.Balances[res]
			}
			if defTaken != totalLoot {
				t.Fatalf("seed %d: the target lost %d but the members took %d", seed, defTaken, totalLoot)
			}

			for _, o := range outcomes {
				home := time.Unix(o.Expedition.HomeUnix, 0)
				done, _, ok := finishReturn(advance(next[o.UserID], home, rules), r.ID, o.Expedition.Revision, home, rules)
				if !ok {
					t.Fatalf("seed %d: %s's return not applied", seed, o.UserID)
				}
				if got := done.Units.Ready + done.Units.Away + done.Units.Wounded + o.Expedition.Dead; got != unitsBefore[o.UserID] {
					t.Fatalf("seed %d: %s has %d units, started with %d", seed, o.UserID, got, unitsBefore[o.UserID])
				}
				if done.Units.Away != 0 || len(done.Expeditions) != 0 {
					t.Fatalf("seed %d: %s did not come all the way home: %s", seed, o.UserID, describeBase(done))
				}
			}
		}
	})

	t.Run("a shield up at the deadline blocks it and every member comes home unharmed", func(t *testing.T) {
		members, target, r, rules := gathered(t)
		target.ProtectedUntilUnix = r.JoinDeadlineUnix + 1
		due := deadlineOf(r)
		_, nextDef, outcomes := resolveRally(r, members, &target, due, 5, rules)
		for _, o := range outcomes {
			if e := o.Expedition; e.Outcome != outcomeBlocked || e.Dead+e.Wounded != 0 || e.Loot != nil {
				t.Fatalf("%s: %+v", o.UserID, e)
			}
		}
		if nextDef.Reports[0].Outcome != reportBlocked {
			t.Fatalf("report = %+v", nextDef.Reports[0])
		}
	})

	t.Run("a target that is gone blocks it", func(t *testing.T) {
		members, _, r, rules := gathered(t)
		_, nextDef, outcomes := resolveRally(r, members, nil, deadlineOf(r), 5, rules)
		if nextDef != nil || len(outcomes) != 3 || outcomes[0].Expedition.Outcome != outcomeBlocked {
			t.Fatalf("def=%v outcomes=%+v", nextDef, outcomes)
		}
	})

	t.Run("the same seed gives the same result", func(t *testing.T) {
		members, target, r, rules := gathered(t)
		due := deadlineOf(r)
		_, d1, o1 := resolveRally(r, members, &target, due, 9, rules)
		_, d2, o2 := resolveRally(r, members, &target, due, 9, rules)
		if !reflect.DeepEqual(d1, d2) || !reflect.DeepEqual(o1, o2) {
			t.Fatal("seed 9 gave two different results")
		}
	})

	t.Run("only the leading hero's owner is wounded when the force is beaten, and the others' heroes are safe", func(t *testing.T) {
		members, target, rules := rallyScene(t)
		for _, id := range []string{"A", "B"} {
			b := members[id]
			b.Heroes = map[string]heroState{"guard": {Level: 1, Status: heroIdle}, "warlord": {Level: 1, Status: heroIdle}}
			members[id] = b
		}
		target.Units.Ready = 200 // an unbeatable garrison
		a, hit, r, err := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 10, HeroID: "guard"}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		members["A"], target = a, hit
		b, r2, err := joinRally(members["B"], "B", r, joinRallyRequest{RequestID: "j", RallyID: rallyIDFor("A", "r1"), Units: 6, HeroID: "warlord"}, target, 5, at(10), rules)
		if err != nil {
			t.Fatal(err)
		}
		members["B"], r = b, r2
		due := deadlineOf(r)
		_, _, outcomes := resolveRally(r, members, &target, due, 5, rules)
		wounded := map[string]bool{}
		for _, o := range outcomes {
			wounded[o.UserID] = o.Expedition.HeroWounded
			if o.Expedition.Outcome != outcomeDefeat {
				t.Fatalf("expected a defeat: %+v", o.Expedition)
			}
		}
		if !wounded["B"] || wounded["A"] {
			t.Fatalf("wounded: %v, want only B (the warlord's owner leads)", wounded)
		}
	})

	t.Run("a member whose units are not mustering is skipped", func(t *testing.T) {
		members, target, r, rules := gathered(t)
		b := cloneBase(members["C"])
		b.Expeditions = nil
		members["C"] = b
		_, _, outcomes := resolveRally(r, members, &target, deadlineOf(r), 5, rules)
		if len(outcomes) != 2 {
			t.Fatalf("outcomes = %d, want 2", len(outcomes))
		}
		for _, o := range outcomes {
			if o.UserID == "C" {
				t.Fatal("C has no mustering units and must not be in the result")
			}
		}
	})
}

func TestCancelRally(t *testing.T) {
	members, target, r, rules := gathered(t)
	now := at(100)
	var unitsBefore = map[string]int64{}
	for id, b := range members {
		unitsBefore[id] = b.Units.Ready + b.Units.Away + b.Units.Wounded
	}

	next, nextDef, outcomes, err := cancelRally(r, members, &target, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 3 || nextDef == nil || len(nextDef.Incoming) != 0 {
		t.Fatalf("outcomes %d, defender %+v", len(outcomes), nextDef)
	}
	for _, o := range outcomes {
		e := o.Expedition
		if e.Phase != phaseReturning || e.Outcome != outcomeCancelled || e.HomeUnix != now.Unix()+1 || e.Dead+e.Wounded != 0 || e.Loot != nil {
			t.Fatalf("%s: %+v", o.UserID, e)
		}
		home := time.Unix(e.HomeUnix, 0)
		done, _, ok := finishReturn(advance(next[o.UserID], home, rules), r.ID, e.Revision, home, rules)
		if !ok || done.Units.Ready+done.Units.Away+done.Units.Wounded != unitsBefore[o.UserID] || done.Units.Away != 0 {
			t.Fatalf("%s: ok=%v %s", o.UserID, ok, describeBase(done))
		}
		if len(members[o.UserID].Expeditions) != 1 || members[o.UserID].Expeditions[0].Phase != phaseMustering {
			t.Fatal("cancelRally modified its inputs")
		}
	}
	if _, nd, _, _ := cancelRally(r, members, nil, now); nd != nil {
		t.Fatal("a missing target stays missing")
	}
}

func TestSplitCasualtiesNeverCostsAMemberMoreThanTheySent(t *testing.T) {
	t.Run("the case that broke the old split: three members, one dead and one wounded", func(t *testing.T) {
		dead, wounded := splitCasualties(1, 1, []int64{1, 1, 1})
		for i := range dead {
			if dead[i]+wounded[i] > 1 {
				t.Fatalf("member %d lost %d of the 1 unit they sent (dead %v wounded %v)", i, dead[i]+wounded[i], dead, wounded)
			}
		}
		var d, w int64
		for i := range dead {
			d, w = d+dead[i], w+wounded[i]
		}
		if d != 1 || w != 1 {
			t.Fatalf("totals changed: dead %d wounded %d", d, w)
		}
	})

	t.Run("for any casualties up to the force, in any proportions", func(t *testing.T) {
		r := rand.New(rand.NewPCG(7, 9)) //nolint:gosec // A fixed seed so the test is repeatable.
		for i := 0; i < 20000; i++ {
			n := 1 + r.IntN(6)
			units := make([]int64, n)
			var force int64
			for j := range units {
				units[j] = int64(1 + r.IntN(20))
				force += units[j]
			}
			lost := int64(r.IntN(int(force) + 1))
			wounded := int64(r.IntN(int(lost) + 1))
			dead := lost - wounded

			ds, ws := splitCasualties(dead, wounded, units)
			var sumD, sumW int64
			for j := range units {
				if ds[j] < 0 || ws[j] < 0 || ds[j]+ws[j] > units[j] {
					t.Fatalf("units %v, dead %d wounded %d: member %d got dead %d wounded %d", units, dead, wounded, j, ds[j], ws[j])
				}
				sumD, sumW = sumD+ds[j], sumW+ws[j]
			}
			if sumD != dead || sumW != wounded {
				t.Fatalf("units %v: split to dead %d wounded %d, want %d and %d", units, sumD, sumW, dead, wounded)
			}
		}
	})

	t.Run("nobody lost anything", func(t *testing.T) {
		ds, ws := splitCasualties(0, 0, []int64{3, 4})
		if !reflect.DeepEqual(ds, []int64{0, 0}) || !reflect.DeepEqual(ws, []int64{0, 0}) {
			t.Fatalf("dead %v wounded %v", ds, ws)
		}
	})
}

// The reviewer's exploit: a player who is the target of a rally must not be able to join it,
// or be able to join an alliance and then the rally. Either would put one base in the commit
// twice, and nothing could resolve or cancel it.
func TestTheTargetOfARallyCannotJoinIt(t *testing.T) {
	members, target, rules := rallyScene(t)
	_, hit, r, err := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r1", TargetUserID: "T", Units: 5}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("the target itself, even if it joins the leader's alliance", func(t *testing.T) {
		tb := cloneBase(hit)
		tb.AllianceID = r.AllianceID // it joined the open alliance after seeing the attack coming
		tb.Units.Ready = 10
		next, nr, err := joinRally(tb, "T", r, joinRallyRequest{RequestID: "j", RallyID: r.ID, Units: 3}, hit, 5, at(10), rules)
		if err == nil || !reflect.DeepEqual(next, tb) || !reflect.DeepEqual(nr, r) {
			t.Fatalf("the target joined its own rally: err = %v", err)
		}
	})

	t.Run("a member who is an ally of the target", func(t *testing.T) {
		ally := cloneBase(members["B"])
		friend := cloneBase(hit)
		friend.AllianceID = ally.AllianceID // the target and the member are now in one alliance
		if _, _, err := joinRally(ally, "B", r, joinRallyRequest{RequestID: "j", RallyID: r.ID, Units: 3}, friend, 5, at(10), rules); !errors.Is(err, errFriendlyFire) {
			t.Fatalf("joining an attack on an ally: err = %v", err)
		}
	})

	t.Run("a rally's own member list never includes its target", func(t *testing.T) {
		_, _, gatheredRally, _ := gathered(t)
		for _, m := range gatheredRally.Members {
			if m.UserID == gatheredRally.TargetUserID {
				t.Fatalf("the target %q is a member of its own rally", m.UserID)
			}
		}
	})
}

func TestARallyIDIncludesItsLeader(t *testing.T) {
	members, target, rules := rallyScene(t)
	b2 := cloneBase(members["B"])
	_, _, ra, _ := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "same", TargetUserID: "T", Units: 3}, at(0), rules)
	_, _, rb, _ := newRally(b2, target, "B", launchRallyRequest{RequestID: "same", TargetUserID: "T", Units: 3}, at(0), rules)
	if ra.ID == rb.ID {
		t.Fatalf("two leaders using one request ID got one rally ID, %q", ra.ID)
	}
	if ra.ID != rallyIDFor("A", "same") || ra.RuleRevision != rules.RuleRevision {
		t.Fatalf("rally = %+v", ra)
	}
	if _, ok := findExpedition(members["A"], ra.ID); ok {
		t.Fatal("newRally modified the leader it was given")
	}
	// A rally's ID can never equal an ID a player chose for one of their own expeditions, because a
	// request ID cannot contain the tilde every rally ID starts with.
	for _, id := range []string{ra.ID, rb.ID} {
		if !validRallyID(id) || !strings.HasPrefix(id, rallyIDPrefix) {
			t.Fatalf("%q is not a valid rally ID", id)
		}
		if receipt.ValidRequestID(id) {
			t.Fatalf("%q is a valid request ID, so a player could choose it for their own expedition", id)
		}
	}
}

func TestValidRallyID(t *testing.T) {
	good := rallyIDFor("u", "r")
	for in, want := range map[string]bool{
		good: true, "": false, "rally~": false, "rally~xyz": false, strings.ToUpper(good): false,
		good + "0": false, good[:len(good)-1]: false, "rally!" + good[len(rallyIDPrefix):]: false,
		"rally~" + strings.Repeat("g", 32): false,
	} {
		if got := validRallyID(in); got != want {
			t.Errorf("validRallyID(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCancelRallyRefusesAfterTheDeadline(t *testing.T) {
	members, target, r, rules := gathered(t)
	for _, tc := range []struct {
		name string
		now  int64
		ok   bool
	}{{"one second before the deadline", rules.RallyWindowSeconds - 1, true}, {"at the deadline", rules.RallyWindowSeconds, false}, {"after it", rules.RallyWindowSeconds + 60, false}} {
		t.Run(tc.name, func(t *testing.T) {
			next, def, outcomes, err := cancelRally(r, members, &target, at(tc.now))
			if tc.ok {
				if err != nil || len(outcomes) != 3 {
					t.Fatalf("err = %v, outcomes = %d", err, len(outcomes))
				}
				return
			}
			if !errors.Is(err, errRallyClosed) || len(outcomes) != 0 || !reflect.DeepEqual(next, members) || !reflect.DeepEqual(def, &target) {
				t.Fatalf("a due rally must not be called off: err = %v", err)
			}
		})
	}
}
