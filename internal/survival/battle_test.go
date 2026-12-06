package survival

import "testing"

func TestValidStance(t *testing.T) {
	for s, want := range map[string]bool{stanceAssault: true, stanceGuard: true, stanceRetreat: true, "": false, "Assault": false, "run": false} {
		if got := validStance(s); got != want {
			t.Errorf("validStance(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestNewBattle(t *testing.T) {
	rules := defaultTuning()
	wolf := rules.Enemies[0]
	s := newBattle(party{Units: 5}, wolf, rules)
	if s.PartyHP != 5*rules.UnitHealth || s.PartyMaxHP != s.PartyHP || s.EnemyHP != wolf.Health || s.EnemyMaxHP != wolf.Health || s.Round != 0 || s.Done {
		t.Fatalf("state = %+v", s)
	}
	withHero := newBattle(heroParty(t, "guard", 1, 0, 5), wolf, rules)
	if withHero.PartyHP <= s.PartyHP {
		t.Fatal("a hero adds health")
	}
}

func TestBattleRound(t *testing.T) {
	rules := defaultTuning()
	rules.RollSpreadPct = 0 // no swing: the damage is exact
	wolf := rules.Enemies[0]
	p := party{Units: 10}
	side := sidesOf(p, wolf, rules)

	t.Run("an assault deals more and takes the full blow", func(t *testing.T) {
		s := battleRound(newBattle(p, wolf, rules), p, wolf, stanceAssault, 1, rules)
		dealt := max(1, side.partyAttack*130/100-wolf.Defense/2)
		taken := max(1, wolf.Attack*100/100-side.partyDefense/2)
		if s.EnemyMaxHP-s.EnemyHP != dealt || s.PartyMaxHP-s.PartyHP != taken || s.Round != 1 {
			t.Fatalf("enemy lost %d (want %d), party lost %d (want %d)", s.EnemyMaxHP-s.EnemyHP, dealt, s.PartyMaxHP-s.PartyHP, taken)
		}
	})

	t.Run("guarding deals less and takes much less", func(t *testing.T) {
		a := battleRound(newBattle(p, wolf, rules), p, wolf, stanceAssault, 1, rules)
		g := battleRound(newBattle(p, wolf, rules), p, wolf, stanceGuard, 1, rules)
		if g.EnemyHP <= a.EnemyHP {
			t.Fatal("a guard must deal less than an assault")
		}
		// An enemy strong enough to get through the party's defence, so the stance matters.
		strongFoe := enemyDef{Attack: 600, Defense: 10, Health: 100000}
		a = battleRound(newBattle(p, strongFoe, rules), p, strongFoe, stanceAssault, 1, rules)
		g = battleRound(newBattle(p, strongFoe, rules), p, strongFoe, stanceGuard, 1, rules)
		if g.PartyHP <= a.PartyHP {
			t.Fatalf("guarding must take less: guard left %d, assault left %d", g.PartyHP, a.PartyHP)
		}
	})

	t.Run("retreating ends the fight at once and changes no health", func(t *testing.T) {
		start := newBattle(p, wolf, rules)
		s := battleRound(start, p, wolf, stanceRetreat, 1, rules)
		if !s.Done || s.Outcome != outcomeRetreat || s.PartyHP != start.PartyHP || s.EnemyHP != start.EnemyHP || s.Round != 0 {
			t.Fatalf("state = %+v", s)
		}
	})

	t.Run("a finished fight and an invalid stance change nothing", func(t *testing.T) {
		start := newBattle(p, wolf, rules)
		if got := battleRound(start, p, wolf, "dance", 1, rules); got != start {
			t.Fatalf("invalid stance changed the state: %+v", got)
		}
		done := battleRound(start, p, wolf, stanceRetreat, 1, rules)
		if got := battleRound(done, p, wolf, stanceAssault, 1, rules); got != done {
			t.Fatal("a finished fight must not move")
		}
	})

	t.Run("the same state, stance, and seed give the same round", func(t *testing.T) {
		r := defaultTuning()
		start := newBattle(p, wolf, r)
		for seed := int64(0); seed < 40; seed++ {
			if a, b := battleRound(start, p, wolf, stanceAssault, seed, r), battleRound(start, p, wolf, stanceAssault, seed, r); a != b {
				t.Fatalf("seed %d: %+v vs %+v", seed, a, b)
			}
		}
	})

	t.Run("health never goes below zero", func(t *testing.T) {
		huge := enemyDef{Attack: 100000, Defense: 1, Health: 1}
		s := battleRound(newBattle(p, huge, rules), p, huge, stanceAssault, 1, rules)
		if s.PartyHP != 0 || s.EnemyHP != 0 {
			t.Fatalf("state = %+v", s)
		}
	})
}

func TestEachRoundHasItsOwnRoll(t *testing.T) {
	rules := defaultTuning()
	p := party{Units: 10}
	tank := enemyDef{Attack: 1, Defense: 1, Health: 10_000_000} // outlasts every round we play
	damageOf := func(s battleState, seed int64) int64 {
		return s.EnemyHP - battleRound(s, p, tank, stanceAssault, seed, rules).EnemyHP
	}

	t.Run("successive rounds of one fight do not all roll alike", func(t *testing.T) {
		varied := false
		for seed := int64(0); seed < 20 && !varied; seed++ {
			s := newBattle(p, tank, rules)
			seen := map[int64]bool{}
			for i := 0; i < 6; i++ {
				seen[damageOf(s, seed)] = true
				s = battleRound(s, p, tank, stanceAssault, seed, rules)
			}
			varied = len(seen) > 1
		}
		if !varied {
			t.Fatal("six rounds with the same seed always dealt the same damage: the roll does not depend on the round")
		}
	})

	t.Run("a round's roll depends only on the seed and the round number, not on the fight's history", func(t *testing.T) {
		for seed := int64(0); seed < 20; seed++ {
			a := newBattle(p, tank, rules)
			a.Round = 3
			b := a
			b.PartyHP = a.PartyHP / 2 // a very different fight, at the same round
			if damageOf(a, seed) != damageOf(b, seed) {
				t.Fatalf("seed %d: round 3 rolled differently depending on the party's health", seed)
			}
		}
	})
}

func TestBattleOutcomes(t *testing.T) {
	rules := defaultTuning()
	rules.RollSpreadPct = 0
	p := party{Units: 10}

	t.Run("the enemy falling first is a victory", func(t *testing.T) {
		weak := enemyDef{Attack: 1, Defense: 1, Health: 1}
		if s := battleRound(newBattle(p, weak, rules), p, weak, stanceAssault, 1, rules); !s.Done || s.Outcome != outcomeVictory {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("the party falling is a defeat, and so is both falling together", func(t *testing.T) {
		deadly := enemyDef{Attack: 100000, Defense: 1, Health: 100000}
		if s := battleRound(newBattle(p, deadly, rules), p, deadly, stanceAssault, 1, rules); s.Outcome != outcomeDefeat {
			t.Fatalf("party falls: %+v", s)
		}
		mutual := enemyDef{Attack: 100000, Defense: 1, Health: 1}
		if s := battleRound(newBattle(p, mutual, rules), p, mutual, stanceAssault, 1, rules); s.Outcome != outcomeDefeat {
			t.Fatalf("both fall together must be a defeat: %+v", s)
		}
	})

	t.Run("at the round limit the side with more health left wins, and a tie is a defeat", func(t *testing.T) {
		foe := enemyDef{Attack: 1, Defense: 1, Health: 1000000}
		last := battleState{Round: rules.BattleMaxRounds - 1, PartyHP: 500, PartyMaxHP: 1000, EnemyHP: 1000000, EnemyMaxHP: 1000000}
		// The party is at 50% and the enemy, hardly scratched, stays near 100%: defeat.
		if s := battleRound(last, p, foe, stanceGuard, 1, rules); !s.Done || s.Outcome != outcomeDefeat {
			t.Fatalf("a worse position at the limit: %+v", s)
		}
		// The party untouched, the enemy at half health: a clear lead for the party.
		last = battleState{Round: rules.BattleMaxRounds - 1, PartyHP: 1000, PartyMaxHP: 1000, EnemyHP: 500, EnemyMaxHP: 1000}
		if s := battleRound(last, p, enemyDef{Attack: 1, Defense: 1, Health: 1000}, stanceGuard, 1, rules); !s.Done || s.Outcome != outcomeVictory {
			t.Fatalf("a better position at the limit: %+v", s)
		}
		// Both within the same whole percent of their health: that is a tie, and a tie is a
		// defeat. (Health is compared in whole percents, and each side loses about 1% here.)
		level := battleState{Round: rules.BattleMaxRounds - 1, PartyHP: 1000, PartyMaxHP: 1000, EnemyHP: 1000, EnemyMaxHP: 1000}
		wall := enemyDef{Attack: 0, Defense: 100000, Health: 1000}
		if s := battleRound(level, party{Units: 1}, wall, stanceGuard, 1, rules); s.Outcome != outcomeDefeat {
			t.Fatalf("an even position must be a defeat: %+v", s)
		}
	})

	t.Run("a played-out fight always ends within the round limit", func(t *testing.T) {
		r := defaultTuning()
		for _, e := range r.Enemies {
			for _, units := range []int64{1, 5, 20, 80} {
				for _, stance := range []string{stanceAssault, stanceGuard} {
					pp := party{Units: units}
					s := newBattle(pp, e, r)
					for i := 0; i < 1000 && !s.Done; i++ {
						s = battleRound(s, pp, e, stance, 3, r)
					}
					if !s.Done || s.Round > r.BattleMaxRounds {
						t.Fatalf("%d units vs %s on %s: round %d done=%v", units, e.ID, stance, s.Round, s.Done)
					}
				}
			}
		}
	})

	t.Run("a strong party beats a weak enemy and a weak party loses to a strong one", func(t *testing.T) {
		r := defaultTuning()
		wolf, giant := r.Enemies[0], r.Enemies[4]
		s := newBattle(party{Units: 30}, wolf, r)
		for !s.Done {
			s = battleRound(s, party{Units: 30}, wolf, stanceAssault, 9, r)
		}
		if s.Outcome != outcomeVictory {
			t.Fatalf("30 units v a wolf pack: %+v", s)
		}
		s = newBattle(party{Units: 3}, giant, r)
		for !s.Done {
			s = battleRound(s, party{Units: 3}, giant, stanceAssault, 9, r)
		}
		if s.Outcome != outcomeDefeat {
			t.Fatalf("3 units v an ice giant: %+v", s)
		}
	})
}

func TestBattleFight(t *testing.T) {
	rules := defaultTuning()
	at40 := func(outcome string) battleState {
		return battleState{Done: true, Outcome: outcome, PartyMaxHP: 1000, PartyHP: 600} // 40% taken
	}
	tests := []struct {
		name        string
		state       battleState
		wantDead    int64
		wantWounded int64
		victory     bool
		retreat     bool
		heroHurt    bool
	}{
		{"a win costs half the damage taken: 20 of 100", at40(outcomeVictory), 6, 14, true, false, false},
		{"a retreat costs half too", at40(outcomeRetreat), 6, 14, false, true, false},
		{"a defeat costs at least half the party", at40(outcomeDefeat), 15, 35, false, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := battleFight(tc.state, party{Units: 100}, rules)
			if got.Dead != tc.wantDead || got.Wounded != tc.wantWounded || got.Victory != tc.victory || got.Retreated != tc.retreat {
				t.Fatalf("got %+v", got)
			}
		})
	}

	t.Run("a defeat costs at most nine tenths", func(t *testing.T) {
		got := battleFight(battleState{Done: true, Outcome: outcomeDefeat, PartyMaxHP: 1000, PartyHP: 0}, party{Units: 100}, rules)
		if got.Dead+got.Wounded != 90 {
			t.Fatalf("lost %d of 100", got.Dead+got.Wounded)
		}
	})

	t.Run("only a defeat wounds the hero", func(t *testing.T) {
		hp := heroParty(t, "guard", 1, 0, 100)
		for outcome, want := range map[string]bool{outcomeVictory: false, outcomeRetreat: false, outcomeDefeat: true} {
			if got := battleFight(at40(outcome), hp, rules); got.HeroWounded != want {
				t.Errorf("%s: hero wounded = %v, want %v", outcome, got.HeroWounded, want)
			}
		}
		if got := battleFight(at40(outcomeDefeat), party{Units: 100}, rules); got.HeroWounded {
			t.Error("a party with no hero has none to wound")
		}
	})

	t.Run("a medic hero cuts the loss", func(t *testing.T) {
		medic, ranger := heroParty(t, "orderly", 1, 0, 100), heroParty(t, "orderly", 1, 0, 100)
		ranger.Hero.Class = classRanger
		m, r := battleFight(at40(outcomeDefeat), medic, rules), battleFight(at40(outcomeDefeat), ranger, rules)
		if m.Dead+m.Wounded >= r.Dead+r.Wounded {
			t.Fatalf("medic lost %d, other class %d", m.Dead+m.Wounded, r.Dead+r.Wounded)
		}
	})

	t.Run("an unfinished fight counts as a retreat from where it stands", func(t *testing.T) {
		got := battleFight(battleState{PartyMaxHP: 1000, PartyHP: 600}, party{Units: 100}, rules)
		if !got.Retreated || got.Victory {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("casualties never exceed the party", func(t *testing.T) {
		for units := int64(0); units <= 60; units++ {
			for hp := int64(0); hp <= 1000; hp += 125 {
				for _, outcome := range []string{outcomeVictory, outcomeDefeat, outcomeRetreat} {
					got := battleFight(battleState{Done: true, Outcome: outcome, PartyMaxHP: 1000, PartyHP: hp}, party{Units: units}, rules)
					if got.Dead < 0 || got.Wounded < 0 || got.Dead+got.Wounded > units {
						t.Fatalf("%d units, %d hp, %s: %+v", units, hp, outcome, got)
					}
				}
			}
		}
	})
}

func TestMixSeed(t *testing.T) {
	first, second := mixSeed(5, "a", 1), mixSeed(5, "a", 1)
	if first != second {
		t.Fatal("mixSeed must be repeatable")
	}
	seen := map[int64]bool{}
	for _, v := range []int64{mixSeed(5, "a", 1), mixSeed(5, "b", 1), mixSeed(5, "a", 2), mixSeed(6, "a", 1)} {
		if v < 0 {
			t.Fatalf("a seed must not be negative: %d", v)
		}
		seen[v] = true
	}
	if len(seen) != 4 {
		t.Fatal("changing the seed, the label, or the number must change the stream")
	}
}

// What a client can learn from a live battle must say nothing about what the automatic fight
// from the same seed would do. If the first round of a battle rolled what the timeout's fight
// rolls, a client could read the roll off its own damage, see whether the automatic fight would
// win, and only play when it would lose.
func TestALiveBattleRevealsNothingAboutTheAutomaticFight(t *testing.T) {
	rules := defaultTuning()
	wolf := rules.Enemies[0]
	same := 0
	const seeds = 400
	for seed := int64(0); seed < seeds; seed++ {
		auto := resolveCombat(party{Units: 8}, wolf, seed, rules).RollPct
		if battleRoll(seed, 0, rules.RollSpreadPct) == auto {
			same++
		}
	}
	// Two independent rolls over 31 values agree about 1 time in 31.
	if same > seeds/8 {
		t.Fatalf("the battle's first roll equalled the automatic fight's in %d of %d seeds: they are not independent", same, seeds)
	}
}

func TestBattleRollIsRepeatableAndBounded(t *testing.T) {
	for seed := int64(0); seed < 200; seed++ {
		for round := 0; round < 12; round++ {
			r := battleRoll(seed, round, 15)
			if r < -15 || r > 15 {
				t.Fatalf("roll %d out of range", r)
			}
			if r != battleRoll(seed, round, 15) {
				t.Fatal("a roll must be repeatable")
			}
		}
	}
}
