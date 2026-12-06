package survival

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// unitsAccountedFor checks the units invariants of a base: away is exactly the sum of
// the expeditions' units, and the stated total is unchanged (units are moved between
// ready and away, never made or lost, by an expedition).
func unitsAccountedFor(t *testing.T, b base, total int64) {
	t.Helper()
	var out int64
	for _, e := range b.Expeditions {
		out += e.Units
	}
	if b.Units.Away != out {
		t.Fatalf("away = %d but expeditions hold %d: %s", b.Units.Away, out, describeBase(b))
	}
	if b.Units.Ready+b.Units.Away+b.Units.Wounded != total {
		t.Fatalf("units total = %d, want %d", b.Units.Ready+b.Units.Away, total)
	}
}

func TestMarchSeconds(t *testing.T) {
	rules := defaultTuning()
	tests := []struct {
		x, y int
		want int64
	}{
		{0, 0, 1}, // never zero: an expedition always takes time
		{1, 0, rules.MarchSecondsPerTile},
		{3, 4, 7 * rules.MarchSecondsPerTile},
	}
	for _, tc := range tests {
		if got := marchSeconds(0, 0, tc.x, tc.y, rules); got != tc.want {
			t.Errorf("marchSeconds(%d,%d) = %d, want %d", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestValidTile(t *testing.T) {
	rules := defaultTuning()
	n := rules.MapSize
	for _, tc := range []struct {
		x, y int
		want bool
	}{{0, 0, true}, {n - 1, n - 1, true}, {n, 0, false}, {0, n, false}, {-1, 0, false}, {0, -1, false}} {
		if got := validTile(tc.x, tc.y, rules); got != tc.want {
			t.Errorf("validTile(%d,%d) = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestNewTile(t *testing.T) {
	rules := defaultTuning()
	a, b := newTile(0, 0, rules), newTile(0, 1, rules)
	if a.Resource == b.Resource {
		t.Fatalf("adjacent tiles should alternate resources, both %q", a.Resource)
	}
	if a.Stock != rules.TileStock || a.Revision != 1 || a.X != 0 || a.Y != 0 {
		t.Fatalf("tile = %+v", a)
	}
	if tileKey(2, 3) == tileKey(3, 2) {
		t.Fatal("tile keys must be distinct per coordinate")
	}
}

func TestDispatch(t *testing.T) {
	rules := defaultTuning()

	t.Run("moves units out and creates a marching expedition", func(t *testing.T) {
		b, _ := freshBase(t)
		next, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: 2, Y: 3, Units: 3}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Units.Ready != b.Units.Ready-3 || next.Units.Away != 3 {
			t.Fatalf("units = %+v", next.Units)
		}
		want := t0 + 5*rules.MarchSecondsPerTile
		if exp.ID != "e1" || exp.Phase != phaseMarching || exp.Units != 3 || exp.ArriveUnix != want || exp.StartUnix != t0 || exp.Revision != 1 {
			t.Fatalf("expedition = %+v, want arrival at %d", exp, want)
		}
		if len(next.Expeditions) != 1 || !reflect.DeepEqual(next.Expeditions[0], exp) {
			t.Fatalf("expeditions = %+v", next.Expeditions)
		}
		unitsAccountedFor(t, next, b.Units.Ready)
		if len(b.Expeditions) != 0 || b.Units.Away != 0 {
			t.Fatal("dispatch modified the base it was given")
		}
	})

	rejections := []struct {
		name  string
		setup func(*base)
		req   dispatchRequest
		want  error
	}{
		{"off the map, past the edge", func(*base) {}, dispatchRequest{RequestID: "e", X: rules.MapSize, Y: 0, Units: 1}, errBadTarget},
		{"off the map, negative", func(*base) {}, dispatchRequest{RequestID: "e", X: -1, Y: 0, Units: 1}, errBadTarget},
		{"zero units", func(*base) {}, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: 0}, errNotEnoughUnits},
		{"negative units", func(*base) {}, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: -1}, errNotEnoughUnits},
		{"one more than ready", func(*base) {}, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: 6}, errNotEnoughUnits},
		{"units already away are not ready", func(b *base) { b.Units = unitCounts{Ready: 1, Away: 4} }, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: 2}, errNotEnoughUnits},
		{"too many expeditions out", func(b *base) {
			b.Expeditions = []expedition{{ID: "a"}, {ID: "b"}}
		}, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: 1}, errTooManyExpeditions},
	}
	for _, tc := range rejections {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := freshBase(t)
			tc.setup(&b)
			before := cloneBase(b)
			next, _, err := dispatch(b, tc.req, at(0), rules)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(next, before) {
				t.Fatal("a rejected command must leave the base unchanged")
			}
		})
	}

	t.Run("all ready units may go", func(t *testing.T) {
		b, _ := freshBase(t)
		next, _, err := dispatch(b, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: b.Units.Ready}, at(0), rules)
		if err != nil || next.Units.Ready != 0 {
			t.Fatalf("err = %v, ready = %d", err, next.Units.Ready)
		}
	})
}

