package survival

// The live fight of an interactive encounter, round by round. It is pure: each round is a
// function of the state, the party, the enemy, a stance, and the encounter's seed, so the
// match only relays what the player chose and a replay gives the same fight (I14).
//
// Each round both sides strike. The party's stance trades what it deals for what it takes,
// and retreating ends the fight with what is left. The fight ends when one side is out of
// health, when the party withdraws, or after BattleMaxRounds, when whoever has more of its
// health left wins. battleFight then turns the end state into the same fightResult that an
// automatic fight gives, so settling the arrival does not care how the fight was decided.

const (
	stanceAssault = "assault" // deal more, take more
	stanceGuard   = "guard"   // deal less, take much less
	stanceRetreat = "retreat" // end the fight and go home with what is left
)

// stancePcts is what a stance does to the damage the party deals and the damage it takes,
// each in percent.
var stancePcts = map[string]struct{ dealt, taken int64 }{
	stanceAssault: {130, 100},
	stanceGuard:   {70, 60},
}

// validStance reports whether s is a stance a client may send.
func validStance(s string) bool {
	_, fights := stancePcts[s]
	return fights || s == stanceRetreat
}

// battleState is a fight in progress. It is what the match shows the player.
type battleState struct {
	Round      int    `json:"round"`
	PartyHP    int64  `json:"party_hp"`
	PartyMaxHP int64  `json:"party_max_hp"`
	EnemyHP    int64  `json:"enemy_hp"`
	EnemyMaxHP int64  `json:"enemy_max_hp"`
	Done       bool   `json:"done"`
	Outcome    string `json:"outcome,omitempty"` // outcomeVictory, outcomeDefeat, or outcomeRetreat once done
}

// sides is the strength each side brings to a round.
type sides struct {
	partyAttack, partyDefense, partyHP int64
	enemyAttack, enemyDefense, enemyHP int64
}

// sidesOf computes the strengths for a party and an enemy: the units' stats plus the
// hero's scaled stats, with the hero class's power bonus added to the party's attack and
// defense.
func sidesOf(p party, e enemyDef, rules tuning) sides {
	s := sides{
		partyAttack:  p.Units * rules.UnitAttack,
		partyDefense: p.Units * rules.UnitDefense,
		partyHP:      p.Units * rules.UnitHealth,
		enemyAttack:  e.Attack, enemyDefense: e.Defense, enemyHP: e.Health,
	}
	if p.HasHero {
		r := rules.Rarities[p.Hero.Rarity]
		s.partyAttack += heroStat(p.Hero.Attack, p.HeroState, r, rules)
		s.partyDefense += heroStat(p.Hero.Defense, p.HeroState, r, rules)
		s.partyHP += heroStat(p.Hero.Health, p.HeroState, r, rules)
		bonus := rules.Classes[p.Hero.Class].PowerBonusPct
		s.partyAttack += s.partyAttack * bonus / 100
		s.partyDefense += s.partyDefense * bonus / 100
	}
	return s
}

// newBattle starts a fight at full health on both sides.
func newBattle(p party, e enemyDef, rules tuning) battleState {
	s := sidesOf(p, e, rules)
	return battleState{PartyHP: s.partyHP, PartyMaxHP: s.partyHP, EnemyHP: s.enemyHP, EnemyMaxHP: s.enemyHP}
}

// battleRoll is the random swing on the party's attack in a round of a live battle. It is
// drawn from a stream of its own, mixed from the seed and the round number only, so it does
// not depend on the history of the fight and says nothing about what the automatic fight
// from the same seed would roll.
func battleRoll(seed int64, round int, spread int64) int64 {
	return newRand(mixSeed(seed, "battle-round", int64(round))).Int64N(2*spread+1) - spread
}

// battleRound plays one round in the given stance. A fight that is already done, or a
// stance that is not valid, returns the state unchanged. The random swing on the party's
// attack comes from the seed and the round number, so each round is independent of how
// many moves came before it in the match.
func battleRound(s battleState, p party, e enemyDef, stance string, seed int64, rules tuning) battleState {
	if s.Done || !validStance(stance) {
		return s
	}
	if stance == stanceRetreat {
		s.Done, s.Outcome = true, outcomeRetreat
		return s
	}

	side := sidesOf(p, e, rules)
	pct := stancePcts[stance]
	roll := battleRoll(seed, s.Round, rules.RollSpreadPct)
	partyDamage := max(1, side.partyAttack*(100+roll)/100*pct.dealt/100-side.enemyDefense/2)
	enemyDamage := max(1, side.enemyAttack*pct.taken/100-side.partyDefense/2)

	s.EnemyHP = max(0, s.EnemyHP-partyDamage)
	s.PartyHP = max(0, s.PartyHP-enemyDamage)
	s.Round++

	switch {
	case s.PartyHP == 0:
		s.Done, s.Outcome = true, outcomeDefeat // including when both fall together
	case s.EnemyHP == 0:
		s.Done, s.Outcome = true, outcomeVictory
	case s.Round >= rules.BattleMaxRounds:
		s.Done = true
		s.Outcome = outcomeDefeat
		if s.PartyHP*100/max(s.PartyMaxHP, 1) > s.EnemyHP*100/max(s.EnemyMaxHP, 1) {
			s.Outcome = outcomeVictory
		}
	}
	return s
}

// battleFight turns a finished fight into a fightResult. The share of the party lost
// follows the damage it took: a win costs half of that, a retreat half of that, and a
// defeat at least half the party and at most nine tenths. A medic hero removes a share, and
// WoundedPct of what is lost is wounded (healable) rather than dead. Only a defeat wounds
// the hero. A fight that is not finished counts as a retreat from where it stands.
func battleFight(s battleState, p party, rules tuning) fightResult {
	taken := s.PartyMaxHP - max(s.PartyHP, 0)
	takenPct := min(100, taken*100/max(s.PartyMaxHP, 1))
	victory := s.Done && s.Outcome == outcomeVictory
	defeat := s.Done && s.Outcome == outcomeDefeat

	var lossPct int64
	if defeat {
		lossPct = min(max(takenPct, 50), 90)
	} else {
		lossPct = takenPct / 2
	}
	lost := p.Units * lossPct / 100
	lost -= lost * heroReduction(p, rules) / 100
	wounded := lost * rules.WoundedPct / 100
	return fightResult{
		Victory:     victory,
		Retreated:   !victory && !defeat,
		Dead:        lost - wounded,
		Wounded:     wounded,
		HeroWounded: p.HasHero && defeat,
	}
}
