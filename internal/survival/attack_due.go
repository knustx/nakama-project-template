package survival

import (
	"context"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
)

const (
	notificationCodeAttackLanded = 1005
	notificationCodeRaided       = 1006
)

// handleAttack applies an attack's arrival. It involves two players, so it reads both
// bases and writes both in the worker's one commit, each under the version it was read at:
// a competing change to either makes the commit fail and the worker retries from the reads
// (I4). The pure decisions are resolveAttack and strike.
func handleAttack(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, now time.Time) (duework.Effect, error) {
	p, ok := decodeDuePayload(logger, w)
	if !ok {
		return duework.Effect{}, nil
	}
	rules := defaultTuning()
	attObj, att, err := readBase(ctx, nk, p.UserID)
	if err != nil {
		return duework.Effect{}, err
	}
	var exp expedition
	idx, found := -1, false
	if attObj != nil {
		idx, found = findExpedition(att, p.ExpeditionID)
	}
	if found {
		exp = att.Expeditions[idx]
	}
	if !found || exp.Revision != p.Revision || exp.Phase != phaseMarching || exp.Kind != expAttack {
		// Stale: recalled since, already applied, or the attacker is gone. Whatever the cause,
		// the defender's base must not go on waiting for an attack that will never land, so if
		// its mark for this attack is still there, remove it (it is gone already in the normal
		// cases: landing and recalling both clear it).
		return clearStaleIncoming(ctx, nk, p)
	}
	expRules, known := rulesAt(exp.RuleRevision)
	if !known {
		return duework.Effect{}, fmt.Errorf("attack %q was dispatched under unknown tuning revision %d", exp.ID, exp.RuleRevision)
	}

	defObj, def, err := readBase(ctx, nk, p.TargetUserID)
	if err != nil {
		return duework.Effect{}, err
	}

	// Both are advanced to the due time, not to now (I7). The defender was kept from being
	// advanced past it by the incoming entry written at dispatch.
	dueAt := time.Unix(w.DueAtUnix, 0)
	att, err = advanceTo(att, dueAt, rules)
	if err != nil {
		return duework.Effect{}, err
	}
	var defPtr *base
	if defObj != nil {
		d, err := advanceTo(def, dueAt, rules)
		if err != nil {
			return duework.Effect{}, err
		}
		defPtr = &d
	}

	nextAtt, nextDef, resolved, ok := resolveAttack(att, p.UserID, p.ExpeditionID, p.Revision, defPtr, dueAt, p.Seed, expRules)
	if !ok {
		return duework.Effect{}, nil
	}

	attW, err := baseWrite(p.UserID, nextAtt, attObj.GetVersion())
	if err != nil {
		return duework.Effect{}, err
	}
	writes := []*runtime.StorageWrite{attW}
	if nextDef != nil {
		defW, err := baseWrite(p.TargetUserID, *nextDef, defObj.GetVersion())
		if err != nil {
			return duework.Effect{}, err
		}
		writes = append(writes, defW)
	}
	homeW, err := scheduleReturn(p.UserID, resolved, now)
	if err != nil {
		return duework.Effect{}, err
	}
	writes = append(writes, homeW)

	return duework.Effect{
		Writes: writes,
		After: func() {
			publishRegion(logger, nk, resolved.X, resolved.Y, rules)
			notify(ctx, logger, nk, p.UserID, notificationCodeAttackLanded, "Your attack has landed",
				map[string]interface{}{"expedition_id": resolved.ID, "outcome": resolved.Outcome, "dead": resolved.Dead, "wounded": resolved.Wounded, "loot": resolved.Loot})
			if nextDef != nil {
				notify(ctx, logger, nk, p.TargetUserID, notificationCodeRaided, "Your base was attacked",
					map[string]interface{}{"attacker_id": p.UserID, "outcome": nextDef.Reports[len(nextDef.Reports)-1].Outcome})
			}
		},
	}, nil
}

// clearStaleIncoming removes the defender's incoming mark for an attack whose work turned out
// to be stale, if the mark is still there. It returns an empty effect when there is nothing to
// remove, which is the normal case.
func clearStaleIncoming(ctx context.Context, nk runtime.NakamaModule, p duePayload) (duework.Effect, error) {
	if !validUserID(p.TargetUserID) {
		return duework.Effect{}, nil
	}
	obj, def, err := readBase(ctx, nk, p.TargetUserID)
	if err != nil || obj == nil {
		return duework.Effect{}, err
	}
	cleared := removeIncoming(def, p.UserID, p.ExpeditionID)
	if len(cleared.Incoming) == len(def.Incoming) {
		return duework.Effect{}, nil
	}
	cleared.Revision++
	w, err := baseWrite(p.TargetUserID, cleared, obj.GetVersion())
	if err != nil {
		return duework.Effect{}, err
	}
	return duework.Effect{Writes: []*runtime.StorageWrite{w}}, nil
}

// readTarget reads another player's base for a command that involves it, returning the
// object (for its version) and the decoded base. It returns errNoSuchPlayer when they
// have none.
func readTarget(c caller, userID string) (*api.StorageObject, base, error) {
	if !validUserID(userID) {
		return nil, base{}, errNoSuchPlayer // never a storage read of something that is not a user ID
	}
	obj, target, err := readBase(c.ctx, c.nk, userID)
	if err != nil {
		return nil, base{}, err
	}
	if obj == nil {
		return nil, base{}, errNoSuchPlayer
	}
	return obj, target, nil
}

// attackRule reads the target's base, runs the pure attack, and commits the attacker's
// base, the target's incoming mark, and the arrival's due work together, the target under
// the version it was read at (I4).
func attackRule(c caller, b base, req attackRequest, now time.Time, rules tuning) (base, any, also, error) {
	targetObj, target, err := readTarget(c, req.TargetUserID)
	if err != nil {
		return b, nil, also{}, err
	}
	next, hit, exp, err := attack(b, target, c.userID, req, now, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	seed, err := newSeed()
	if err != nil {
		return b, nil, also{}, err
	}
	arrival, err := scheduleArrive(c.userID, exp, now, seed)
	if err != nil {
		return b, nil, also{}, err
	}
	targetW, err := baseWrite(req.TargetUserID, hit, targetObj.GetVersion())
	if err != nil {
		return b, nil, also{}, err
	}
	marker, err := markerWrite(marchMarker(c.userID, next, exp, rules))
	if err != nil {
		return b, nil, also{}, err
	}
	c.afterCommit(func() { publishRegion(c.logger, c.nk, exp.X, exp.Y, rules) })
	return next, exp, also{Writes: scheduleWrites(arrival, targetW, marker)}, nil
}

// clearIncoming is what recalling an attack adds to the commit: the target's base without
// the attack's incoming mark, under the version it was read at. It returns nothing to
// write when the target no longer exists.
func clearIncoming(c caller, exp expedition) ([]*runtime.StorageWrite, error) {
	targetObj, target, err := readBase(c.ctx, c.nk, exp.TargetUserID)
	if err != nil {
		return nil, err
	}
	if targetObj == nil {
		return nil, nil
	}
	cleared := removeIncoming(target, c.userID, exp.ID)
	cleared.Revision++
	w, err := baseWrite(exp.TargetUserID, cleared, targetObj.GetVersion())
	if err != nil {
		return nil, err
	}
	return []*runtime.StorageWrite{w}, nil
}