// marching returns a base with one expedition of 3 units sent to (1, 2) at t0.
func marching(t *testing.T) (base, expedition, tuning) {
	t.Helper()
	b, rules := freshBase(t)
	b, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: 1, Y: 2, Units: 3}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	return b, exp, rules
}

func TestArrive(t *testing.T) {
	due := func(exp expedition) time.Time { return time.Unix(exp.ArriveUnix, 0) }

	t.Run("gathers what the units can carry and turns round", func(t *testing.T) {
		b, exp, rules := marching(t)
		tl := newTile(1, 2, rules)
		next, nextTile, arrived, ok := arrive(b, "e1", exp.Revision, tl, due(exp), 1, rules)
		if !ok {
			t.Fatal("arrival was not applied")
		}
		carry := 3 * rules.CarryPerUnit
		if arrived.Cargo != carry || arrived.Resource != tl.Resource || arrived.Phase != phaseReturning {
			t.Fatalf("expedition = %+v", arrived)
		}
		if nextTile.Stock != tl.Stock-carry || nextTile.Revision != tl.Revision+1 {
			t.Fatalf("tile = %+v", nextTile)
		}
		if want := exp.ArriveUnix + marchSeconds(0, 0, 1, 2, rules); arrived.HomeUnix != want {
			t.Fatalf("home at %d, want %d", arrived.HomeUnix, want)
		}
		if arrived.Revision != exp.Revision+1 || next.Revision != b.Revision+1 {
			t.Fatalf("revisions: expedition %d, base %d", arrived.Revision, next.Revision)
		}
		if !reflect.DeepEqual(next.Expeditions[0], arrived) {
			t.Fatal("the base must hold the updated expedition")
		}
		if b.Expeditions[0].Phase != phaseMarching {
			t.Fatal("arrive modified the base it was given")
		}
	})

	t.Run("a nearly empty tile limits the cargo", func(t *testing.T) {
		b, exp, rules := marching(t)
		tl := newTile(1, 2, rules)
		tl.Stock = 7
		_, nextTile, arrived, ok := arrive(b, "e1", exp.Revision, tl, due(exp), 1, rules)
		if !ok || arrived.Cargo != 7 || nextTile.Stock != 0 {
			t.Fatalf("ok=%v cargo=%d stock=%d", ok, arrived.Cargo, nextTile.Stock)
		}
	})

	t.Run("an empty tile gives nothing but the party still returns", func(t *testing.T) {
		b, exp, rules := marching(t)
		tl := newTile(1, 2, rules)
		tl.Stock = 0
		_, nextTile, arrived, ok := arrive(b, "e1", exp.Revision, tl, due(exp), 1, rules)
		if !ok || arrived.Cargo != 0 || arrived.Phase != phaseReturning || nextTile.Stock != 0 {
			t.Fatalf("ok=%v expedition=%+v", ok, arrived)
		}
	})

	t.Run("two parties never gather more than the tile held", func(t *testing.T) {
		b, exp, rules := marching(t)
		tl := newTile(1, 2, rules)
		tl.Stock = 40_000 // 3 units carry 30000
		b2, tl2, first, _ := arrive(b, "e1", exp.Revision, tl, due(exp), 1, rules)
		// A second expedition arrives at the same tile afterwards.
		b2.Expeditions = append(b2.Expeditions, expedition{ID: "e2", Phase: phaseMarching, Units: 3, X: 1, Y: 2, Revision: 1})
		_, tl3, second, ok := arrive(b2, "e2", 1, tl2, due(exp), 1, rules)
		if !ok {
			t.Fatal("second arrival not applied")
		}
		if first.Cargo+second.Cargo != 40_000 || tl3.Stock != 0 {
			t.Fatalf("gathered %d + %d from a tile of 40000, %d left", first.Cargo, second.Cargo, tl3.Stock)
		}
	})

	stale := []struct {
		name string
		do   func(b base, exp expedition) (string, int64)
	}{
		{"wrong revision", func(b base, exp expedition) (string, int64) { return "e1", exp.Revision + 1 }},
		{"unknown expedition", func(b base, exp expedition) (string, int64) { return "nope", exp.Revision }},
	}
	for _, tc := range stale {
		t.Run("stale: "+tc.name, func(t *testing.T) {
			b, exp, rules := marching(t)
			tl := newTile(1, 2, rules)
			id, rev := tc.do(b, exp)
			next, nextTile, _, ok := arrive(b, id, rev, tl, due(exp), 1, rules)
			if ok || !reflect.DeepEqual(next, b) || nextTile != tl {
				t.Fatal("a stale arrival must change nothing")
			}
		})
	}

	t.Run("stale: applying the same arrival twice", func(t *testing.T) {
		b, exp, rules := marching(t)
		tl := newTile(1, 2, rules)
		b1, tl1, _, ok := arrive(b, "e1", exp.Revision, tl, due(exp), 1, rules)
		if !ok {
			t.Fatal("first arrival not applied")
		}
		b2, tl2, _, ok := arrive(b1, "e1", exp.Revision, tl1, due(exp), 1, rules)
		if ok || !reflect.DeepEqual(b2, b1) || tl2 != tl1 {
			t.Fatal("the second application must change nothing (I8)")
		}
	})
}

