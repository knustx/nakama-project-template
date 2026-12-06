package survival

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// boardRules is the default tuning with a refill every hour and offers that last two hours.
func boardRules() tuning {
	rules := defaultTuning()
	rules.MissionRefillSeconds = 3600
	rules.MissionExpireSeconds = 7200
	return rules
}

// towerBase is a fresh base with the tower at level, created on a refill boundary so the next
// refill is exactly an hour later.
func towerBase(t *testing.T, rules tuning, level int64) base {
	t.Helper()
	b := newBase(time.Unix(t0/3600*3600, 0), rules)
	b.BoardSeed = 42
	b.Buildings[missionTower] = level
	return b
}

// onBoard returns a copy of b holding exactly the given missions.
func onBoard(b base, ms ...mission) base {
	b = cloneBase(b)
	b.Missions = ms
	return b
}

func TestBoardFillsAtTheRefill(t *testing.T) {
	rules := boardRules()
	b := towerBase(t, rules, 1)
	start := b.AdvancedAtUnix

	if got := advance(b, time.Unix(start+3599, 0), rules); len(got.Missions) != 0 {
		t.Fatalf("missions before the first refill: %+v", got.Missions)
	}
	got := advance(b, time.Unix(start+3600, 0), rules)
	if len(got.Missions) != rules.MissionSlots[0] {
		t.Fatalf("%d missions at tower 1, want %d", len(got.Missions), rules.MissionSlots[0])
	}
	seen := map[string]bool{}
	for _, m := range got.Missions {
		if m.Type != missionBeast && m.Type != missionCache {
			t.Errorf("tower 1 drew %q, which needs a higher tower", m.Type)
		}
		if m.ExpiresUnix != start+3600+rules.MissionExpireSeconds || m.Level != 1 || m.Power <= 0 || m.Reward.empty() {
			t.Errorf("mission %+v", m)
		}
		if seen[m.ID] {
			t.Errorf("mission ID %q drawn twice", m.ID)
		}
		seen[m.ID] = true
	}
}

func TestBoardWithoutATowerStaysEmpty(t *testing.T) {
	rules := boardRules()
	b := towerBase(t, rules, 0)
	if got := advance(b, time.Unix(b.AdvancedAtUnix+48*3600, 0), rules); len(got.Missions) != 0 || got.BoardSerial != 0 {
		t.Fatalf("a base with no tower has missions: %+v", got.Missions)
	}
}

func TestBoardOpensTypesWithTheTower(t *testing.T) {
	rules := boardRules()
	for _, tc := range []struct {
		level int64
		types map[string]bool
	}{
		{1, map[string]bool{missionBeast: true, missionCache: true}},
		{2, map[string]bool{missionBeast: true, missionCache: true, missionSurvivors: true}},
		{3, map[string]bool{missionBeast: true, missionCache: true, missionSurvivors: true, missionJourney: true}},
	} {
		b := towerBase(t, rules, tc.level)
		// Many refills, so every open type is drawn at least once.
		got := map[string]bool{}
		for h := int64(1); h <= 200; h++ {
			b = advance(b, time.Unix(b.AdvancedAtUnix+3600, 0), rules)
			for _, m := range b.Missions {
				got[m.Type] = true
			}
			b.Missions = nil // take every offer, so each refill draws a full board
		}
		if !reflect.DeepEqual(got, tc.types) {
			t.Errorf("tower %d drew %v, want %v", tc.level, got, tc.types)
		}
	}
}

