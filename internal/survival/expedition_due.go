package survival

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// The timed steps of an expedition, applied by the due-work worker (package duework)
// while the player is offline. The decisions are the pure functions in expedition.go
// (arrive, finishReturn); the handlers here only read state, call them, and return the
// records to commit. Each handler returns an empty effect when the work is stale (the
// expedition was recalled since, or the step was already applied), and never commits:
// the worker commits the effect together with the delete of the due record (I8).

const (
	dueKindArrive = "expedition_arrive"
	dueKindReturn = "expedition_return"
	dueKindAttack = "expedition_attack"

	notificationCodeArrived  = 1003
	notificationCodeReturned = 1004
)

// duePayload names the expedition a step belongs to and the revision it was scheduled
// against. A recall bumps the revision, which makes the earlier step stale.
type duePayload struct {
	UserID       string `json:"user_id"`
	ExpeditionID string `json:"expedition_id"`
	Revision     int64  `json:"revision"`
	// Seed decides the fight at arrival. It is made on the server when the expedition is
	// dispatched and lives only here, in a record clients cannot read (I14).
	Seed         int64  `json:"seed,omitempty"`
	TargetUserID string `json:"target_user_id,omitempty"` // for an attack: the defender
}

// scheduleArrive and scheduleReturn return the writes that schedule a step. They go in
// the same commit as the transition that creates the step (I4). seq breaks ties
// between items due in the same second: here, the order they were scheduled in.
func scheduleArrive(userID string, exp expedition, now time.Time, seed int64) (*runtime.StorageWrite, error) {
	kind := dueKindArrive
	switch exp.Kind {
	case expAttack:
		kind = dueKindAttack
	case expMission:
		kind = dueKindMissionArrive
	}
	return scheduleStep(kind, userID, exp, exp.ArriveUnix, now, seed)
}

func scheduleReturn(userID string, exp expedition, now time.Time) (*runtime.StorageWrite, error) {
	return scheduleStep(dueKindReturn, userID, exp, exp.HomeUnix, now, 0)
}

func scheduleStep(kind, userID string, exp expedition, dueUnix int64, now time.Time, seed int64) (*runtime.StorageWrite, error) {
	return duework.Schedule(kind,
		[]string{userID, exp.ID, strconv.FormatInt(exp.Revision, 10)},
		time.Unix(dueUnix, 0), now.UnixNano(),
		duePayload{UserID: userID, ExpeditionID: exp.ID, Revision: exp.Revision, Seed: seed, TargetUserID: exp.TargetUserID})
}

// scheduleWrites wraps the due-work writes a command adds, so adapters read plainly.
func scheduleWrites(w ...*runtime.StorageWrite) []*runtime.StorageWrite { return w }

// readBase returns the player's base object and its decoded value, or a nil object when
// the player has no base.
func readBase(ctx context.Context, nk runtime.NakamaModule, userID string) (*api.StorageObject, base, error) {
	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{Collection: Collection, Key: worldID, UserID: userID}})
	if err != nil {
		return nil, base{}, fmt.Errorf("read base: %w", err)
	}
	obj := rpcutil.FindObject(objects, Collection, worldID)
	if obj == nil {
		return nil, base{}, nil
	}
	var b base
	if err := json.Unmarshal([]byte(obj.GetValue()), &b); err != nil {
		return nil, base{}, fmt.Errorf("decode base: %w", err)
	}
	return obj, b, nil
}

func baseWrite(userID string, b base, version string) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("marshal base: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      Collection,
		Key:             worldID,
		UserID:          userID,
		Value:           string(value),
		Version:         version,
		PermissionRead:  0, // Clients read their base through get_base, which leaves out the board's seed (I14).
		PermissionWrite: 0, // No client write.
	}, nil
}

func tileWrite(t tile, version string) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(t)
	if err != nil {
		return nil, fmt.Errorf("marshal tile: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      tileCollection,
		Key:             tileKey(t.X, t.Y),
		UserID:          "", // System-owned.
		Value:           string(value),
		Version:         version,
		PermissionRead:  0, // Players see tiles only through filtering RPCs.
		PermissionWrite: 0,
	}, nil
}

// readTile returns the tile at (x, y) and the version to write it with: the stored
// version, or "*" with a fresh tile when nobody has arrived there yet.
func readTile(ctx context.Context, nk runtime.NakamaModule, x, y int, rules tuning) (tile, string, error) {
	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{Collection: tileCollection, Key: tileKey(x, y), UserID: ""}})
	if err != nil {
		return tile{}, "", fmt.Errorf("read tile: %w", err)
	}
	obj := rpcutil.FindObject(objects, tileCollection, tileKey(x, y))
	if obj == nil {
		return newTile(x, y, rules), "*", nil
	}
	var t tile
	if err := json.Unmarshal([]byte(obj.GetValue()), &t); err != nil {
		return tile{}, "", fmt.Errorf("decode tile: %w", err)
	}
	return t, obj.GetVersion(), nil
}

func decodeDuePayload(logger runtime.Logger, w duework.Work) (duePayload, bool) {
	var p duePayload
	if err := json.Unmarshal(w.Payload, &p); err != nil {
		// A payload we cannot read will never become readable. Drop the item.
		logger.Error("Dropping %s due work with unreadable payload: %v", w.Kind, err)
		return duePayload{}, false
	}
	return p, true
}