func TestRecall(t *testing.T) {
	t.Run("turns a marching expedition round after as long as it has marched", func(t *testing.T) {
		b, exp, rules := marching(t)
		next, recalled, err := recall(b, recallRequest{RequestID: "r1", ExpeditionID: "e1"}, at(5), rules)
		if err != nil {
			t.Fatal(err)
		}
		if recalled.Phase != phaseReturning || recalled.Cargo != 0 || recalled.HomeUnix != t0+5+5 || recalled.Revision != exp.Revision+1 {
			t.Fatalf("recalled = %+v", recalled)
		}
		if !reflect.DeepEqual(next.Expeditions[0], recalled) || b.Expeditions[0].Phase != phaseMarching {
			t.Fatal("recall must update a copy")
		}
	})

	t.Run("an immediate recall still takes a second", func(t *testing.T) {
		b, _, rules := marching(t)
		_, recalled, err := recall(b, recallRequest{RequestID: "r1", ExpeditionID: "e1"}, at(0), rules)
		if err != nil || recalled.HomeUnix != t0+1 {
			t.Fatalf("err=%v home=%d", err, recalled.HomeUnix)
		}
	})

	t.Run("not recallable from the arrival time on", func(t *testing.T) {
		b, exp, rules := marching(t)
		arrive := exp.ArriveUnix - t0
		if _, _, err := recall(b, recallRequest{ExpeditionID: "e1"}, at(arrive-1), rules); err != nil {
			t.Fatalf("one second before arrival: %v", err)
		}
		for _, sec := range []int64{arrive, arrive + 1, arrive + 1000} {
			before := cloneBase(b)
			next, _, err := recall(b, recallRequest{ExpeditionID: "e1"}, at(sec), rules)
			if !errors.Is(err, errNotRecallable) || !reflect.DeepEqual(next, before) {
				t.Fatalf("at +%d: err = %v", sec, err)
			}
		}
	})

	t.Run("not recallable twice, and unknown expeditions are rejected", func(t *testing.T) {
		b, _, rules := marching(t)
		once, _, _ := recall(b, recallRequest{ExpeditionID: "e1"}, at(2), rules)
		if _, _, err := recall(once, recallRequest{ExpeditionID: "e1"}, at(3), rules); !errors.Is(err, errNotRecallable) {
			t.Fatalf("second recall: %v", err)
		}
		if _, _, err := recall(b, recallRequest{ExpeditionID: "nope"}, at(2), rules); !errors.Is(err, errExpeditionNotFound) {
			t.Fatalf("unknown id: %v", err)
		}
	})
}

