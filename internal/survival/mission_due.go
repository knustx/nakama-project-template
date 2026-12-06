package survival

import (
	"context"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
)

// The arrival of a march to a mission, applied by the worker while the player may be offline.
// The decision is arriveMission (mission.go); the homecoming is the ordinary expedition return
// (handleReturn), which grants the reward the party carries.

const (
	dueKindMissionArrive = "mission_arrive"

	notificationCodeMissionFought = 1010
)

// handleMissionArrive applies a mission march's arrival.
func handleMissionArrive(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, now time.Time) (duework.Effect, error) {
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
	if exp.Revision != p.Revision || exp.Phase != phaseMarching || exp.Kind != expMission {
		return duework.Effect{}, nil // Recalled since, or already applied.
	}
	expRules, known := rulesAt(exp.RuleRevision)
	if !known {
		return duework.Effect{}, fmt.Errorf("expedition %q was dispatched under unknown tuning revision %d", exp.ID, exp.RuleRevision)
	}

	// Advance to the due time, not to now: the party fights as the base stood when it arrived (I7).
	dueAt := time.Unix(w.DueAtUnix, 0)
	advanced, err := advanceTo(current, dueAt, rules)
	if err != nil {
		return duework.Effect{}, err
	}
	next, arrived, ok := arriveMission(advanced, p.ExpeditionID, p.Revision, dueAt, expRules)
	if !ok {
		return duework.Effect{}, nil
	}

	baseW, err := baseWrite(p.UserID, next, baseObj.GetVersion())
	if err != nil {
		return duework.Effect{}, err
	}
	returnW, err := scheduleReturn(p.UserID, arrived, now)
	if err != nil {
		return duework.Effect{}, err
	}
	return duework.Effect{
		Writes: []*runtime.StorageWrite{baseW, returnW},
		After: func() {
			publishRegion(logger, nk, arrived.X, arrived.Y, expRules)
			content := map[string]interface{}{"expedition_id": arrived.ID, "mission_id": arrived.MissionID, "outcome": arrived.Outcome}
			if arrived.Reward != nil {
				content["reward"] = arrived.Reward
			}
			notify(ctx, logger, nk, p.UserID, notificationCodeMissionFought, "Your party fought its mission", content)
		},
	}, nil
}