func TestBoardExpiry(t *testing.T) {
	rules := boardRules()
	b := towerBase(t, rules, 1)
	start := b.AdvancedAtUnix
	expiring := mission{ID: "old", Type: missionCache, Power: 1, ExpiresUnix: start + 3600}
	fought := mission{ID: "fought", Type: missionBeast, Power: 1, March: true, ExpiresUnix: start + 3600, ExpeditionID: "e1"}
	lasting := mission{ID: "new", Type: missionCache, Power: 1, ExpiresUnix: start + 3601}
	b = onBoard(b, expiring, fought, lasting)

	got := advance(b, time.Unix(start+3600, 0), rules)
	ids := map[string]bool{}
	for _, m := range got.Missions {
		ids[m.ID] = true
	}
	if ids["old"] || !ids["fought"] || !ids["new"] {
		t.Fatalf("after the refill: %v (an expired offer leaves; one being fought and one still valid stay)", ids)
	}
	// The two that stay fill the tower 1 board, so nothing new is drawn.
	if rules.MissionSlots[0] != 2 || len(got.Missions) != 2 {
		t.Fatalf("%d missions on a board of %d, want 2", len(got.Missions), rules.MissionSlots[0])
	}
}

func TestATowerLevelFillsTheBoardAtOnce(t *testing.T) {
	rules := boardRules()
	b := towerBase(t, rules, 0)
	finish := b.AdvancedAtUnix + 1234 // between refills
	b.Queue = []queueEntry{{JobID: "j", Kind: kindBuild, Target: missionTower, FinishUnix: finish}}

	got := advance(b, time.Unix(finish, 0), rules)
	if len(got.Missions) != rules.MissionSlots[0] {
		t.Fatalf("%d missions when the tower finished, want %d", len(got.Missions), rules.MissionSlots[0])
	}
	for _, m := range got.Missions {
		if m.ExpiresUnix != finish+rules.MissionExpireSeconds {
			t.Fatalf("mission %+v was not drawn at the tower's completion", m)
		}
	}
}

// Advancing a base with a board in one step or in many draws the same missions (I3), including
// across a tower level that finishes partway and a refill that lands on the same second as it.
func TestBoardIsAdditive(t *testing.T) {
	rules := boardRules()
	b := towerBase(t, rules, 1)
	start := b.AdvancedAtUnix
	b.Queue = []queueEntry{
		{JobID: "a", Kind: kindBuild, Target: missionTower, FinishUnix: start + 5*3600 + 77},
		{JobID: "b", Kind: kindBuild, Target: missionTower, FinishUnix: start + 9*3600}, // on a refill second
	}
	end := time.Unix(start+30*3600, 0)

	once := advance(b, end, rules)
	for _, step := range []int64{1, 599, 3600, 4999} {
		pieces := b
		for at := start + step; at < end.Unix(); at += step {
			pieces = advance(pieces, time.Unix(at, 0), rules)
		}
		pieces = advance(pieces, end, rules)
		if !reflect.DeepEqual(once.Missions, pieces.Missions) || once.BoardSerial != pieces.BoardSerial {
			t.Fatalf("step %d: once %+v\npieces %+v", step, once.Missions, pieces.Missions)
		}
	}
	if once.Buildings[missionTower] != 3 || len(once.Missions) != rules.MissionSlots[2] {
		t.Fatalf("tower %d with %d missions", once.Buildings[missionTower], len(once.Missions))
	}
}