// The point of revisions (I6): a recall makes the arrival that was already scheduled
// do nothing, with no need to delete it.
func TestRecallMakesTheScheduledArrivalStale(t *testing.T) {
	b, exp, rules := marching(t)
	recalledBase, _, err := recall(b, recallRequest{ExpeditionID: "e1"}, at(2), rules)
	if err != nil {
		t.Fatal(err)
	}
	tl := newTile(1, 2, rules)
	next, nextTile, _, ok := arrive(recalledBase, "e1", exp.Revision, tl, time.Unix(exp.ArriveUnix, 0), 1, rules)
	if ok || !reflect.DeepEqual(next, recalledBase) || nextTile != tl {
		t.Fatal("the stale arrival must change neither the base nor the tile")
	}
}

func TestFinishReturn(t *testing.T) {
	arrived := func(t *testing.T) (base, expedition, tuning, int64) {
		t.Helper()
		b, exp, rules := marching(t)
		total := b.Units.Ready + b.Units.Away
		b, _, ex, ok := arrive(b, "e1", exp.Revision, newTile(1, 2, rules), time.Unix(exp.ArriveUnix, 0), 1, rules)
		if !ok {
			t.Fatal("arrival not applied")
		}
		return b, ex, rules, total
	}

	t.Run("credits the cargo, frees the units, and removes the expedition", func(t *testing.T) {
		b, ex, _, total := arrived(t)
		next, returned, ok := finishReturn(b, "e1", ex.Revision, at(100_000), defaultTuning())
		if !ok {
			t.Fatal("return not applied")
		}
		if got, want := next.Balances[ex.Resource], b.Balances[ex.Resource]+ex.Cargo; got != want {
			t.Fatalf("%s = %d, want %d", ex.Resource, got, want)
		}
		if len(next.Expeditions) != 0 || next.Units.Away != 0 || returned.ID != "e1" {
			t.Fatalf("after return: %s", describeBase(next))
		}
		unitsAccountedFor(t, next, total)
		if next.Revision != b.Revision+1 || len(b.Expeditions) != 1 {
			t.Fatal("finishReturn must work on a copy and bump the revision")
		}
	})

	t.Run("applying the same return twice credits once", func(t *testing.T) {
		b, ex, _, _ := arrived(t)
		once, _, _ := finishReturn(b, "e1", ex.Revision, at(100_000), defaultTuning())
		twice, _, ok := finishReturn(once, "e1", ex.Revision, at(100_000), defaultTuning())
		if ok || !reflect.DeepEqual(twice, once) {
			t.Fatal("the second application must change nothing (I8)")
		}
	})

	t.Run("stale revision and wrong phase change nothing", func(t *testing.T) {
		b, ex, _, _ := arrived(t)
		if next, _, ok := finishReturn(b, "e1", ex.Revision-1, at(100_000), defaultTuning()); ok || !reflect.DeepEqual(next, b) {
			t.Fatal("a stale return must change nothing")
		}
		marchingBase, exp, _ := marching(t)
		if next, _, ok := finishReturn(marchingBase, "e1", exp.Revision, at(100_000), defaultTuning()); ok || !reflect.DeepEqual(next, marchingBase) {
			t.Fatal("an expedition that is still marching cannot be finished")
		}
	})

	t.Run("a recalled expedition brings its units home and credits nothing", func(t *testing.T) {
		b, _, rules := marching(t)
		total := b.Units.Ready + b.Units.Away
		recalled, exp, err := recall(b, recallRequest{ExpeditionID: "e1"}, at(2), rules)
		if err != nil {
			t.Fatal(err)
		}
		next, _, ok := finishReturn(recalled, "e1", exp.Revision, at(100_000), defaultTuning())
		if !ok || !reflect.DeepEqual(next.Balances, recalled.Balances) {
			t.Fatalf("ok=%v balances %v -> %v", ok, recalled.Balances, next.Balances)
		}
		unitsAccountedFor(t, next, total)
		if next.Units.Ready != total {
			t.Fatalf("ready = %d, want all %d home", next.Units.Ready, total)
		}
	})
}

