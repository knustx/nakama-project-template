package survival

import (
	"time"
)

// Interactive encounters. A gathering expedition sent as interactive does not have its
// fight decided on arrival when it meets a guardian. It becomes engaged: an encounter
// record freezes the party as it stood and a seed, and the player has
// EncounterWindowSeconds to play the fight out live (battle.go, through a match). Whichever
// ends it, the finished battle or the timeout, the result is applied once, by the same
// function (finishEncounter), in a commit that also deletes the encounter record under its
// version (I8). The loser of that race finds the record gone and does nothing.
//
// Recovery: a match lives in memory and is lost if the server restarts, and a player may
// simply never come. In both cases the timeout decides the fight from the frozen snapshot,
// so units are never left engaged for ever. A battle is opened once: a player may rejoin its
// match while it is alive, but a lost match is not started again from the first round, because
// replaying the same seed would let them use what the first attempt showed them (I14).

const encounterCollection = "encounter"

// encounter is a fight waiting to be played or timed out. It is system-owned and read-0:
// the seed in it must never reach a client.
type encounter struct {
	ID                 string    `json:"id"` // userID:expeditionID, also its storage key
	UserID             string    `json:"user_id"`
	ExpeditionID       string    `json:"expedition_id"`
	ExpeditionRevision int64     `json:"expedition_revision"` // the expedition's revision once engaged
	EnemyID            string    `json:"enemy_id"`
	X                  int       `json:"x"`
	Y                  int       `json:"y"`
	Units              int64     `json:"units"`
	HeroID             string    `json:"hero_id,omitempty"`
	HeroState          heroState `json:"hero_state"`
	Seed               int64     `json:"seed"`
	RuleRevision       int       `json:"rule_revision"`
	DeadlineUnix       int64     `json:"deadline_unix"`
	MatchID            string    `json:"match_id,omitempty"` // the battle match, once opened
}

func encounterID(userID, expeditionID string) string { return userID + ":" + expeditionID }

// party rebuilds the party that was frozen into the encounter.
func (e encounter) party(rules tuning) party {
	p := party{Units: e.Units}
	if e.HeroID != "" {
		if def, known := heroDefByID(e.HeroID, rules); known {
			p.HasHero, p.Hero, p.HeroState = true, def, e.HeroState
		}
	}
	return p
}

// enemy returns the enemy the encounter is against.
func (e encounter) enemy(rules tuning) (enemyDef, bool) {
	for _, en := range rules.Enemies {
		if en.ID == e.EnemyID {
			return en, true
		}
	}
	return enemyDef{}, false
}

// needsEngagement reports whether the marching expedition id, arriving at t at dueAt, is
// one that should be engaged rather than resolved at once: it was sent as interactive, and
// there is a guardian standing.
func needsEngagement(b base, id string, t tile, dueAt time.Time, rules tuning) bool {
	idx, ok := findExpedition(b, id)
	if !ok {
		return false
	}
	exp := b.Expeditions[idx]
	if !exp.Interactive || exp.Phase != phaseMarching || exp.Kind == expAttack || exp.Kind == expRally {
		return false
	}
	_, guarded := guardianAt(t, dueAt, rules)
	return guarded
}

// engage applies the arrival of an interactive expedition that meets a guardian: instead of
// a result, the expedition becomes engaged, with a deadline, and an encounter freezes the
// party and the seed. The base must already be advanced to dueAt (I7). It reports false,
// changing nothing, when the work is stale (gone, recalled since, not marching) or there is
// nothing to fight.
func engage(b base, userID, id string, revision int64, t tile, dueAt time.Time, seed int64, rules tuning) (base, encounter, bool) {
	idx, ok := findExpedition(b, id)
	if !ok {
		return b, encounter{}, false
	}
	exp := b.Expeditions[idx]
	if exp.Revision != revision || exp.Phase != phaseMarching || !exp.Interactive {
		return b, encounter{}, false
	}
	enemy, guarded := guardianAt(t, dueAt, rules)
	if !guarded {
		return b, encounter{}, false
	}

	p := partyFor(b, exp, rules)
	exp.Phase = phaseEngaged
	exp.EnemyID = enemy.ID
	exp.DeadlineUnix = dueAt.Unix() + rules.EncounterWindowSeconds
	exp.Revision++

	enc := encounter{
		ID: encounterID(userID, id), UserID: userID, ExpeditionID: id, ExpeditionRevision: exp.Revision,
		EnemyID: enemy.ID, X: exp.X, Y: exp.Y, Units: exp.Units, HeroID: exp.HeroID, HeroState: p.HeroState,
		Seed: seed, RuleRevision: exp.RuleRevision, DeadlineUnix: exp.DeadlineUnix,
	}
	next := cloneBase(b)
	next.Expeditions[idx] = exp
	next.Revision++
	return next, enc, true
}

// autoFight decides an encounter the player did not finish, from its frozen party and its
// seed, exactly as an ordinary arrival would have. It reports false when the enemy is no
// longer in the roster.
func autoFight(enc encounter, rules tuning) (fightResult, bool) {
	enemy, ok := enc.enemy(rules)
	if !ok {
		return fightResult{}, false
	}
	return fightFromCombat(resolveCombat(enc.party(rules), enemy, enc.Seed, rules)), true
}

// finishEncounter applies an encounter's result to the base that owns the expedition: the
// same bookkeeping as an arrival (settleArrival), at now. t is the tile as it stands now.
// It reports false, changing nothing, when the expedition is gone, is not engaged, or is a
// different engagement than the encounter recorded (revision): the result was stale or
// already applied.
func finishEncounter(b base, enc encounter, t tile, fight fightResult, now time.Time, rules tuning) (base, tile, expedition, bool) {
	idx, ok := findExpedition(b, enc.ExpeditionID)
	if !ok {
		return b, t, expedition{}, false
	}
	exp := b.Expeditions[idx]
	if exp.Revision != enc.ExpeditionRevision || exp.Phase != phaseEngaged {
		return b, t, expedition{}, false
	}
	enemy, known := enc.enemy(rules)
	if !known {
		return b, t, expedition{}, false
	}
	next, nextTile, settled := settleArrival(b, idx, t, enemy, &fight, now, rules)
	return next, nextTile, settled, true
}
