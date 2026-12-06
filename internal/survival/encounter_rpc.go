package survival

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
	"github.com/knustx/nakama-project-template/internal/receipt"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// The Nakama side of interactive encounters: engaging a party on arrival, deciding the
// fight when its window runs out, opening the battle match, and the one function that
// applies a result however it was reached. The decisions are the pure functions in
// encounter.go and battle.go.

const (
	rpcIDStartBattle = "start_battle"

	dueKindEncounter = "encounter_timeout"

	notificationCodeEngaged = 1008
	notificationCodeFought  = 1009
	encounterApplyRetries   = 3
)

var (
	errEncounterGone = runtime.NewError("that fight is over or does not exist", 5)                                        // NOT_FOUND
	errBattleOver    = runtime.NewError("that battle can no longer be resumed: its result is decided at the deadline", 9) // FAILED_PRECONDITION
)

func encounterWrite(e encounter, version string) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("marshal encounter: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      encounterCollection,
		Key:             e.ID,
		UserID:          "",
		Value:           string(value),
		Version:         version,
		PermissionRead:  0, // The seed in it must never reach a client.
		PermissionWrite: 0,
	}, nil
}

// readEncounter reads an encounter, returning a nil object when there is none.
func readEncounter(ctx context.Context, nk runtime.NakamaModule, id string) (*api.StorageObject, encounter, error) {
	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{Collection: encounterCollection, Key: id, UserID: ""}})
	if err != nil {
		return nil, encounter{}, fmt.Errorf("read encounter: %w", err)
	}
	obj := rpcutil.FindObject(objects, encounterCollection, id)
	if obj == nil {
		return nil, encounter{}, nil
	}
	var e encounter
	if err := json.Unmarshal([]byte(obj.GetValue()), &e); err != nil {
		return nil, encounter{}, fmt.Errorf("decode encounter: %w", err)
	}
	return obj, e, nil
}

// engageEffect is the arrival of an interactive expedition that met a guardian: the base
// with the expedition engaged, the encounter record, and the timeout that will decide the
// fight if the player does not. All in the worker's one commit.
func engageEffect(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, p duePayload, advanced base, baseVersion string, t tile, dueAt, now time.Time, rules tuning) (duework.Effect, error) {
	next, enc, ok := engage(advanced, p.UserID, p.ExpeditionID, p.Revision, t, dueAt, p.Seed, rules)
	if !ok {
		return duework.Effect{}, nil
	}
	baseW, err := baseWrite(p.UserID, next, baseVersion)
	if err != nil {
		return duework.Effect{}, err
	}
	encW, err := encounterWrite(enc, "*")
	if err != nil {
		return duework.Effect{}, err
	}
	timeoutW, err := duework.Schedule(dueKindEncounter, []string{enc.ID}, time.Unix(enc.DeadlineUnix, 0), now.UnixNano(),
		duePayload{UserID: p.UserID, ExpeditionID: p.ExpeditionID})
	if err != nil {
		return duework.Effect{}, err
	}
	return duework.Effect{
		Writes: []*runtime.StorageWrite{baseW, encW, timeoutW},
		After: func() {
			notify(ctx, logger, nk, p.UserID, notificationCodeEngaged, "Your party has met a guardian: open the battle",
				map[string]interface{}{"expedition_id": p.ExpeditionID, "enemy_id": enc.EnemyID, "deadline_unix": enc.DeadlineUnix})
		},
	}, nil
}

