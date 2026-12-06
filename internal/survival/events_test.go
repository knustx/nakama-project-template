package survival

import (
	"reflect"
	"testing"
)

// A clean schedule for the arithmetic tests: every 100 seconds, starting at 20, for 30 seconds.
var calendar = eventRule{ID: "x", PeriodSeconds: 100, OffsetSeconds: 20, DurationSeconds: 30}

func TestEventActiveWindow(t *testing.T) {
	for _, tc := range []struct {
		t    int64
		want bool
	}{
		{19, false}, {20, true}, {49, true}, {50, false}, {119, false}, {120, true}, {149, true}, {150, false},
		{-80, true}, {-51, true}, {-50, false}, {-81, false}, // before the first start, going back in time
	} {
		if got := calendar.activeAt(tc.t); got != tc.want {
			t.Errorf("activeAt(%d) = %v, want %v", tc.t, got, tc.want)
		}
	}
	for _, tc := range []struct {
		t    int64
		want bool
	}{{20, true}, {120, true}, {-80, true}, {21, false}, {19, false}, {50, false}} {
		if got := calendar.startsAt(tc.t); got != tc.want {
			t.Errorf("startsAt(%d) = %v, want %v", tc.t, got, tc.want)
		}
	}
}

func TestEventValidity(t *testing.T) {
	for name, tc := range map[string]struct {
		e    eventRule
		want bool
	}{
		"ordinary":                   {calendar, true},
		"always on":                  {eventRule{PeriodSeconds: 10, DurationSeconds: 10}, true},
		"no period":                  {eventRule{DurationSeconds: 5}, false},
		"no duration":                {eventRule{PeriodSeconds: 10}, false},
		"longer than its own period": {eventRule{PeriodSeconds: 10, DurationSeconds: 11}, false},
		"negative period":            {eventRule{PeriodSeconds: -10, DurationSeconds: 5}, false},
	} {
		if got := tc.e.valid(); got != tc.want {
			t.Errorf("%s: valid = %v, want %v", name, got, tc.want)
		}
		if !tc.want && (tc.e.activeAt(5) || tc.e.startsAt(0)) {
			t.Errorf("%s: an invalid rule must never be active", name)
		}
	}
}

func TestEventNextChange(t *testing.T) {
	for _, tc := range []struct {
		t    int64
		want int64
	}{
		{0, 20},   // before the first start
		{19, 20},  // the second before it begins
		{20, 50},  // at a start: next is the end
		{49, 50},  // one second before the end
		{50, 120}, // at the end: next is the next start
		{119, 120},
		{120, 150},
		{-80, -50}, // the same before the epoch
	} {
		got, ok := calendar.nextChange(tc.t)
		if !ok || got != tc.want {
			t.Errorf("nextChange(%d) = (%d, %v), want %d", tc.t, got, ok, tc.want)
		}
		if got <= tc.t {
			t.Errorf("nextChange(%d) = %d is not after t", tc.t, got)
		}
	}
	always := eventRule{PeriodSeconds: 10, DurationSeconds: 10}
	if got, _ := always.nextChange(3); got != 10 {
		t.Errorf("an always-on rule changes only at its period: %d", got)
	}
	if _, ok := (eventRule{}).nextChange(0); ok {
		t.Error("an invalid rule never changes")
	}
}

func TestNextEventChangeIsTheEarliestOfAll(t *testing.T) {
	rules := defaultTuning()
	rules.Events = []eventRule{calendar, {ID: "y", PeriodSeconds: 70, OffsetSeconds: 5, DurationSeconds: 10}, {}}
	// Changes: x at 20,50,120,150..; y at 5,15,75,85,145...
	for _, tc := range []struct{ t, want int64 }{{0, 5}, {5, 15}, {15, 20}, {20, 50}, {50, 75}, {75, 85}, {85, 120}} {
		if got, ok := nextEventChange(tc.t, rules); !ok || got != tc.want {
			t.Errorf("nextEventChange(%d) = (%d, %v), want %d", tc.t, got, ok, tc.want)
		}
	}
	rules.Events = nil
	if _, ok := nextEventChange(0, rules); ok {
		t.Error("no events, no changes")
	}
}