// A whole round trip with production running in the middle: units are conserved at
// every step, and the cargo is credited exactly once.
func TestExpeditionRoundTrip(t *testing.T) {
	b, rules := freshBase(t)
	total := b.Units.Ready
	b, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: 1, Y: 2, Units: 2}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	unitsAccountedFor(t, b, total)

	// The worker advances the base to the due time before applying each step (I7).
	arriveAt := time.Unix(exp.ArriveUnix, 0)
	b, tl, ex, ok := arrive(advance(b, arriveAt, rules), "e1", exp.Revision, newTile(1, 2, rules), arriveAt, 1, rules)
	if !ok {
		t.Fatal("arrival not applied")
	}
	unitsAccountedFor(t, b, total)

	homeAt := time.Unix(ex.HomeUnix, 0)
	atHome := advance(b, homeAt, rules)
	b, _, ok = finishReturn(atHome, "e1", ex.Revision, at(100_000), defaultTuning())
	if !ok {
		t.Fatal("return not applied")
	}
	unitsAccountedFor(t, b, total)
	if got, want := b.Balances[ex.Resource], atHome.Balances[ex.Resource]+ex.Cargo; got != want {
		t.Fatalf("%s = %d, want exactly %d (the base at home plus the cargo, once)", ex.Resource, got, want)
	}
	if tl.Stock != rules.TileStock-ex.Cargo {
		t.Fatalf("tile stock = %d", tl.Stock)
	}
	if b.Units.Ready != total || len(b.Expeditions) != 0 {
		t.Fatalf("end state: %s", describeBase(b))
	}
}

// fightBase returns a base with n ready units and the given owned heroes.
func fightBase(t *testing.T, units int64, heroes map[string]heroState) (base, tuning) {
	t.Helper()
	b, rules := freshBase(t)
	b.Units.Ready = units
	if heroes != nil {
		b.Heroes = heroes
	}
	return b, rules
}

// sendAndArrive dispatches to (x, y) and applies the arrival with the given seed and tile.
func sendAndArrive(t *testing.T, b base, rules tuning, x, y int, units int64, heroID string, tl tile, seed int64) (base, tile, expedition) {
	t.Helper()
	sent, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: x, Y: y, Units: units, HeroID: heroID}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Unix(exp.ArriveUnix, 0)
	next, nextTile, arrived, ok := arrive(advance(sent, due, rules), "e1", exp.Revision, tl, due, seed, rules)
	if !ok {
		t.Fatal("arrival not applied")
	}
	return next, nextTile, arrived
}

