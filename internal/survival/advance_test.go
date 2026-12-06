package survival

import (
	"reflect"
	"testing"
)

func TestAdvanceResource(t *testing.T) {
	const unit = 1000
	tests := []struct {
		name                        string
		balance, rem, rate, limit   int64
		dt                          int64
		wantBal, wantRem, wantShort int64
	}{
		{"no time passes", 5 * unit, 7, 3600, 100 * unit, 0, 5 * unit, 7, 0},
		{"whole units: 3600 units/h for 1s is 1 unit", 0, 0, 3600 * unit, 100 * unit, 1, unit, 0, 0},
		{"fraction is carried", 0, 0, 1000, 100 * unit, 1, 0, 1000, 0},
		{"carry completes a unit", 0, 2600, 1000, 100 * unit, 1, 1, 0, 0},
		{"cap stops accrual", 90 * unit, 0, 3600 * unit, 100 * unit, 3600, 100 * unit, 0, 0},
		{"already at cap", 100 * unit, 5, 3600, 100 * unit, 60, 100 * unit, 0, 0},
		{"negative rate drains", 10 * unit, 0, -3600 * unit, 100 * unit, 5, 5 * unit, 0, 0},
		{"drains to exactly empty is not a shortage", 5 * unit, 0, -3600 * unit, 100 * unit, 5, 0, 0, 0},
		{"runs out partway: short for the rest", 5 * unit, 0, -3600 * unit, 100 * unit, 8, 0, 0, 3},
		{"empty and draining: short the whole time", 0, 0, -3600, 100 * unit, 10, 0, 0, 10},
		{"negative dt changes nothing", 5 * unit, 3, 3600, 100 * unit, -5, 5 * unit, 3, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bal, rem, short := advanceResource(tc.balance, tc.rem, tc.rate, tc.limit, tc.dt)
			if bal != tc.wantBal || rem != tc.wantRem || short != tc.wantShort {
				t.Fatalf("got (%d, %d, %d), want (%d, %d, %d)", bal, rem, short, tc.wantBal, tc.wantRem, tc.wantShort)
			}
		})
	}
}

func TestNetRatesAndCaps(t *testing.T) {
	b, rules := freshBase(t)
	rates := netRates(b, rules)
	// 1 farm makes 60000 food/h, 2 workers eat 40000 food/h; 1 mill makes 60000 wood/h.
	if rates[resourceFood] != 20_000 || rates[resourceWood] != 60_000 {
		t.Fatalf("rates = %v", rates)
	}
	if caps := storageCaps(b, rules); caps[resourceFood] != rules.BaseCap {
		t.Fatalf("caps = %v", caps)
	}
	b.Buildings[buildingStore] = 2
	if caps := storageCaps(b, rules); caps[resourceFood] != rules.BaseCap+2*rules.Buildings[buildingStore].CapBonus[resourceFood] {
		t.Fatalf("caps with stores = %v", caps)
	}
}

// TestAdvanceIsAdditive is the genre's central property (I2, I3): catching a base
// up in pieces gives exactly the result of catching it up once, including across a
// job completing, a rate change, a cap, and the stock running out.
func TestAdvanceIsAdditive(t *testing.T) {
	scenarios := map[string]func(*testing.T) (base, tuning){
		"plain production": func(t *testing.T) (base, tuning) { return freshBase(t) },
		"job completes mid-interval": func(t *testing.T) (base, tuning) {
			b, rules := freshBase(t)
			b, _, err := startBuild(b, startBuildRequest{RequestID: "j1", Building: buildingFarm}, at(0), rules)
			if err != nil {
				t.Fatal(err)
			}
			return b, rules
		},
		"two jobs finishing in different seconds": func(t *testing.T) (base, tuning) {
			b, rules := freshBase(t)
			var err error
			if b, _, err = startBuild(b, startBuildRequest{RequestID: "j1", Building: buildingMill}, at(0), rules); err != nil {
				t.Fatal(err)
			}
			if b, _, err = startBuild(b, startBuildRequest{RequestID: "j2", Building: buildingFarm}, at(0), rules); err != nil {
				t.Fatal(err)
			}
			return b, rules
		},
		"upkeep exhausts the food": func(t *testing.T) (base, tuning) {
			b, rules := freshBase(t)
			b.Workers = 20 // 400000 food/h of upkeep against 60000 of production
			return b, rules
		},
		"cap reached": func(t *testing.T) (base, tuning) {
			b, rules := freshBase(t)
			b.Balances[resourceWood] = rules.BaseCap - 5000
			return b, rules
		},
	}
	cuts := []int64{1, 7, 44, 45, 46, 59, 60, 61, 89, 90, 91, 600, 3599, 3600, 3601, 7200, 90_000}
	end := int64(200_000)
	for name, build := range scenarios {
		t.Run(name, func(t *testing.T) {
			b, rules := build(t)
			once := advance(b, at(end), rules)
			for _, cut := range cuts {
				twice := advance(advance(b, at(cut), rules), at(end), rules)
				if !reflect.DeepEqual(once, twice) {
					t.Fatalf("advancing via t+%d differs:\n once  %s\n twice %s", cut, describeBase(once), describeBase(twice))
				}
			}
			// Many small steps, too.
			stepped := b
			for s := int64(0); s <= end; s += 997 {
				stepped = advance(stepped, at(s), rules)
			}
			stepped = advance(stepped, at(end), rules)
			if !reflect.DeepEqual(once, stepped) {
				t.Fatalf("stepping differs:\n once    %s\n stepped %s", describeBase(once), describeBase(stepped))
			}
		})
	}
}