// handleArrive applies an expedition's arrival at its tile.
func handleArrive(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, now time.Time) (duework.Effect, error) {
	p, ok := decodeDuePayload(logger, w)
	if !ok {
		return duework.Effect{}, nil
	}
	rules := defaultTuning() // the base's own economy advances under the current table
	baseObj, current, err := readBase(ctx, nk, p.UserID)
	if err != nil {
		return duework.Effect{}, err
	}
	if baseObj == nil {
		return duework.Effect{}, nil
	}
	idx, found := findExpedition(current, p.ExpeditionID)
	if !found {
		return duework.Effect{}, nil
	}
	exp := current.Expeditions[idx]
	if exp.Revision != p.Revision || exp.Phase != phaseMarching {
		return duework.Effect{}, nil // Recalled since, or already applied.
	}
	// The march resolves under the table that was in force when it was dispatched.
	expRules, known := rulesAt(exp.RuleRevision)
	if !known {
		return duework.Effect{}, fmt.Errorf("expedition %q was dispatched under unknown tuning revision %d", exp.ID, exp.RuleRevision)
	}

	t, tileVersion, err := readTile(ctx, nk, exp.X, exp.Y, expRules)
	if err != nil {
		return duework.Effect{}, err
	}

	// Advance to the due time, not to now: the base is as it was when the party arrived (I7).
	dueAt := time.Unix(w.DueAtUnix, 0)
	advanced, err := advanceTo(current, dueAt, rules)
	if err != nil {
		return duework.Effect{}, err
	}

	if needsEngagement(advanced, p.ExpeditionID, t, dueAt, expRules) {
		return engageEffect(ctx, logger, nk, p, advanced, baseObj.GetVersion(), t, dueAt, now, expRules)
	}

	next, nextTile, arrived, ok := arrive(advanced, p.ExpeditionID, p.Revision, t, dueAt, p.Seed, expRules)
	if !ok {
		return duework.Effect{}, nil
	}

	baseW, err := baseWrite(p.UserID, next, baseObj.GetVersion())
	if err != nil {
		return duework.Effect{}, err
	}
	tileW, err := tileWrite(nextTile, tileVersion)
	if err != nil {
		return duework.Effect{}, err
	}
	returnW, err := scheduleReturn(p.UserID, arrived, now)
	if err != nil {
		return duework.Effect{}, err
	}
	return duework.Effect{
		Writes: []*runtime.StorageWrite{baseW, tileW, returnW},
		After: func() {
			publishRegion(logger, nk, arrived.X, arrived.Y, expRules)
			notify(ctx, logger, nk, p.UserID, notificationCodeArrived, "Your expedition reached its tile",
				map[string]interface{}{"expedition_id": arrived.ID, "outcome": arrived.Outcome, "enemy_id": arrived.EnemyID, "resource": arrived.Resource, "cargo": arrived.Cargo, "dead": arrived.Dead, "wounded": arrived.Wounded})
		},
	}, nil
}

// handleReturn applies an expedition's homecoming.
func handleReturn(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, _ time.Time) (duework.Effect, error) {
	p, ok := decodeDuePayload(logger, w)
	if !ok {
		return duework.Effect{}, nil
	}
	rules := defaultTuning()
	baseObj, current, err := readBase(ctx, nk, p.UserID)
	if err != nil {
		return duework.Effect{}, err
	}
	if baseObj == nil {
		return duework.Effect{}, nil
	}
	expRules := rules
	if idx, found := findExpedition(current, p.ExpeditionID); found {
		var known bool
		if expRules, known = rulesAt(current.Expeditions[idx].RuleRevision); !known {
			return duework.Effect{}, fmt.Errorf("expedition %q was dispatched under unknown tuning revision %d", p.ExpeditionID, current.Expeditions[idx].RuleRevision)
		}
	}

	dueAt := time.Unix(w.DueAtUnix, 0)
	advanced, err := advanceTo(current, dueAt, rules)
	if err != nil {
		return duework.Effect{}, err
	}
	next, returned, ok := finishReturn(advanced, p.ExpeditionID, p.Revision, dueAt, expRules)
	if !ok {
		return duework.Effect{}, nil
	}
	baseW, err := baseWrite(p.UserID, next, baseObj.GetVersion())
	if err != nil {
		return duework.Effect{}, err
	}
	return duework.Effect{
		Writes:  []*runtime.StorageWrite{baseW},
		Deletes: []*runtime.StorageDelete{markerDelete(markerMarch, p.UserID, p.ExpeditionID)},
		After: func() {
			publishRegion(logger, nk, returned.X, returned.Y, expRules)
			notify(ctx, logger, nk, p.UserID, notificationCodeReturned, "Your expedition is home",
				map[string]interface{}{"expedition_id": returned.ID, "resource": returned.Resource, "cargo": returned.Cargo})
		},
	}, nil
}

// notify sends a persistent notification after a commit. A failure is only logged: the
// state is already committed, and a client that misses the message reads it from its base.
func notify(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, userID string, code int, subject string, content map[string]interface{}) {
	if err := nk.NotificationsSend(ctx, []*runtime.NotificationSend{{
		Code:       code,
		Content:    content,
		Persistent: true,
		Sender:     "", // Server sent.
		Subject:    subject,
		UserID:     userID,
	}}); err != nil {
		logger.Warn("NotificationsSend error after commit: %v", err)
	}
}