// encounterCommit builds the commit that applies fight to an encounter at effective: the
// base and tile with the result, the return of the party scheduled, and the encounter record
// deleted under the version it was read at, so applying it again finds nothing (I8). The
// base must not have an unapplied step earlier than effective (I7): that is reported as
// errSettling, and the caller tries again shortly.
func encounterCommit(ctx context.Context, nk runtime.NakamaModule, encObj *api.StorageObject, enc encounter, fight fightResult, effective, now time.Time) ([]*runtime.StorageWrite, []*runtime.StorageDelete, expedition, error) {
	rules := defaultTuning()
	expRules, known := rulesAt(enc.RuleRevision)
	if !known {
		return nil, nil, expedition{}, fmt.Errorf("encounter %q was engaged under unknown tuning revision %d", enc.ID, enc.RuleRevision)
	}
	baseObj, current, err := readBase(ctx, nk, enc.UserID)
	if err != nil {
		return nil, nil, expedition{}, err
	}
	if baseObj == nil {
		return nil, nil, expedition{}, errEncounterGone
	}
	if due, overdue := overdueStep(current, effective); overdue && due < effective.Unix() {
		return nil, nil, expedition{}, errSettling
	}
	t, tileVersion, err := readTile(ctx, nk, enc.X, enc.Y, expRules)
	if err != nil {
		return nil, nil, expedition{}, err
	}
	next, nextTile, exp, ok := finishEncounter(advance(current, effective, rules), enc, t, fight, effective, expRules)
	if !ok {
		return nil, nil, expedition{}, errEncounterGone
	}

	baseW, err := baseWrite(enc.UserID, next, baseObj.GetVersion())
	if err != nil {
		return nil, nil, expedition{}, err
	}
	tileW, err := tileWrite(nextTile, tileVersion)
	if err != nil {
		return nil, nil, expedition{}, err
	}
	homeW, err := scheduleReturn(enc.UserID, exp, now)
	if err != nil {
		return nil, nil, expedition{}, err
	}
	deletes := []*runtime.StorageDelete{{Collection: encounterCollection, Key: enc.ID, Version: encObj.GetVersion()}}
	return []*runtime.StorageWrite{baseW, tileW, homeW}, deletes, exp, nil
}

// handleEncounterTimeout decides an encounter the player did not finish, from its frozen
// party and seed, as an ordinary arrival would have decided it.
func handleEncounterTimeout(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, now time.Time) (duework.Effect, error) {
	p, ok := decodeDuePayload(logger, w)
	if !ok {
		return duework.Effect{}, nil
	}
	encObj, enc, err := readEncounter(ctx, nk, encounterID(p.UserID, p.ExpeditionID))
	if err != nil || encObj == nil {
		return duework.Effect{}, err // gone: the player finished the fight
	}
	expRules, known := rulesAt(enc.RuleRevision)
	if !known {
		return duework.Effect{}, fmt.Errorf("encounter %q was engaged under unknown tuning revision %d", enc.ID, enc.RuleRevision)
	}
	fight, ok := autoFight(enc, expRules)
	if !ok {
		return duework.Effect{}, fmt.Errorf("encounter %q is against an enemy that is no longer in the roster", enc.ID)
	}
	writes, deletes, exp, err := encounterCommit(ctx, nk, encObj, enc, fight, time.Unix(w.DueAtUnix, 0), now)
	if err != nil {
		if errors.Is(err, errEncounterGone) {
			return duework.Effect{}, nil
		}
		return duework.Effect{}, err
	}
	return duework.Effect{
		Writes:  writes,
		Deletes: deletes,
		After: func() {
			publishRegion(logger, nk, enc.X, enc.Y, expRules)
			notify(ctx, logger, nk, enc.UserID, notificationCodeFought, "The fight was decided for you",
				map[string]interface{}{"expedition_id": exp.ID, "outcome": exp.Outcome, "dead": exp.Dead, "wounded": exp.Wounded, "loot": exp.Loot})
		},
	}, nil
}