func TestEventModifiersAdd(t *testing.T) {
	rules := defaultTuning()
	rules.Events = []eventRule{
		{PeriodSeconds: 100, DurationSeconds: 50, ProductionPct: 25},
		{PeriodSeconds: 100, DurationSeconds: 20, ProductionPct: 10, UpkeepPct: 100},
		{PeriodSeconds: 100, OffsetSeconds: 60, DurationSeconds: 10, UpkeepPct: 50},
	}
	for _, tc := range []struct{ t, prod, upkeep int64 }{
		{10, 35, 100}, // the first two overlap
		{30, 25, 0},
		{65, 0, 50},
		{90, 0, 0},
	} {
		if p, u := eventModifiers(tc.t, rules); p != tc.prod || u != tc.upkeep {
			t.Errorf("eventModifiers(%d) = (%d, %d), want (%d, %d)", tc.t, p, u, tc.prod, tc.upkeep)
		}
	}
}

func TestEventTimeline(t *testing.T) {
	rules := defaultTuning()
	rules.Events = []eventRule{calendar, {ID: "never", PeriodSeconds: 0}}
	got := eventTimeline(30, 200, rules) // x is active now (20..50); next starts at 120, 220
	want := []eventWindow{
		{ID: "x", StartUnix: 20, EndUnix: 50, Active: true},
		{ID: "x", StartUnix: 120, EndUnix: 150},
		{ID: "x", StartUnix: 220, EndUnix: 250},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("timeline = %+v\nwant     %+v", got, want)
	}
	if got := eventTimeline(50, 0, rules); len(got) != 0 {
		t.Fatalf("at the exact end of an event, with no horizon, nothing is active or coming: %+v", got)
	}
	if got := eventTimeline(50, 69, rules); len(got) != 0 {
		t.Fatalf("an event 70 seconds away is outside a 69 second horizon: %+v", got)
	}
	if got := eventTimeline(50, 70, rules); len(got) != 1 || got[0].StartUnix != 120 {
		t.Fatalf("an event exactly at the horizon is inside it: %+v", got)
	}
}

func TestRatesAtAppliesTheActiveEvents(t *testing.T) {
	b, rules := freshBase(t)
	plain := netRates(b, rules)
	rules.Events = []eventRule{{ID: "e", PeriodSeconds: 1000, OffsetSeconds: 0, DurationSeconds: 500, ProductionPct: 50, UpkeepPct: 100}}

	during, after := ratesAt(b, rules, 100), ratesAt(b, rules, 600)
	if !reflect.DeepEqual(after, plain) {
		t.Fatalf("outside an event the rates are the plain ones: %v vs %v", after, plain)
	}
	upkeep := rules.UpkeepPerWorker * b.Workers
	// The food building makes 60000/h: +50%, and upkeep doubles.
	if want := 60_000*150/100 - 2*upkeep; during[resourceFood] != want {
		t.Fatalf("food during = %d, want %d", during[resourceFood], want)
	}
	if want := 60_000 * 150 / 100; during[resourceWood] != int64(want) {
		t.Fatalf("wood during = %d, want %d", during[resourceWood], want)
	}
}

// eventBase is a base under a rule set of one event, with its own shield down.
func eventBase(t *testing.T, events ...eventRule) (base, tuning) {
	t.Helper()
	b, rules := freshBase(t)
	b.ProtectedUntilUnix = 0
	rules.Events = events
	return b, rules
}

func TestEventsChangeWhatAdvanceProduces(t *testing.T) {
	// A blizzard for one hour, starting 10 minutes in: upkeep triples (+200%).
	b, rules := eventBase(t, eventRule{ID: "storm", PeriodSeconds: 100_000, OffsetSeconds: t0 + 600, DurationSeconds: 3600, UpkeepPct: 200})
	quiet := rules
	quiet.Events = nil

	storm, calm := advance(b, at(7200), rules), advance(b, at(7200), quiet)
	extraUpkeep := 2 * rules.UpkeepPerWorker * b.Workers // per hour, for the one hour it lasted
	if got := calm.Balances[resourceFood] - storm.Balances[resourceFood]; got != extraUpkeep {
		t.Fatalf("the blizzard cost %d food, want exactly %d", got, extraUpkeep)
	}
	if storm.Balances[resourceWood] != calm.Balances[resourceWood] {
		t.Fatal("a blizzard that only changes upkeep must not touch wood")
	}
}