func TestArriveAtAGuardedTile(t *testing.T) {
	rules := defaultTuning()
	// (2,2) is the nearest guarded distance; its guardian is fixed by position.
	enemy, guarded := guardianFor(2, 2, rules)
	if !guarded {
		t.Fatal("test needs a guarded tile")
	}

	t.Run("a win takes the loot, gathers, and holds the guardian down", func(t *testing.T) {
		b, _ := fightBase(t, 12, nil)
		next, nextTile, exp := sendAndArrive(t, b, rules, 2, 2, 12, "", newTile(2, 2, rules), 3)
		if exp.Outcome != outcomeVictory || exp.EnemyID != enemy.ID {
			t.Fatalf("expedition = %+v", exp)
		}
		if !reflect.DeepEqual(exp.Loot, enemy.Loot) {
			t.Fatalf("loot = %v, want %v", exp.Loot, enemy.Loot)
		}
		due := exp.ArriveUnix
		if nextTile.GuardianDownUntilUnix != due+rules.GuardianRespawnSeconds {
			t.Fatalf("guardian down until %d, want %d", nextTile.GuardianDownUntilUnix, due+rules.GuardianRespawnSeconds)
		}
		survivors := exp.Units - exp.Dead - exp.Wounded
		if exp.Cargo != min(rules.TileStock, survivors*rules.CarryPerUnit) {
			t.Fatalf("cargo = %d for %d survivors", exp.Cargo, survivors)
		}
		if nextTile.Stock != rules.TileStock-exp.Cargo || next.Expeditions[0].Phase != phaseReturning {
			t.Fatalf("tile %+v", nextTile)
		}
	})

	t.Run("a defeat gathers nothing, takes no loot, and leaves the tile alone", func(t *testing.T) {
		bigTile := newTile(9, 9, rules) // a tier 3 guardian
		b, _ := fightBase(t, 10, nil)
		_, nextTile, exp := sendAndArrive(t, b, rules, 9, 9, 10, "", bigTile, 3)
		if exp.Outcome != outcomeDefeat || exp.Cargo != 0 || exp.Loot != nil || exp.Resource != "" {
			t.Fatalf("expedition = %+v", exp)
		}
		if nextTile != bigTile {
			t.Fatalf("a defeat must not change the tile: %+v", nextTile)
		}
		if lost := exp.Dead + exp.Wounded; lost < 5 || lost > exp.Units {
			t.Fatalf("lost %d of %d in a defeat", lost, exp.Units)
		}
		if exp.Phase != phaseReturning || exp.HomeUnix <= exp.ArriveUnix {
			t.Fatal("a beaten party still marches home")
		}
	})

	t.Run("a guardian that is down leaves the tile open, until exactly its time is up", func(t *testing.T) {
		b, _ := fightBase(t, 5, nil)
		sent, exp, _ := dispatch(b, dispatchRequest{RequestID: "e1", X: 2, Y: 2, Units: 5}, at(0), rules)
		due := time.Unix(exp.ArriveUnix, 0)
		adv := advance(sent, due, rules)

		down := newTile(2, 2, rules)
		down.GuardianDownUntilUnix = exp.ArriveUnix + 1
		_, _, open, _ := arrive(adv, "e1", exp.Revision, down, due, 1, rules)
		if open.Outcome != outcomeUnopposed || open.Dead != 0 || open.Wounded != 0 || open.Loot != nil {
			t.Fatalf("one second before it returns: %+v", open)
		}

		back := newTile(2, 2, rules)
		back.GuardianDownUntilUnix = exp.ArriveUnix // it is back at exactly this second
		_, _, fought, _ := arrive(adv, "e1", exp.Revision, back, due, 1, rules)
		if fought.Outcome == outcomeUnopposed {
			t.Fatal("at the second it returns, the guardian is back and the party fights")
		}
	})

	t.Run("the same seed gives the same fight, a different one may not", func(t *testing.T) {
		b, _ := fightBase(t, 5, nil)
		_, _, a := sendAndArrive(t, b, rules, 2, 2, 5, "", newTile(2, 2, rules), 11)
		_, _, c := sendAndArrive(t, b, rules, 2, 2, 5, "", newTile(2, 2, rules), 11)
		if !reflect.DeepEqual(a, c) {
			t.Fatal("seed 11 gave two different fights")
		}
	})
}