// applyEncounterNow applies the result of a battle that the player finished, now. It is
// the match's way in; the timeout above is the other, and both go through encounterCommit.
// It returns errEncounterGone when the encounter has already been decided (by the timeout,
// or by an earlier call), which the caller treats as done.
func applyEncounterNow(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, encounterKey string, fight fightResult, now time.Time) error {
	var exp expedition
	var userID string
	var tileX, tileY int
	err := rpcutil.RetryOnConflict(encounterApplyRetries, func() error {
		encObj, enc, err := readEncounter(ctx, nk, encounterKey)
		if err != nil {
			return err
		}
		if encObj == nil {
			return errEncounterGone
		}
		writes, deletes, e, err := encounterCommit(ctx, nk, encObj, enc, fight, now, now)
		if err != nil {
			return err
		}
		if _, _, err := nk.MultiUpdate(ctx, nil, writes, deletes, nil, false); err != nil {
			return err
		}
		exp, userID, tileX, tileY = e, enc.UserID, enc.X, enc.Y
		return nil
	})
	if err != nil {
		return err
	}
	publishRegion(logger, nk, tileX, tileY, defaultTuning())
	notify(ctx, logger, nk, userID, notificationCodeFought, "Your battle is over",
		map[string]interface{}{"expedition_id": exp.ID, "outcome": exp.Outcome, "dead": exp.Dead, "wounded": exp.Wounded, "loot": exp.Loot})
	return nil
}

type startBattleRequest struct {
	ExpeditionID string `json:"expedition_id"`
}

type startBattleResponse struct {
	MatchID      string `json:"match_id"`
	DeadlineUnix int64  `json:"deadline_unix"`
}

// rpcStartBattle opens the live battle for the caller's engaged expedition and returns the
// match to join over the socket. It is safe to call again: it returns the match that is
// already open, or opens a new one if the old one is gone (a restart loses a match's state,
// and the battle then starts over from the first round; the deadline still holds).
func rpcStartBattle(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	var req startBattleRequest
	if err := rpcutil.DecodeStrict(payload, &req); err != nil || !receipt.ValidRequestID(req.ExpeditionID) {
		return "", runtime.NewError("invalid request", 3) // an expedition ID is a request ID
	}

	var resp startBattleResponse
	err := rpcutil.RetryOnConflict(encounterApplyRetries, func() error {
		encObj, enc, err := readEncounter(ctx, nk, encounterID(userID, req.ExpeditionID))
		if err != nil {
			return err
		}
		if encObj == nil {
			return errEncounterGone
		}
		if time.Now().Unix() >= enc.DeadlineUnix {
			return errEncounterGone // the timeout is about to decide it
		}
		if enc.MatchID != "" {
			// A battle is opened once. If its match is still there the player may rejoin it; if
			// not (it timed out idle, or the server restarted) it is not started again from the
			// first round, because a replay of the same seed lets a player use what the first
			// attempt showed them. The timeout decides the fight instead (I14).
			if m, err := nk.MatchGet(ctx, enc.MatchID); err == nil && m != nil {
				resp = startBattleResponse{MatchID: enc.MatchID, DeadlineUnix: enc.DeadlineUnix}
				return nil
			}
			return errBattleOver
		}
		matchID, err := nk.MatchCreate(ctx, battleModule, map[string]interface{}{"encounter_id": enc.ID})
		if err != nil {
			return fmt.Errorf("create battle match: %w", err)
		}
		enc.MatchID = matchID
		w, err := encounterWrite(enc, encObj.GetVersion())
		if err != nil {
			return err
		}
		if _, err := nk.StorageWrite(ctx, []*runtime.StorageWrite{w}); err != nil {
			return err // a competing open won: retry finds its match
		}
		resp = startBattleResponse{MatchID: matchID, DeadlineUnix: enc.DeadlineUnix}
		return nil
	})
	if err != nil {
		if errors.Is(err, errEncounterGone) || errors.Is(err, errBattleOver) {
			return "", err
		}
		if errors.Is(err, runtime.ErrStorageRejectedVersion) {
			return "", rpcutil.ErrConflictRetry
		}
		logger.Error("start_battle failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return "", rpcutil.ErrMarshal
	}
	return string(out), nil
}