// The calendar is absolute, so advancing in one step or in many must split at the same
// points and give the same base (I3). This cuts at every boundary and just either side of it.
func TestEventsKeepAdvanceAdditive(t *testing.T) {
	events := []eventRule{
		{ID: "storm", PeriodSeconds: 4000, OffsetSeconds: t0 + 500, DurationSeconds: 900, UpkeepPct: 150},
		{ID: "thaw", PeriodSeconds: 6000, OffsetSeconds: t0 + 100, DurationSeconds: 1200, ProductionPct: 30},
		{ID: "raiders", PeriodSeconds: 9000, OffsetSeconds: t0 + 2000, DurationSeconds: 100, WaveEnemyID: "scavengers"},
	}
	b, rules := eventBase(t, events...)
	var err error
	if b, _, err = train(b, trainRequest{RequestID: "t", Quantity: 4}, at(0), rules); err != nil {
		t.Fatal(err)
	}
	end := int64(40_000)
	once := advance(b, at(end), rules)

	cuts := []int64{1}
	for _, e := range events {
		for k := int64(0); k < 6; k++ {
			start := e.OffsetSeconds - t0 + k*e.PeriodSeconds
			cuts = append(cuts, start-1, start, start+1, start+e.DurationSeconds-1, start+e.DurationSeconds, start+e.DurationSeconds+1)
		}
	}
	for _, cut := range cuts {
		if cut <= 0 || cut >= end {
			continue
		}
		if twice := advance(advance(b, at(cut), rules), at(end), rules); !reflect.DeepEqual(once, twice) {
			t.Fatalf("advancing via t+%d differs:\n once  %s\n twice %s", cut, describeBase(once), describeBase(twice))
		}
	}
	stepped := b
	for s := int64(0); s <= end; s += 777 {
		stepped = advance(stepped, at(s), rules)
	}
	if stepped = advance(stepped, at(end), rules); !reflect.DeepEqual(once, stepped) {
		t.Fatalf("stepping differs:\n once    %s\n stepped %s", describeBase(once), describeBase(stepped))
	}
	if len(once.Reports) == 0 {
		t.Fatal("the scenario should have included a wave that left a report")
	}
}

func TestEveryWaveHitsOnceWhateverTheCuts(t *testing.T) {
	wave := eventRule{ID: "raiders", PeriodSeconds: 1000, OffsetSeconds: t0 + 100, DurationSeconds: 50, WaveEnemyID: "scavengers"}
	b, rules := eventBase(t, wave)
	b.Units.Ready = 0 // nothing to stop them
	b.Balances[resourceFood], b.Balances[resourceWood] = 5000*unitMilli, 5000*unitMilli

	// Four waves fall in the first 3500 seconds (at 100, 1100, 2100, 3100).
	count := func(b base) int {
		n := 0
		for _, r := range b.Reports {
			if r.AttackerID == "wave:raiders" {
				n++
			}
		}
		return n
	}
	whole := advance(b, at(3500), rules)
	pieces := b
	for s := int64(0); s <= 3500; s += 333 {
		pieces = advance(pieces, at(s), rules)
	}
	pieces = advance(pieces, at(3500), rules)
	if count(whole) == 0 || count(whole) != count(pieces) {
		t.Fatalf("waves applied: %d in one step, %d in pieces", count(whole), count(pieces))
	}
	// A cut exactly at a wave's start must not apply it twice.
	exact := advance(advance(b, at(100), rules), at(3500), rules)
	if count(exact) != count(whole) {
		t.Fatalf("a cut at the start of a wave changed how many hit: %d vs %d", count(exact), count(whole))
	}
}

func TestAWaveAttacksOnlyAnUnshieldedBase(t *testing.T) {
	wave := eventRule{ID: "raiders", PeriodSeconds: 100_000, OffsetSeconds: t0 + 100, DurationSeconds: 50, WaveEnemyID: "scavengers"}

	t.Run("a shield that is up at the start turns it away, and only reports it", func(t *testing.T) {
		b, rules := eventBase(t, wave)
		b.ProtectedUntilUnix = t0 + 101
		b.Units.Ready = 0
		got := applyWave(b, wave, t0+100, rules)
		if got.Units != b.Units || !reflect.DeepEqual(got.Balances, b.Balances) || got.ProtectedUntilUnix != b.ProtectedUntilUnix {
			t.Fatal("a shielded base must lose nothing")
		}
		if r := got.Reports[len(got.Reports)-1]; r.Outcome != reportBlocked || r.AttackerID != "wave:raiders" {
			t.Fatalf("report = %+v", r)
		}
	})
	t.Run("a shield that ends exactly at the start is down (I13)", func(t *testing.T) {
		b, rules := eventBase(t, wave)
		b.ProtectedUntilUnix = t0 + 100
		b.Units.Ready = 0
		if r := applyWave(b, wave, t0+100, rules).Reports[0]; r.Outcome == reportBlocked {
			t.Fatal("the shield ended at the second the wave started, so it must not block it")
		}
	})
}