func TestHeroesOnExpeditions(t *testing.T) {
	rules := defaultTuning()
	owned := func() map[string]heroState {
		return map[string]heroState{
			"trapper": {Level: 1, Status: heroIdle}, // a ranger
			"orderly": {Level: 1, Status: heroIdle},
			"hurt":    {Level: 1, Status: heroWounded, WoundedUntilUnix: t0 + 9999},
			"abroad":  {Level: 1, Status: heroAway},
		}
	}

	t.Run("dispatch sends the hero away", func(t *testing.T) {
		b, _ := fightBase(t, 5, owned())
		next, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: 1, Y: 1, Units: 3, HeroID: "trapper"}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if exp.HeroID != "trapper" || next.Heroes["trapper"].Status != heroAway {
			t.Fatalf("expedition %+v, hero %+v", exp, next.Heroes["trapper"])
		}
		if b.Heroes["trapper"].Status != heroIdle {
			t.Fatal("dispatch modified the base it was given")
		}
	})

	t.Run("a hero that is away, wounded, or not owned cannot lead", func(t *testing.T) {
		for id, want := range map[string]error{"abroad": errHeroBusy, "hurt": errHeroBusy, "warlord": errHeroNotOwned, "nobody": errHeroNotOwned} {
			b, _ := fightBase(t, 5, owned())
			before := cloneBase(b)
			next, _, err := dispatch(b, dispatchRequest{RequestID: "e1", X: 1, Y: 1, Units: 3, HeroID: id}, at(0), rules)
			if !errors.Is(err, want) || !reflect.DeepEqual(next, before) {
				t.Fatalf("hero %q: err = %v, want %v", id, err, want)
			}
		}
	})

	t.Run("a ranger carries its class bonus more", func(t *testing.T) {
		b, _ := fightBase(t, 5, owned())
		_, _, plain := sendAndArrive(t, b, rules, 1, 2, 3, "", newTile(1, 2, rules), 1)
		_, _, ranger := sendAndArrive(t, b, rules, 1, 2, 3, "trapper", newTile(1, 2, rules), 1)
		want := plain.Cargo * (100 + rules.Classes[classRanger].GatherBonusPct) / 100
		if ranger.Cargo != want {
			t.Fatalf("ranger carried %d, want %d (plain %d)", ranger.Cargo, want, plain.Cargo)
		}
		_, _, medic := sendAndArrive(t, b, rules, 1, 2, 3, "orderly", newTile(1, 2, rules), 1)
		if medic.Cargo != plain.Cargo {
			t.Fatalf("a medic has no carry bonus, but carried %d vs %d", medic.Cargo, plain.Cargo)
		}
	})

	t.Run("a hero comes home idle after a win, and wounded for a while after a defeat", func(t *testing.T) {
		// Win: a strong party at a guarded tile.
		b, _ := fightBase(t, 15, map[string]heroState{"trapper": {Level: 1, Status: heroIdle}})
		won, _, wexp := sendAndArrive(t, b, rules, 2, 2, 15, "trapper", newTile(2, 2, rules), 3)
		if wexp.Outcome != outcomeVictory || wexp.HeroWounded {
			t.Fatalf("expected a clean win: %+v", wexp)
		}
		home := time.Unix(wexp.HomeUnix, 0)
		afterWin, _, ok := finishReturn(advance(won, home, rules), "e1", wexp.Revision, home, rules)
		if !ok || afterWin.Heroes["trapper"].Status != heroIdle {
			t.Fatalf("after a win: %+v", afterWin.Heroes["trapper"])
		}

		// Defeat: a small party at a tier 3 tile.
		weak, _ := fightBase(t, 1, map[string]heroState{"trapper": {Level: 1, Status: heroIdle}})
		lost, _, lexp := sendAndArrive(t, weak, rules, 9, 9, 1, "trapper", newTile(9, 9, rules), 3)
		if lexp.Outcome != outcomeDefeat || !lexp.HeroWounded {
			t.Fatalf("expected a defeat that wounds the hero: %+v", lexp)
		}
		lhome := time.Unix(lexp.HomeUnix, 0)
		afterLoss, _, ok := finishReturn(advance(lost, lhome, rules), "e1", lexp.Revision, lhome, rules)
		h := afterLoss.Heroes["trapper"]
		if !ok || h.Status != heroWounded || h.WoundedUntilUnix != lexp.HomeUnix+rules.HeroWoundSeconds {
			t.Fatalf("after a defeat: %+v, want wounded until %d", h, lexp.HomeUnix+rules.HeroWoundSeconds)
		}
		// And the hero is back once the time is up.
		back := advance(afterLoss, time.Unix(h.WoundedUntilUnix, 0), rules)
		if back.Heroes["trapper"].Status != heroIdle {
			t.Fatal("the wounded hero did not recover")
		}
	})

	t.Run("a recalled hero comes home idle and unharmed", func(t *testing.T) {
		b, _ := fightBase(t, 5, owned())
		sent, exp, _ := dispatch(b, dispatchRequest{RequestID: "e1", X: 3, Y: 3, Units: 3, HeroID: "trapper"}, at(0), rules)
		recalled, rexp, err := recall(sent, recallRequest{ExpeditionID: "e1"}, at(5), rules)
		if err != nil {
			t.Fatal(err)
		}
		_ = exp
		home := time.Unix(rexp.HomeUnix, 0)
		done, _, ok := finishReturn(advance(recalled, home, rules), "e1", rexp.Revision, home, rules)
		if !ok || done.Heroes["trapper"].Status != heroIdle {
			t.Fatalf("hero after recall: %+v", done.Heroes["trapper"])
		}
	})
}

