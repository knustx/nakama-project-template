package survival

import (
	"sort"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Attacks between players. An attack is an expedition of kind expAttack aimed at another
// player's base. It is pure here; attack_due.go applies the arrival from the worker.
//
// Both bases are involved, so both are written in one commit. The defender's base is
// marked with an incoming entry when the attack is dispatched, in the same commit: that
// makes the settling rule (settle.go) stop the defender's base from being advanced past
// the arrival, so the attack meets the garrison as it stood at its arrival time even if
// the worker applies it later (I7). Shields are checked at the arrival time too (I13).

var (
	errNoSuchPlayer    = runtime.NewError("no such player", 5)                                     // NOT_FOUND
	errAttackSelf      = runtime.NewError("you cannot attack your own base", 3)                    // INVALID_ARGUMENT
	errFriendlyFire    = runtime.NewError("you cannot attack a member of your alliance", 9)        // FAILED_PRECONDITION
	errTargetProtected = runtime.NewError("that base is shielded until after you would arrive", 9) // FAILED_PRECONDITION
)

// validUserID reports whether s has the shape of a Nakama user ID, a UUID. A client names the
// players it targets, and a storage read of anything else would fail inside Nakama as an
// internal error instead of telling the client it named no one.
func validUserID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
		default:
			return false
		}
	}
	return true
}

type attackRequest struct {
	RequestID    string `json:"request_id"`
	TargetUserID string `json:"target_user_id"`
	Units        int64  `json:"units"`
	HeroID       string `json:"hero_id,omitempty"`
}

// attack sends ready units against target's base, with b already advanced to now. It
// returns the attacker's base (units away, shield broken), the target's base (with the
// attack marked as incoming), and the new marching expedition. A rejection leaves both
// unchanged. The target must be the base as it is stored, not advanced: only its incoming
// list changes here.
func attack(b, target base, attackerID string, req attackRequest, now time.Time, rules tuning) (base, base, expedition, error) {
	if req.TargetUserID == "" {
		return b, target, expedition{}, errNoSuchPlayer
	}
	if req.TargetUserID == attackerID {
		return b, target, expedition{}, errAttackSelf
	}
	if b.AllianceID != "" && b.AllianceID == target.AllianceID {
		return b, target, expedition{}, errFriendlyFire
	}
	arrive := now.Unix() + marchSeconds(b.X, b.Y, target.X, target.Y, rules)
	if target.ProtectedUntilUnix > arrive {
		return b, target, expedition{}, errTargetProtected
	}

	next, exp, err := launch(b, launchSpec{
		ID: req.RequestID, Units: req.Units, HeroID: req.HeroID,
		X: target.X, Y: target.Y, Kind: expAttack, TargetUserID: req.TargetUserID,
	}, now, rules)
	if err != nil {
		return b, target, expedition{}, err
	}
	next.ProtectedUntilUnix = 0 // attacking breaks your own shield

	hit := cloneBase(target)
	hit.Incoming = append(hit.Incoming, incoming{ID: exp.ID, AttackerID: attackerID, ArriveUnix: exp.ArriveUnix})
	hit.Revision++
	return next, hit, exp, nil
}

// removeIncoming returns target without the incoming entry for the attack id sent by
// attackerID. Two players may pick the same request ID, so the entry is matched on both: one
// attacker's arrival must never clear another's. The revision is the caller's to bump.
func removeIncoming(target base, attackerID, id string) base {
	next := cloneBase(target)
	kept := next.Incoming[:0]
	for _, in := range next.Incoming {
		if in.ID != id || in.AttackerID != attackerID {
			kept = append(kept, in)
		}
	}
	next.Incoming = kept
	return next
}

// partyFor is the party an expedition sends into a fight: its units and its hero, if any.
func partyFor(b base, exp expedition, rules tuning) party {
	p := party{Units: exp.Units}
	if exp.HeroID != "" {
		if def, known := heroDefByID(exp.HeroID, rules); known {
			p.HasHero, p.Hero, p.HeroState = true, def, b.Heroes[exp.HeroID]
		}
	}
	return p
}