func TestAdvanceJobBoundaries(t *testing.T) {
	b, rules := freshBase(t)
	b, out, err := startBuild(b, startBuildRequest{RequestID: "j1", Building: buildingFarm}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	finish := out.FinishUnix - t0

	if got := advance(b, at(finish-1), rules); got.Buildings[buildingFarm] != 1 || len(got.Queue) != 1 {
		t.Fatalf("one second before: %s", describeBase(got))
	}
	if got := advance(b, at(finish), rules); got.Buildings[buildingFarm] != 2 || len(got.Queue) != 0 {
		t.Fatalf("at the finish: %s", describeBase(got))
	}
	if got := advance(b, at(finish+1), rules); got.Buildings[buildingFarm] != 2 || len(got.Queue) != 0 {
		t.Fatalf("one second after: %s", describeBase(got))
	}
}

// A completed building changes the rate for the time after it, not before.
func TestAdvanceCompletionAffectsOnlyLaterTime(t *testing.T) {
	b, rules := freshBase(t)
	b, out, _ := startBuild(b, startBuildRequest{RequestID: "j1", Building: buildingMill}, at(0), rules)
	finish := out.FinishUnix - t0

	before := advance(b, at(finish), rules).Balances[resourceWood]
	after := advance(b, at(finish+3600), rules).Balances[resourceWood]
	// One more hour with 2 mills instead of 1: +120000 wood, not +60000.
	if got := after - before; got != 120_000 {
		t.Fatalf("an hour after completion gained %d wood, want 120000", got)
	}
}

func TestAdvanceShortage(t *testing.T) {
	b, rules := freshBase(t)
	b.Workers = 20
	got := advance(b, at(3600), rules)
	if got.Balances[resourceFood] != 0 {
		t.Fatalf("food = %d, want 0", got.Balances[resourceFood])
	}
	if got.ShortageSecs <= 0 || got.ShortageSecs >= 3600 {
		t.Fatalf("shortage = %d, want part of the hour", got.ShortageSecs)
	}
	// Further time empty is all shortage.
	more := advance(got, at(3600+100), rules)
	if more.ShortageSecs != got.ShortageSecs+100 {
		t.Fatalf("shortage grew by %d, want 100", more.ShortageSecs-got.ShortageSecs)
	}
}

func TestAdvanceDoesNotMutateInputOrRewindTime(t *testing.T) {
	b, rules := freshBase(t)
	b, _, _ = startBuild(b, startBuildRequest{RequestID: "j1", Building: buildingFarm}, at(0), rules)
	snapshot := cloneBase(b)

	_ = advance(b, at(500), rules)
	if !reflect.DeepEqual(b, snapshot) {
		t.Fatal("advance modified the base it was given")
	}
	if got := advance(b, at(-100), rules); !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("advancing to an earlier time changed the base: %s", describeBase(got))
	}
}

func TestSimultaneousJobsResolveByJobID(t *testing.T) {
	b, rules := freshBase(t)
	b.Queue = []queueEntry{
		{JobID: "b", Target: buildingMill, FinishUnix: t0 + 10},
		{JobID: "a", Target: buildingFarm, FinishUnix: t0 + 10},
	}
	if i := nextFinished(b.Queue, t0+10); b.Queue[i].JobID != "a" {
		t.Fatalf("first = %q, want a (lowest job ID wins a tie)", b.Queue[i].JobID)
	}
	b.Queue[0], b.Queue[1] = b.Queue[1], b.Queue[0]
	if i := nextFinished(b.Queue, t0+10); b.Queue[i].JobID != "a" {
		t.Fatal("the order must not depend on queue position")
	}
	if i := nextFinished(b.Queue, t0+9); i != -1 {
		t.Fatalf("nothing is due yet, got %d", i)
	}
	_ = rules
}