// Units are never made or lost except by fighting: ready + away + wounded + dead is
// always what the player started with, through every kind of round trip.
func TestUnitsAreConservedThroughFights(t *testing.T) {
	rules := defaultTuning()
	for _, tc := range []struct {
		name  string
		x, y  int
		units int64
		hero  string
	}{
		{"unguarded", 1, 2, 5, ""},
		{"won", 2, 2, 12, ""},
		{"lost", 9, 9, 10, ""},
		{"lost with a medic", 9, 9, 10, "orderly"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := fightBase(t, tc.units, map[string]heroState{"orderly": {Level: 1, Status: heroIdle}})
			total := b.Units.Ready
			sent, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: tc.x, Y: tc.y, Units: tc.units, HeroID: tc.hero}, at(0), rules)
			if err != nil {
				t.Fatal(err)
			}
			unitsAccountedFor(t, sent, total)

			due := time.Unix(exp.ArriveUnix, 0)
			arrivedBase, _, arrived, ok := arrive(advance(sent, due, rules), "e1", exp.Revision, newTile(tc.x, tc.y, rules), due, 5, rules)
			if !ok {
				t.Fatal("arrival not applied")
			}
			unitsAccountedFor(t, arrivedBase, total) // still away until they get home

			home := time.Unix(arrived.HomeUnix, 0)
			done, _, ok := finishReturn(advance(arrivedBase, home, rules), "e1", arrived.Revision, home, rules)
			if !ok {
				t.Fatal("return not applied")
			}
			if got := done.Units.Ready + done.Units.Away + done.Units.Wounded + arrived.Dead; got != total {
				t.Fatalf("ready %d + away %d + wounded %d + dead %d = %d, want %d", done.Units.Ready, done.Units.Away, done.Units.Wounded, arrived.Dead, got, total)
			}
			if done.Units.Away != 0 || done.Units.Wounded != arrived.Wounded || len(done.Expeditions) != 0 {
				t.Fatalf("after return: %s", describeBase(done))
			}
		})
	}
}

func TestReturnCreditsCargoAndLootOnce(t *testing.T) {
	rules := defaultTuning()
	b, _ := fightBase(t, 12, nil)
	arrivedBase, _, exp := sendAndArrive(t, b, rules, 2, 2, 12, "", newTile(2, 2, rules), 3)
	if exp.Outcome != outcomeVictory {
		t.Fatalf("test needs a win: %+v", exp)
	}
	home := time.Unix(exp.HomeUnix, 0)
	atHome := advance(arrivedBase, home, rules)
	done, _, ok := finishReturn(atHome, "e1", exp.Revision, home, rules)
	if !ok {
		t.Fatal("return not applied")
	}
	for res := range map[string]bool{resourceFood: true, resourceWood: true} {
		want := atHome.Balances[res] + exp.Loot[res]
		if res == exp.Resource {
			want += exp.Cargo
		}
		if done.Balances[res] != want {
			t.Fatalf("%s = %d, want %d (cargo %d, loot %v)", res, done.Balances[res], want, exp.Cargo, exp.Loot)
		}
	}
	again, _, ok := finishReturn(done, "e1", exp.Revision, home, rules)
	if ok || !reflect.DeepEqual(again, done) {
		t.Fatal("a second application must change nothing (I8)")
	}
}