func TestAWaveAgainstAWeakAndAStrongGarrison(t *testing.T) {
	wave := eventRule{ID: "raiders", PeriodSeconds: 100_000, OffsetSeconds: t0 + 100, DurationSeconds: 50, WaveEnemyID: "scavengers"}
	at100 := t0 + 100

	t.Run("an undefended base is raided: loot above the vault, shielded after", func(t *testing.T) {
		b, rules := eventBase(t, wave)
		b.Units.Ready = 0
		b.Balances = map[string]int64{resourceFood: 1000 * unitMilli, resourceWood: 1000 * unitMilli}
		got := applyWave(b, wave, at100, rules)
		vault := rules.VaultProtected[resourceFood]
		r := got.Reports[0]
		if r.Outcome != reportRaided {
			t.Fatalf("report = %+v", r)
		}
		if want := (1000*unitMilli - vault) * rules.LootPct / 100; got.Balances[resourceFood] != 1000*unitMilli-want || r.Looted[resourceFood] != want {
			t.Fatalf("food %d, looted %v, want to lose %d", got.Balances[resourceFood], r.Looted, want)
		}
		if got.ProtectedUntilUnix != at100+rules.HitProtectionSeconds {
			t.Fatalf("shield until +%d", got.ProtectedUntilUnix-t0)
		}
		if b.Balances[resourceFood] != 1000*unitMilli || len(b.Reports) != 0 {
			t.Fatal("applyWave modified its input")
		}
	})

	t.Run("a strong garrison holds, loses little, and keeps its goods and its lack of a shield", func(t *testing.T) {
		b, rules := eventBase(t, wave)
		b.Units.Ready = 60
		before := b.Balances
		got := applyWave(b, wave, at100, rules)
		r := got.Reports[0]
		if r.Outcome != reportDefended || r.Looted != nil || !reflect.DeepEqual(got.Balances, before) {
			t.Fatalf("report = %+v", r)
		}
		if got.ProtectedUntilUnix != 0 {
			t.Fatal("a base that held gets no shield")
		}
		if lost := b.Units.Ready - got.Units.Ready; lost < 0 || lost > 60*50/100 {
			t.Fatalf("a garrison that held lost %d of 60", lost)
		}
	})

	t.Run("a defending hero is wounded when the base falls, and not when it holds", func(t *testing.T) {
		b, rules := eventBase(t, wave)
		b.Heroes = map[string]heroState{"guard": {Level: 1, Status: heroIdle}}
		b.Units.Ready = 0
		giants := wave
		giants.WaveEnemyID = "ice_giant" // far stronger than a hero alone: the base must fall
		fell := applyWave(b, giants, at100, rules)
		if h := fell.Heroes["guard"]; h.Status != heroWounded || h.WoundedUntilUnix != at100+rules.HeroWoundSeconds {
			t.Fatalf("hero after a fall: %+v", h)
		}
		if fell.Reports[0].Outcome != reportRaided {
			t.Fatalf("the giants should have won: %+v", fell.Reports[0])
		}
		b.Units.Ready = 80
		if held := applyWave(b, wave, at100, rules); held.Heroes["guard"].Status != heroIdle {
			t.Fatal("a hero on the winning side stays idle")
		}
	})

	t.Run("units are conserved", func(t *testing.T) {
		for _, units := range []int64{0, 1, 3, 6, 12, 30} {
			b, rules := eventBase(t, wave)
			b.Units.Ready = units
			got := applyWave(b, wave, at100, rules)
			r := got.Reports[0]
			dead := r.UnitsLost - r.Wounded
			if got.Units.Ready+got.Units.Wounded+dead != units || dead < 0 || got.Units.Ready < 0 {
				t.Fatalf("%d units: ready %d wounded %d dead %d", units, got.Units.Ready, got.Units.Wounded, dead)
			}
		}
	})

	t.Run("a wave whose enemy is not in the roster does nothing", func(t *testing.T) {
		b, rules := eventBase(t, wave)
		ghost := wave
		ghost.WaveEnemyID = "nobody"
		if got := applyWave(b, ghost, at100, rules); !reflect.DeepEqual(got, b) {
			t.Fatal("expected no change")
		}
	})
}

