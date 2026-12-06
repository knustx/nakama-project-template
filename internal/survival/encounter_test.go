package survival

import (
	"reflect"
	"testing"
	"time"
)

// interactiveMarch dispatches an interactive expedition to (2,2), a guarded tile.
func interactiveMarch(t *testing.T, units int64, heroID string) (base, expedition, tuning) {
	t.Helper()
	b, rules := fightBase(t, units, map[string]heroState{"guard": {Level: 2, Stars: 1, Status: heroIdle}})
	b, exp, err := dispatch(b, dispatchRequest{RequestID: "e1", X: 2, Y: 2, Units: units, HeroID: heroID, Interactive: true}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	return b, exp, rules
}

func TestNeedsEngagement(t *testing.T) {
	b, exp, rules := interactiveMarch(t, 8, "")
	due := time.Unix(exp.ArriveUnix, 0)
	guarded := newTile(2, 2, rules)

	if !needsEngagement(b, "e1", guarded, due, rules) {
		t.Fatal("an interactive party at a guarded tile must engage")
	}
	down := guarded
	down.GuardianDownUntilUnix = exp.ArriveUnix + 1
	if needsEngagement(b, "e1", down, due, rules) {
		t.Fatal("a guardian that is down leaves nothing to fight")
	}
	if needsEngagement(b, "e1", newTile(1, 1, rules), due, rules) {
		t.Fatal("an unguarded tile has nothing to fight")
	}
	if needsEngagement(b, "nope", guarded, due, rules) {
		t.Fatal("an unknown expedition")
	}

	plain, _ := fightBase(t, 8, nil)
	plain, _, _ = dispatch(plain, dispatchRequest{RequestID: "e1", X: 2, Y: 2, Units: 8}, at(0), rules)
	if needsEngagement(plain, "e1", guarded, due, rules) {
		t.Fatal("a non-interactive expedition is resolved at once")
	}
}

func TestEngage(t *testing.T) {
	b, exp, rules := interactiveMarch(t, 8, "guard")
	due := time.Unix(exp.ArriveUnix, 0)
	adv := advance(b, due, rules)
	guarded := newTile(2, 2, rules)
	enemy, _ := guardianFor(2, 2, rules)

	t.Run("freezes the party and the seed, and sets a deadline", func(t *testing.T) {
		next, enc, ok := engage(adv, "u1", "e1", exp.Revision, guarded, due, 77, rules)
		if !ok {
			t.Fatal("not engaged")
		}
		idx, _ := findExpedition(next, "e1")
		e := next.Expeditions[idx]
		if e.Phase != phaseEngaged || e.EnemyID != enemy.ID || e.DeadlineUnix != exp.ArriveUnix+rules.EncounterWindowSeconds || e.Revision != exp.Revision+1 {
			t.Fatalf("expedition = %+v", e)
		}
		if enc.ID != "u1:e1" || enc.UserID != "u1" || enc.ExpeditionID != "e1" || enc.ExpeditionRevision != e.Revision ||
			enc.EnemyID != enemy.ID || enc.Units != 8 || enc.HeroID != "guard" || enc.Seed != 77 || enc.DeadlineUnix != e.DeadlineUnix ||
			enc.HeroState.Level != 2 || enc.HeroState.Stars != 1 || enc.X != 2 || enc.Y != 2 || enc.RuleRevision != exp.RuleRevision {
			t.Fatalf("encounter = %+v", enc)
		}
		if next.Revision != adv.Revision+1 || adv.Expeditions[0].Phase != phaseMarching {
			t.Fatal("engage must work on a copy and bump the base revision")
		}
	})

	t.Run("the party is rebuilt from the snapshot exactly", func(t *testing.T) {
		_, enc, _ := engage(adv, "u1", "e1", exp.Revision, guarded, due, 77, rules)
		if want := partyFor(adv, exp, rules); !reflect.DeepEqual(enc.party(rules), want) {
			t.Fatalf("party = %+v, want %+v", enc.party(rules), want)
		}
		if got, ok := enc.enemy(rules); !ok || got.ID != enemy.ID {
			t.Fatalf("enemy = %+v %v", got, ok)
		}
		enc.EnemyID = "retired"
		if _, ok := enc.enemy(rules); ok {
			t.Fatal("an enemy that left the roster is not found")
		}
	})

	t.Run("stale or nothing to fight changes nothing", func(t *testing.T) {
		for name, tc := range map[string]struct {
			id   string
			rev  int64
			tile tile
		}{
			"wrong revision":   {"e1", exp.Revision + 1, guarded},
			"unknown":          {"nope", exp.Revision, guarded},
			"unguarded tile":   {"e1", exp.Revision, newTile(1, 1, rules)},
			"guardian is down": {"e1", exp.Revision, func() tile { d := guarded; d.GuardianDownUntilUnix = exp.ArriveUnix + 1; return d }()},
		} {
			next, _, ok := engage(adv, "u1", tc.id, tc.rev, tc.tile, due, 77, rules)
			if ok || !reflect.DeepEqual(next, adv) {
				t.Errorf("%s: engaged anyway", name)
			}
		}
		once, _, _ := engage(adv, "u1", "e1", exp.Revision, guarded, due, 77, rules)
		twice, _, ok := engage(once, "u1", "e1", exp.Revision, guarded, due, 77, rules)
		if ok || !reflect.DeepEqual(twice, once) {
			t.Fatal("engaging twice must change nothing (I8)")
		}
	})
}

func engagedScene(t *testing.T, units int64, heroID string) (base, encounter, tuning, time.Time) {
	t.Helper()
	b, exp, rules := interactiveMarch(t, units, heroID)
	due := time.Unix(exp.ArriveUnix, 0)
	next, enc, ok := engage(advance(b, due, rules), "u1", "e1", exp.Revision, newTile(2, 2, rules), due, 77, rules)
	if !ok {
		t.Fatal("not engaged")
	}
	return next, enc, rules, due
}

func TestFinishEncounter(t *testing.T) {
	t.Run("a played-out win takes the loot, holds the guardian down, and sends the party home from now", func(t *testing.T) {
		b, enc, rules, _ := engagedScene(t, 12, "")
		now := at(enc.DeadlineUnix - t0 - 100)
		fight := fightResult{Victory: true, Dead: 1, Wounded: 2}
		next, nextTile, exp, ok := finishEncounter(b, enc, newTile(2, 2, rules), fight, now, rules)
		enemy, _ := enc.enemy(rules)
		if !ok || exp.Outcome != outcomeVictory || exp.Dead != 1 || exp.Wounded != 2 || exp.Phase != phaseReturning {
			t.Fatalf("ok=%v expedition=%+v", ok, exp)
		}
		if !reflect.DeepEqual(exp.Loot, enemy.Loot) || nextTile.GuardianDownUntilUnix != now.Unix()+rules.GuardianRespawnSeconds {
			t.Fatalf("loot %v, guardian down until +%d", exp.Loot, nextTile.GuardianDownUntilUnix-t0)
		}
		if exp.HomeUnix != now.Unix()+marchSeconds(0, 0, 2, 2, rules) || exp.Cargo != min(rules.TileStock, 9*rules.CarryPerUnit) {
			t.Fatalf("home +%d, cargo %d", exp.HomeUnix-t0, exp.Cargo)
		}
		if b.Expeditions[0].Phase != phaseEngaged || next.Revision != b.Revision+1 {
			t.Fatal("finishEncounter must work on a copy and bump the revision")
		}
	})

	t.Run("a retreat gathers nothing, takes no loot, and leaves the guardian standing", func(t *testing.T) {
		b, enc, rules, _ := engagedScene(t, 12, "")
		tl := newTile(2, 2, rules)
		_, nextTile, exp, ok := finishEncounter(b, enc, tl, fightResult{Retreated: true, Dead: 0, Wounded: 1}, at(10), rules)
		if !ok || exp.Outcome != outcomeRetreat || exp.Cargo != 0 || exp.Loot != nil || nextTile != tl {
			t.Fatalf("ok=%v expedition=%+v tile=%+v", ok, exp, nextTile)
		}
	})

	t.Run("a defeat gathers nothing and wounds the hero when the fight says so", func(t *testing.T) {
		b, enc, rules, _ := engagedScene(t, 12, "guard")
		_, _, exp, ok := finishEncounter(b, enc, newTile(2, 2, rules), fightResult{Dead: 3, Wounded: 4, HeroWounded: true}, at(10), rules)
		if !ok || exp.Outcome != outcomeDefeat || exp.Cargo != 0 || !exp.HeroWounded || exp.Dead != 3 || exp.Wounded != 4 {
			t.Fatalf("ok=%v expedition=%+v", ok, exp)
		}
	})

	t.Run("applied twice, the second does nothing (I8)", func(t *testing.T) {
		b, enc, rules, _ := engagedScene(t, 12, "")
		once, tl, _, _ := finishEncounter(b, enc, newTile(2, 2, rules), fightResult{Victory: true}, at(10), rules)
		twice, tl2, _, ok := finishEncounter(once, enc, tl, fightResult{Victory: true}, at(10), rules)
		if ok || !reflect.DeepEqual(twice, once) || tl2 != tl {
			t.Fatal("a second application must change nothing")
		}
	})

	t.Run("a different engagement's result is stale, and so is a result for an expedition that is not engaged", func(t *testing.T) {
		b, enc, rules, _ := engagedScene(t, 12, "")
		stale := enc
		stale.ExpeditionRevision++
		if next, _, _, ok := finishEncounter(b, stale, newTile(2, 2, rules), fightResult{}, at(10), rules); ok || !reflect.DeepEqual(next, b) {
			t.Fatal("a wrong revision must change nothing")
		}
		marchingBase, exp, _ := interactiveMarch(t, 8, "")
		fake := enc
		fake.ExpeditionRevision = exp.Revision
		if _, _, _, ok := finishEncounter(marchingBase, fake, newTile(2, 2, rules), fightResult{}, at(10), rules); ok {
			t.Fatal("an expedition that is not engaged cannot be finished")
		}
		gone := enc
		gone.ExpeditionID = "nope"
		if _, _, _, ok := finishEncounter(b, gone, newTile(2, 2, rules), fightResult{}, at(10), rules); ok {
			t.Fatal("an unknown expedition")
		}
		unknownEnemy := enc
		unknownEnemy.EnemyID = "retired"
		if _, _, _, ok := finishEncounter(b, unknownEnemy, newTile(2, 2, rules), fightResult{}, at(10), rules); ok {
			t.Fatal("an enemy that left the roster")
		}
	})

	t.Run("units are conserved from engagement to home", func(t *testing.T) {
		for _, fight := range []fightResult{
			{Victory: true, Dead: 1, Wounded: 2}, {Dead: 5, Wounded: 4, HeroWounded: true}, {Retreated: true, Wounded: 1},
		} {
			b, enc, rules, _ := engagedScene(t, 12, "guard")
			total := b.Units.Ready + b.Units.Away + b.Units.Wounded
			next, _, exp, ok := finishEncounter(b, enc, newTile(2, 2, rules), fight, at(10), rules)
			if !ok {
				t.Fatal("not finished")
			}
			unitsAccountedFor(t, next, total) // still away until they get home
			home := time.Unix(exp.HomeUnix, 0)
			done, _, ok := finishReturn(advance(next, home, rules), "e1", exp.Revision, home, rules)
			if !ok || done.Units.Ready+done.Units.Away+done.Units.Wounded+exp.Dead != total || done.Units.Away != 0 {
				t.Fatalf("%+v: ok=%v %s", fight, ok, describeBase(done))
			}
		}
	})
}

// If the player never finishes the fight, the timeout decides it. That must be exactly what
// an ordinary arrival would have produced from the same seed, or "interactive" would be a
// different, easier game.
func TestTheTimeoutDecidesTheFightLikeAnOrdinaryArrival(t *testing.T) {
	for seed := int64(0); seed < 30; seed++ {
		units := int64(6 + seed%10)
		interactive, exp, rules := interactiveMarch(t, units, "")
		plain, _ := fightBase(t, units, nil)
		plain, pexp, _ := dispatch(plain, dispatchRequest{RequestID: "e1", X: 2, Y: 2, Units: units}, at(0), rules)
		due := time.Unix(exp.ArriveUnix, 0)

		engaged, enc, ok := engage(advance(interactive, due, rules), "u1", "e1", exp.Revision, newTile(2, 2, rules), due, seed, rules)
		if !ok {
			t.Fatal("not engaged")
		}
		fight, ok := autoFight(enc, rules)
		if !ok {
			t.Fatal("no auto fight")
		}
		_, _, viaTimeout, ok := finishEncounter(engaged, enc, newTile(2, 2, rules), fight, due, rules)
		if !ok {
			t.Fatal("not finished")
		}
		_, _, viaArrival, ok := arrive(advance(plain, due, rules), "e1", pexp.Revision, newTile(2, 2, rules), due, seed, rules)
		if !ok {
			t.Fatal("not arrived")
		}
		for name, pair := range map[string][2]any{
			"outcome": {viaTimeout.Outcome, viaArrival.Outcome}, "enemy": {viaTimeout.EnemyID, viaArrival.EnemyID},
			"dead": {viaTimeout.Dead, viaArrival.Dead}, "wounded": {viaTimeout.Wounded, viaArrival.Wounded},
			"cargo": {viaTimeout.Cargo, viaArrival.Cargo}, "loot": {viaTimeout.Loot, viaArrival.Loot},
			"hero wounded": {viaTimeout.HeroWounded, viaArrival.HeroWounded},
		} {
			if !reflect.DeepEqual(pair[0], pair[1]) {
				t.Fatalf("seed %d: %s differs: timeout %v, arrival %v", seed, name, pair[0], pair[1])
			}
		}
	}

	t.Run("an enemy that left the roster cannot be auto-fought", func(t *testing.T) {
		_, enc, rules, _ := engagedScene(t, 8, "")
		enc.EnemyID = "retired"
		if _, ok := autoFight(enc, rules); ok {
			t.Fatal("expected no result")
		}
	})
}