// defenders is the party that defends a base: all its ready units, led by its strongest
// idle hero. A wounded or away hero does not defend.
func defenders(b base, rules tuning) party {
	p := party{Units: b.Units.Ready}
	ids := make([]string, 0, len(b.Heroes))
	for id, h := range b.Heroes {
		if h.Status == heroIdle {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids) // a tie goes to the lowest ID, never to map order
	var best int64 = -1
	for _, id := range ids {
		def, known := heroDefByID(id, rules)
		if !known {
			continue
		}
		cand := party{Units: 0, HasHero: true, Hero: def, HeroState: b.Heroes[id]}
		if pow := partyPower(cand, rules); pow > best {
			best = pow
			p.HasHero, p.Hero, p.HeroState = true, def, b.Heroes[id]
		}
	}
	return p
}

// strikeResult is how one attack went, from both sides.
type strikeResult struct {
	Blocked        bool // the defender was shielded at the arrival time: no fight
	Victory        bool // the attackers won
	AttDead        int64
	AttWounded     int64
	AttHeroWounded bool
	DefDead        int64
	DefWounded     int64
	DefHeroID      string // the defending hero, if any
	DefHeroWounded bool
	Loot           map[string]int64
}

// strike decides an attack by att on the defender base def, which must already be
// advanced to dueAt. A shield that is still up at dueAt blocks it (I13). Otherwise the
// two parties meet: the attackers' power swings by a seeded roll, the defenders' does not.
// With no defenders at all the attackers win. A win takes loot, bounded by the survivors'
// carrying capacity.
func strike(att party, def base, dueAt time.Time, seed int64, rules tuning) strikeResult {
	if def.ProtectedUntilUnix > dueAt.Unix() {
		return strikeResult{Blocked: true}
	}
	defp := defenders(def, rules)
	dp := partyPower(defp, rules)
	pp := partyPower(att, rules)
	roll := newRand(seed).Int64N(2*rules.RollSpreadPct+1) - rules.RollSpreadPct
	effective := pp * (100 + roll) / 100
	victory := effective >= dp

	res := strikeResult{Victory: victory}
	res.AttDead, res.AttWounded = casualtiesFor(att.Units, victory, effective, dp, heroReduction(att, rules), rules.WoundedPct)
	res.AttHeroWounded = att.HasHero && !victory
	res.DefDead, res.DefWounded = casualtiesFor(defp.Units, !victory, dp, effective, heroReduction(defp, rules), rules.WoundedPct)
	if defp.HasHero {
		res.DefHeroID = defp.Hero.ID
		res.DefHeroWounded = victory
	}
	if victory {
		survivors := att.Units - res.AttDead - res.AttWounded
		capacity := survivors * rules.CarryPerUnit
		if att.HasHero {
			capacity = capacity * (100 + rules.Classes[att.Hero.Class].GatherBonusPct) / 100
		}
		res.Loot = lootFrom(def.Balances, capacity, rules)
	}
	return res
}

// lootFrom is what an attack can take from balances: LootPct of each resource above what
// the vault protects, in resource order, until the capacity is used up. It returns nil
// when nothing is taken.
func lootFrom(balances map[string]int64, capacity int64, rules tuning) map[string]int64 {
	loot := map[string]int64{}
	for _, res := range rules.Resources {
		if capacity <= 0 {
			break
		}
		lootable := max(0, balances[res]-rules.VaultProtected[res])
		if take := min(lootable*rules.LootPct/100, capacity); take > 0 {
			loot[res] = take
			capacity -= take
		}
	}
	if len(loot) == 0 {
		return nil
	}
	return loot
}

// applyDefence returns the defender's base after an attack described by res landed at
// dueAt: the incoming entry is gone, the defenders' casualties and the loot are taken, a
// beaten defending hero is wounded, a raided base is shielded for a while, and the attack
// is reported (the newest maxReports are kept).
func applyDefence(def base, attackerID, expID string, res strikeResult, dueAt time.Time, rules tuning) base {
	next := removeIncoming(def, attackerID, expID)
	rep := report{AttackerID: attackerID, AtUnix: dueAt.Unix(), Outcome: reportDefended}

	switch {
	case res.Blocked:
		rep.Outcome = reportBlocked
	default:
		lost := res.DefDead + res.DefWounded
		next.Units.Ready -= lost
		next.Units.Wounded += res.DefWounded
		for resource, amount := range res.Loot {
			next.Balances[resource] -= amount
		}
		rep.UnitsLost, rep.Wounded, rep.Looted = lost, res.DefWounded, copyMapOrNil(res.Loot)
		if res.DefHeroWounded {
			if h, ok := next.Heroes[res.DefHeroID]; ok {
				h.Status = heroWounded
				h.WoundedUntilUnix = dueAt.Unix() + rules.HeroWoundSeconds
				next.Heroes[res.DefHeroID] = h
			}
		}
		if res.Victory {
			rep.Outcome = reportRaided
			next.ProtectedUntilUnix = max(next.ProtectedUntilUnix, dueAt.Unix()+rules.HitProtectionSeconds)
		}
	}

	next.Reports = append(next.Reports, rep)
	if len(next.Reports) > maxReports {
		next.Reports = append([]report{}, next.Reports[len(next.Reports)-maxReports:]...)
	}
	next.Revision++
	return next
}

// resolveAttack applies the arrival of the attack expedition id, sent by attackerID, scheduled against
// revision, at dueAt. Both bases must already be advanced to dueAt (I7). def is nil when
// the target no longer exists: the attack is then blocked and the party goes home. It
// reports false, changing nothing, when the expedition is gone, was recalled since
// (revision), is not marching, or is not an attack: the work was stale or already applied.
func resolveAttack(att base, attackerID, id string, revision int64, def *base, dueAt time.Time, seed int64, rules tuning) (base, *base, expedition, bool) {
	idx, ok := findExpedition(att, id)
	if !ok {
		return att, def, expedition{}, false
	}
	exp := att.Expeditions[idx]
	if exp.Revision != revision || exp.Phase != phaseMarching || exp.Kind != expAttack {
		return att, def, expedition{}, false
	}

	var res strikeResult
	var nextDef *base
	if def == nil {
		res = strikeResult{Blocked: true}
	} else {
		res = strike(partyFor(att, exp, rules), *def, dueAt, seed, rules)
		applied := applyDefence(*def, attackerID, exp.ID, res, dueAt, rules)
		nextDef = &applied
	}

	exp.Dead, exp.Wounded, exp.HeroWounded = res.AttDead, res.AttWounded, res.AttHeroWounded
	exp.Loot = copyMapOrNil(res.Loot)
	switch {
	case res.Blocked:
		exp.Outcome = outcomeBlocked
	case res.Victory:
		exp.Outcome = outcomeVictory
	default:
		exp.Outcome = outcomeDefeat
	}
	exp.Phase = phaseReturning
	exp.HomeUnix = dueAt.Unix() + marchSeconds(att.X, att.Y, exp.X, exp.Y, rules)
	exp.Revision++

	next := cloneBase(att)
	next.Expeditions[idx] = exp
	next.Revision++
	return next, nextDef, exp, true
}