func TestStartMissionFromTheBase(t *testing.T) {
	rules := boardRules()
	base0 := towerBase(t, rules, 1)
	r := reward{Resources: map[string]int64{resourceFood: 7000}}

	t.Run("at the mission's power exactly it is won, one short it is not", func(t *testing.T) {
		for _, tc := range []struct {
			delta   int64
			victory bool
		}{{1, false}, {0, true}, {-1, true}} { // the mission one over the party, level, one under
			b := onBoard(base0, mission{ID: "m1", Type: missionCache, Reward: r, ExpiresUnix: t0 + 1_000_000})
			b.Units.Ready = 3
			b.Missions[0].Power = partyPower(party{Units: 3}, rules) + tc.delta
			before := cloneBase(b)

			next, out, err := startMission(b, startMissionRequest{MissionID: "m1"}, at(0), rules)
			if err != nil || out.Victory != tc.victory {
				t.Fatalf("delta %d: err %v outcome %+v", tc.delta, err, out)
			}
			if !reflect.DeepEqual(b, before) {
				t.Fatalf("delta %d: startMission modified the base it was given", tc.delta)
			}
			if next.Units != b.Units {
				t.Fatalf("delta %d: units %+v, want them unchanged", tc.delta, next.Units)
			}
			if !tc.victory {
				if !reflect.DeepEqual(next, before) || !out.Reward.empty() {
					t.Fatalf("delta %d: a defeat changed the base or paid", tc.delta)
				}
				continue
			}
			if len(next.Missions) != 0 || next.Balances[resourceFood] != b.Balances[resourceFood]+7000 || out.Reward.Resources[resourceFood] != 7000 {
				t.Fatalf("delta %d: missions %+v food %d", tc.delta, next.Missions, next.Balances[resourceFood])
			}
		}
	})

	t.Run("a hero-only mission is fought by the hero alone", func(t *testing.T) {
		b := onBoard(base0, mission{ID: "j", Type: missionJourney, HeroOnly: true, Power: 1, Reward: r, ExpiresUnix: t0 + 1_000_000})
		b.Units.Ready = 1000
		b.Heroes = map[string]heroState{"guard": {Level: 1, Status: heroIdle}}
		guard, _ := heroDefByID("guard", rules)

		if _, _, err := startMission(b, startMissionRequest{MissionID: "j"}, at(0), rules); !errors.Is(err, errMissionNeedsHero) {
			t.Fatalf("without a hero: %v", err)
		}
		_, out, err := startMission(b, startMissionRequest{MissionID: "j", HeroID: "guard"}, at(0), rules)
		want := partyPower(party{HasHero: true, Hero: guard, HeroState: b.Heroes["guard"]}, rules)
		if err != nil || out.PartyPower != want {
			t.Fatalf("err %v: power %d, want the hero's alone %d", err, out.PartyPower, want)
		}
	})

	rejections := []struct {
		name string
		m    mission
		req  startMissionRequest
		want error
	}{
		{"a mission not on the board", mission{ID: "m1", ExpiresUnix: t0 + 10}, startMissionRequest{MissionID: "nope"}, errMissionNotFound},
		{"at its expiry second", mission{ID: "m1", ExpiresUnix: t0}, startMissionRequest{MissionID: "m1"}, errMissionExpired},
		{"one being fought", mission{ID: "m1", ExpiresUnix: t0 + 10, ExpeditionID: "e"}, startMissionRequest{MissionID: "m1"}, errMissionUnderway},
		{"units for a mission fought from the base", mission{ID: "m1", ExpiresUnix: t0 + 10}, startMissionRequest{MissionID: "m1", Units: 2}, errMissionNoUnits},
		{"a busy hero", mission{ID: "m1", ExpiresUnix: t0 + 10}, startMissionRequest{MissionID: "m1", HeroID: "warlord"}, errHeroBusy},
		{"a hero not owned", mission{ID: "m1", ExpiresUnix: t0 + 10}, startMissionRequest{MissionID: "m1", HeroID: "sentinel"}, errHeroNotOwned},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			b := onBoard(base0, tc.m)
			b.Heroes = map[string]heroState{"warlord": {Level: 1, Status: heroAway}}
			before := cloneBase(b)
			if next, _, err := startMission(b, tc.req, at(0), rules); !errors.Is(err, tc.want) || !reflect.DeepEqual(next, before) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestMissionMarch(t *testing.T) {
	rules := boardRules()
	rules.MissionRefillSeconds = 0 // nothing new is drawn while these marches are out
	r := reward{Items: map[string]int64{itemGem: 3}, Workers: 1}
	start := func(t *testing.T, power int64) (base, expedition) {
		t.Helper()
		b := onBoard(towerBase(t, rules, 1), mission{ID: "m1", Type: missionBeast, March: true, Power: power, Reward: r, X: 3, Y: 4, ExpiresUnix: t0 + 1_000_000})
		b.Units.Ready = 10
		b.AdvancedAtUnix = t0
		next, out, err := startMission(b, startMissionRequest{RequestID: "go", MissionID: "m1", Units: 4}, at(0), rules)
		if err != nil || out.Expedition == nil {
			t.Fatalf("err %v outcome %+v", err, out)
		}
		exp := *out.Expedition
		if exp.Kind != expMission || exp.MissionID != "m1" || exp.X != 3 || exp.Y != 4 || next.Units.Ready != 6 || next.Units.Away != 4 || next.Missions[0].ExpeditionID != exp.ID {
			t.Fatalf("expedition %+v units %+v mission %+v", exp, next.Units, next.Missions[0])
		}
		if _, _, err := startMission(next, startMissionRequest{RequestID: "again", MissionID: "m1", Units: 1}, at(0), rules); !errors.Is(err, errMissionUnderway) {
			t.Fatalf("a second party to the same mission: %v", err)
		}
		return next, exp
	}

	t.Run("a win takes the mission and carries its reward home, losing nothing", func(t *testing.T) {
		b, exp := start(t, 1)
		arrivedAt := time.Unix(exp.ArriveUnix, 0)
		b = advance(b, arrivedAt, rules)
		b, arrived, ok := arriveMission(b, exp.ID, exp.Revision, arrivedAt, rules)
		if !ok || arrived.Outcome != outcomeVictory || arrived.Reward == nil || arrived.Dead != 0 || arrived.Wounded != 0 || len(b.Missions) != 0 {
			t.Fatalf("ok %v arrived %+v missions %+v", ok, arrived, b.Missions)
		}
		if _, _, again := arriveMission(b, exp.ID, exp.Revision, arrivedAt, rules); again {
			t.Fatal("the same arrival applied twice")
		}
		home := time.Unix(arrived.HomeUnix, 0)
		b = advance(b, home, rules)
		workers := b.Workers
		b, _, ok = finishReturn(b, exp.ID, arrived.Revision, home, rules)
		if !ok || b.Units.Ready != 10 || b.Units.Away != 0 || b.Items[itemGem] != 3 || b.Workers != workers+1 {
			t.Fatalf("ok %v units %+v items %v workers %d", ok, b.Units, b.Items, b.Workers)
		}
	})

	t.Run("a defeat frees the mission for another try, losing nothing", func(t *testing.T) {
		b, exp := start(t, 1<<40)
		arrivedAt := time.Unix(exp.ArriveUnix, 0)
		b = advance(b, arrivedAt, rules)
		b, arrived, ok := arriveMission(b, exp.ID, exp.Revision, arrivedAt, rules)
		if !ok || arrived.Outcome != outcomeDefeat || arrived.Reward != nil || len(b.Missions) != 1 || b.Missions[0].ExpeditionID != "" {
			t.Fatalf("ok %v arrived %+v missions %+v", ok, arrived, b.Missions)
		}
		home := time.Unix(arrived.HomeUnix, 0)
		b, _, ok = finishReturn(advance(b, home, rules), exp.ID, arrived.Revision, home, rules)
		if !ok || b.Units.Ready != 10 || b.Units.Away != 0 || b.Items[itemGem] != 0 {
			t.Fatalf("ok %v units %+v items %v", ok, b.Units, b.Items)
		}
	})

	t.Run("a recall frees the mission, and its arrival is then stale", func(t *testing.T) {
		b, exp := start(t, 1)
		b, recalled, err := recall(b, recallRequest{ExpeditionID: exp.ID}, at(1), rules)
		if err != nil || b.Missions[0].ExpeditionID != "" {
			t.Fatalf("err %v mission %+v", err, b.Missions[0])
		}
		if _, _, ok := arriveMission(b, exp.ID, exp.Revision, time.Unix(exp.ArriveUnix, 0), rules); ok {
			t.Fatal("a recalled march still arrived")
		}
		if recalled.Phase != phaseReturning {
			t.Fatalf("recalled %+v", recalled)
		}
	})

	t.Run("a mission that marches needs units", func(t *testing.T) {
		b := onBoard(towerBase(t, rules, 1), mission{ID: "m1", March: true, Power: 1, ExpiresUnix: t0 + 1_000_000})
		if _, _, err := startMission(b, startMissionRequest{RequestID: "go", MissionID: "m1"}, at(0), rules); !errors.Is(err, errNotEnoughUnits) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMissionTableIsConsistent(t *testing.T) {
	rules := defaultTuning()
	if _, ok := rules.Buildings[rules.MissionBuilding]; !ok {
		t.Fatalf("MissionBuilding %q has no building rule", rules.MissionBuilding)
	}
	if len(rules.MissionSlots) == 0 || (rules.MissionRefillSeconds > 0 && rules.MissionExpireSeconds <= 0) {
		t.Fatalf("slots %v refill %d expire %d", rules.MissionSlots, rules.MissionRefillSeconds, rules.MissionExpireSeconds)
	}
	for i, n := range rules.MissionSlots {
		if n < 1 {
			t.Errorf("tower level %d holds %d missions", i+1, n)
		}
	}
	seen := map[string]bool{}
	for _, mt := range rules.MissionTypes {
		if !wireID.MatchString(mt.ID) || seen[mt.ID] {
			t.Errorf("mission type %q is not a valid, unique ID", mt.ID)
		}
		seen[mt.ID] = true
		if mt.Weight <= 0 || len(mt.Levels) == 0 {
			t.Errorf("mission type %q can never be drawn: weight %d, %d levels", mt.ID, mt.Weight, len(mt.Levels))
		}
		if mt.March && mt.HeroOnly {
			t.Errorf("mission type %q marches with a hero alone, but a march needs units", mt.ID)
		}
		for i, lv := range mt.Levels {
			if lv.Power <= 0 || len(lv.Rewards) == 0 {
				t.Errorf("mission type %q level %d: power %d, %d rewards", mt.ID, i+1, lv.Power, len(lv.Rewards))
			}
			if i > 0 && lv.Power <= mt.Levels[i-1].Power {
				t.Errorf("mission type %q level %d is not harder than level %d", mt.ID, i+1, i)
			}
		}
	}
}

// A base saved before the board existed has no refill cursor. Its refills must not be skipped
// when one lands on the same second as a world event or a job finishing, which move the base's
// own clock first: the cursor is pinned before the loop, not read from the moving clock.
func TestLegacyBoardKeepsARefillThatSharesASecondWithAStep(t *testing.T) {
	rules := boardRules()
	// An event begins at every refill second, and the tuning's refills are an hour apart.
	rules.Events = []eventRule{{ID: "tick", Name: "Tick", PeriodSeconds: 3600, OffsetSeconds: 0, DurationSeconds: 60, ProductionPct: 1}}

	b := towerBase(t, rules, 1)
	b.BoardRefilledUnix = 0 // saved before the board existed
	start := b.AdvancedAtUnix
	end := time.Unix(start+5*3600, 0)

	once := advance(b, end, rules)
	if once.BoardRefilledUnix != start+5*3600 {
		t.Fatalf("the cursor is %d after 5 hours, want the fifth refill at %d: refills were skipped", once.BoardRefilledUnix-start, 5*3600)
	}
	if len(once.Missions) != rules.MissionSlots[0] {
		t.Fatalf("%d missions, want %d", len(once.Missions), rules.MissionSlots[0])
	}
	// Advancing in pieces gives the same board (I3).
	pieces := b
	for at := start + 1000; at < end.Unix(); at += 1000 {
		pieces = advance(pieces, time.Unix(at, 0), rules)
	}
	pieces = advance(pieces, end, rules)
	if !reflect.DeepEqual(once.Missions, pieces.Missions) || once.BoardRefilledUnix != pieces.BoardRefilledUnix {
		t.Fatalf("once %+v\npieces %+v", once.Missions, pieces.Missions)
	}
}