func TestWaveSeed(t *testing.T) {
	b, _ := freshBase(t)
	e := eventRule{ID: "w"}
	base1 := waveSeed(e, 1000, b)
	if waveSeed(e, 1000, b) != base1 {
		t.Fatal("waveSeed must be repeatable")
	}
	b2 := b
	b2.X++
	other := eventRule{ID: "z"}
	for name, v := range map[string]int64{"another start": waveSeed(e, 2000, b), "another position": waveSeed(e, 1000, b2), "another event": waveSeed(other, 1000, b)} {
		if v == base1 {
			t.Errorf("%s gave the same seed", name)
		}
	}
	if base1 < 0 {
		t.Fatal("a seed must not be negative")
	}
}

// A job that finishes at the very second a wave starts must not make the wave vanish: the
// event is applied first and the job completes after it, so the wave hits whatever the order
// of the cuts, and the result is the same whether or not time was advanced in pieces (I3).
func TestAJobFinishingOnAWaveSecondDoesNotSkipTheWave(t *testing.T) {
	wave := eventRule{ID: "raiders", PeriodSeconds: 100_000, OffsetSeconds: t0 + 100, DurationSeconds: 50, WaveEnemyID: "scavengers"}
	b, rules := eventBase(t, wave)
	b.Units.Ready = 0
	b.Queue = append(b.Queue, queueEntry{JobID: "j", Kind: kindTrain, Target: "unit", Quantity: 5, Reserved: map[string]int64{}, FinishUnix: t0 + 100})

	whole := advance(b, at(500), rules)
	hits := 0
	for _, r := range whole.Reports {
		if r.AttackerID == "wave:raiders" {
			hits++
		}
	}
	if hits != 1 {
		t.Fatalf("the wave hit %d times, want once, with a job finishing on its second", hits)
	}
	if whole.Units.Ready < 0 || len(whole.Queue) != 0 {
		t.Fatalf("the job must still complete: queue %d, ready %d", len(whole.Queue), whole.Units.Ready)
	}
	for _, cut := range []int64{50, 99, 100, 101, 300} {
		if pieces := advance(advance(b, at(cut), rules), at(500), rules); !reflect.DeepEqual(whole, pieces) {
			t.Fatalf("advancing via t+%d differs:\n whole  %s\n pieces %s", cut, describeBase(whole), describeBase(pieces))
		}
	}
}

// A hero whose recovery ends before a wave starts is available to defend against it, and the
// answer does not depend on how time was cut up.
func TestAHeroRecoveredBeforeAWaveDefendsAgainstIt(t *testing.T) {
	wave := eventRule{ID: "raiders", PeriodSeconds: 100_000, OffsetSeconds: t0 + 1000, DurationSeconds: 50, WaveEnemyID: "scavengers"}
	b, rules := eventBase(t, wave)
	b.Units.Ready = 3
	b.Heroes = map[string]heroState{"warlord": {Level: 1, Status: heroWounded, WoundedUntilUnix: t0 + 500}}

	whole := advance(b, at(2000), rules)
	if h := whole.Heroes["warlord"]; h.Status != heroIdle {
		t.Fatalf("the hero should have recovered by the end, got %q", h.Status)
	}
	var rep report
	for _, r := range whole.Reports {
		if r.AttackerID == "wave:raiders" {
			rep = r
		}
	}
	if rep.AtUnix == 0 {
		t.Fatal("the wave left no report")
	}
	// Advancing to just before the wave first, then through it, must give the same base.
	for _, cut := range []int64{499, 500, 501, 999, 1000, 1001} {
		if pieces := advance(advance(b, at(cut), rules), at(2000), rules); !reflect.DeepEqual(whole, pieces) {
			t.Fatalf("advancing via t+%d differs:\n whole  %s\n pieces %s", cut, describeBase(whole), describeBase(pieces))
		}
	}
	// And the hero really did defend: against the same wave with the hero still wounded, the
	// outcome is no better.
	still := b
	still.Heroes = map[string]heroState{"warlord": {Level: 1, Status: heroWounded, WoundedUntilUnix: t0 + 5000}}
	if def := defenders(advance(b, at(999), rules), rules); !def.HasHero {
		t.Fatal("a recovered hero must be a defender when the wave starts")
	}
	if def := defenders(advance(still, at(999), rules), rules); def.HasHero {
		t.Fatal("a wounded hero must not defend")
	}
}
