package survival

import (
	"crypto/sha256"
	"encoding/binary"
	"strconv"
)

// Enemies and fighting. Both are pure: a fight is a function of the party, the enemy,
// and a seed, so a replay gives the same result (I14). A fight is applied once, with
// the arrival that caused it (expedition.go).

// mixSeed derives an independent random stream from a seed, a label, and a number. Streams
// with different labels are unrelated, so knowing what one of them rolled says nothing about
// another: a live battle's rolls must not reveal what the automatic fight from the same seed
// would roll (I14).
func mixSeed(seed int64, label string, n int64) int64 {
	h := sha256.New()
	h.Write([]byte(label + "|" + strconv.FormatInt(seed, 10) + "|" + strconv.FormatInt(n, 10)))
	return int64(binary.LittleEndian.Uint64(h.Sum(nil)[:8]) >> 1)
}

// guardianFor returns the enemy that guards the tile at (x, y), if any. It is a fixed
// function of position, with no randomness: tiles within GuardianMinDistance of the base
// are unguarded, the tier rises every GuardianTierStep tiles beyond it (up to the highest
// tier the roster has), and the enemy within the tier is chosen by position.
func guardianFor(x, y int, rules tuning) (enemyDef, bool) {
	dist := x + y
	if dist < rules.GuardianMinDistance || len(rules.Enemies) == 0 {
		return enemyDef{}, false
	}
	maxTier := 0
	for _, e := range rules.Enemies {
		maxTier = max(maxTier, e.Tier)
	}
	step := max(rules.GuardianTierStep, 1)
	tier := min(1+(dist-rules.GuardianMinDistance)/step, maxTier)

	// The nearest tier at or below the wanted one that has any enemy in it.
	for ; tier >= 1; tier-- {
		var pool []enemyDef
		for _, e := range rules.Enemies {
			if e.Tier == tier {
				pool = append(pool, e)
			}
		}
		if len(pool) > 0 {
			return pool[(x*7+y*13)%len(pool)], true
		}
	}
	return enemyDef{}, false
}

// power is one number for how strong a set of stats is. Attack counts most, then
// defense, then health.
func power(attack, defense, health int64) int64 {
	return attack*3 + defense*2 + health
}

// enemyPower is an enemy's strength.
func enemyPower(e enemyDef) int64 {
	return power(e.Attack, e.Defense, e.Health)
}

// party is what goes into a fight: some units, and optionally a hero with its state.
type party struct {
	Units     int64
	HasHero   bool
	Hero      heroDef
	HeroState heroState
}

// partyPower is the party's strength: its units plus its hero's scaled stats, plus the
// hero class's power bonus.
func partyPower(p party, rules tuning) int64 {
	attack := p.Units * rules.UnitAttack
	defense := p.Units * rules.UnitDefense
	health := p.Units * rules.UnitHealth
	var bonusPct int64
	if p.HasHero {
		r := rules.Rarities[p.Hero.Rarity]
		attack += heroStat(p.Hero.Attack, p.HeroState, r, rules)
		defense += heroStat(p.Hero.Defense, p.HeroState, r, rules)
		health += heroStat(p.Hero.Health, p.HeroState, r, rules)
		bonusPct = rules.Classes[p.Hero.Class].PowerBonusPct
	}
	total := power(attack, defense, health)
	return total + total*bonusPct/100
}

// combatResult is the outcome of one fight.
type combatResult struct {
	Victory      bool
	UnitsDead    int64
	UnitsWounded int64 // can be healed
	HeroWounded  bool
	PartyPower   int64
	EnemyPower   int64
	RollPct      int64 // the random swing applied to the party's power
}

// casualtiesFor is how many of a side's units are lost in a fight, split into the dead
// and the wounded (healable). own and other are the two sides' powers as they met. How
// close the fight was decides the share lost: the winner loses little when it was
// overwhelming and up to half when it was narrow, the loser at least half and at most
// nine tenths. reductionPct (a medic hero) removes a share of the loss. woundedPct of
// what is lost is wounded and the rest dead.
func casualtiesFor(units int64, victory bool, own, other, reductionPct, woundedPct int64) (dead, wounded int64) {
	ratio := other * 100 / max(own, 1)
	var lossPct int64
	if victory {
		lossPct = min(ratio/2, 50)
	} else {
		lossPct = min(max(ratio/2, 50), 90)
	}
	lost := units * lossPct / 100
	lost -= lost * reductionPct / 100
	wounded = lost * woundedPct / 100
	return lost - wounded, wounded
}

// heroReduction is the casualty reduction a party's hero gives, or zero without one.
func heroReduction(p party, rules tuning) int64 {
	if !p.HasHero {
		return 0
	}
	return rules.Classes[p.Hero.Class].CasualtyReductionPct
}

// resolveCombat decides a fight. The party's power swings by a random percentage within
// plus or minus RollSpreadPct, drawn from the seed; the party wins if its swung power
// reaches the enemy's. Casualties depend on how close it was: an overwhelming win costs
// little, a narrow win more, and a defeat costs at least half the party. A medic hero
// reduces the casualties, and WoundedPct of them are wounded (healable) rather than
// dead. A defeated hero is wounded.
func resolveCombat(p party, enemy enemyDef, seed int64, rules tuning) combatResult {
	pp, ep := partyPower(p, rules), enemyPower(enemy)
	spread := rules.RollSpreadPct
	roll := newRand(seed).Int64N(2*spread+1) - spread
	effective := pp * (100 + roll) / 100
	victory := effective >= ep

	dead, wounded := casualtiesFor(p.Units, victory, effective, ep, heroReduction(p, rules), rules.WoundedPct)

	return combatResult{
		Victory:      victory,
		UnitsDead:    dead,
		UnitsWounded: wounded,
		HeroWounded:  p.HasHero && !victory,
		PartyPower:   pp,
		EnemyPower:   ep,
		RollPct:      roll,
	}
}
