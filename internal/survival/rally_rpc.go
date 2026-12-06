package survival

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// The rally commands and the worker step that resolves a rally at its deadline. A rally
// touches several players' bases at once, so every one of them is written under the
// version it was read at, in one commit: a competing change to any of them makes the
// commit fail and it is retried from the reads (I4).

const (
	rallyCollection = "rally"

	rpcIDLaunchRally = "launch_rally"
	rpcIDJoinRally   = "join_rally"
	rpcIDCancelRally = "cancel_rally"

	dueKindRally = "rally_launch"

	notificationCodeRallyResolved = 1007
)

type rallyOutcomeView struct {
	RallyID          string `json:"rally_id"`
	JoinDeadlineUnix int64  `json:"join_deadline_unix,omitempty"`
}

// rallyWrite is the write of a rally record under version. Rally records are system-owned
// and read-0: players see them only through RPCs.
func rallyWrite(r rally, version string) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("marshal rally: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      rallyCollection,
		Key:             r.ID,
		UserID:          "",
		Value:           string(value),
		Version:         version,
		PermissionRead:  0,
		PermissionWrite: 0,
	}, nil
}

// readRallyRecord reads a rally from storage. It returns a nil object when there is none.
func readRallyRecord(ctx context.Context, nk runtime.NakamaModule, id string) (*api.StorageObject, rally, error) {
	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{Collection: rallyCollection, Key: id, UserID: ""}})
	if err != nil {
		return nil, rally{}, fmt.Errorf("read rally: %w", err)
	}
	obj := rpcutil.FindObject(objects, rallyCollection, id)
	if obj == nil {
		return nil, rally{}, nil
	}
	var r rally
	if err := json.Unmarshal([]byte(obj.GetValue()), &r); err != nil {
		return nil, rally{}, fmt.Errorf("decode rally: %w", err)
	}
	return obj, r, nil
}

func readRally(c caller, id string) (*api.StorageObject, rally, error) {
	if !validRallyID(id) {
		return nil, rally{}, errRallyNotFound // never a storage read of a string a client made up
	}
	obj, r, err := readRallyRecord(c.ctx, c.nk, id)
	if err != nil {
		return nil, rally{}, err
	}
	if obj == nil {
		return nil, rally{}, errRallyNotFound
	}
	return obj, r, nil
}

// scheduleRally returns the write that schedules the rally's resolution at its deadline.
func scheduleRally(leaderID string, r rally, now time.Time, seed int64) (*runtime.StorageWrite, error) {
	return duework.Schedule(dueKindRally, []string{r.ID}, time.Unix(r.JoinDeadlineUnix, 0), now.UnixNano(),
		duePayload{UserID: leaderID, ExpeditionID: r.ID, Seed: seed, TargetUserID: r.TargetUserID})
}

func launchRallyRule(c caller, b base, req launchRallyRequest, now time.Time, rules tuning) (base, any, also, error) {
	allianceObj, alliance, err := ownAlliance(c, b)
	if err != nil {
		return b, nil, also{}, err
	}
	if _, err := requireRole(alliance, c.userID, actLaunchRally, rules); err != nil {
		return b, nil, also{}, err
	}
	guard, err := guardAlliance(allianceObj, alliance)
	if err != nil {
		return b, nil, also{}, err
	}
	targetObj, target, err := readTarget(c, req.TargetUserID)
	if err != nil {
		return b, nil, also{}, err
	}
	next, hit, r, err := newRally(b, target, c.userID, req, now, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	seed, err := newSeed()
	if err != nil {
		return b, nil, also{}, err
	}
	rallyW, err := rallyWrite(r, "*")
	if err != nil {
		return b, nil, also{}, err
	}
	dueW, err := scheduleRally(c.userID, r, now, seed)
	if err != nil {
		return b, nil, also{}, err
	}
	targetW, err := baseWrite(req.TargetUserID, hit, targetObj.GetVersion())
	if err != nil {
		return b, nil, also{}, err
	}
	return next, rallyOutcomeView{RallyID: r.ID, JoinDeadlineUnix: r.JoinDeadlineUnix}, also{Writes: scheduleWrites(rallyW, dueW, targetW, guard)}, nil
}

func joinRallyRule(c caller, b base, req joinRallyRequest, now time.Time, rules tuning) (base, any, also, error) {
	rallyObj, r, err := readRally(c, req.RallyID)
	if err != nil {
		return b, nil, also{}, err
	}
	if b.AllianceID != r.AllianceID {
		return b, nil, also{}, errWrongAlliance
	}
	allianceObj, a, err := readAlliance(c, r.AllianceID)
	if err != nil {
		return b, nil, also{}, err
	}
	if _, err := requireRole(a, c.userID, actJoinRally, rules); err != nil {
		return b, nil, also{}, err
	}
	guard, err := guardAlliance(allianceObj, a)
	if err != nil {
		return b, nil, also{}, err
	}
	_, target, err := readTarget(c, r.TargetUserID)
	if err != nil {
		return b, nil, also{}, err
	}
	next, nextRally, err := joinRally(b, c.userID, r, req, target, maxRallyMembers(a.Level, rules), now, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	w, err := rallyWrite(nextRally, rallyObj.GetVersion())
	if err != nil {
		return b, nil, also{}, err
	}
	return next, rallyOutcomeView{RallyID: r.ID, JoinDeadlineUnix: r.JoinDeadlineUnix}, also{Writes: scheduleWrites(w, guard)}, nil
}

type cancelRallyRequest struct {
	RequestID string `json:"request_id"`
	RallyID   string `json:"rally_id"`
}

// cancelRallyRule calls a rally off. It changes every member's base, and the target's, so
// all are written under the versions they were read at. Other members' bases are not
// advanced: only their mustering expedition changes, and moving another player's base
// forward past a step that has not been applied would break the settling rule for them.
func cancelRallyRule(c caller, b base, req cancelRallyRequest, now time.Time, rules tuning) (base, any, also, error) {
	rallyObj, r, err := readRally(c, req.RallyID)
	if err != nil {
		return b, nil, also{}, err
	}
	var guard *runtime.StorageWrite
	if c.userID != r.LeaderID {
		// An officer may call it off, judged by the alliance record as it stands now, and held to
		// that record until the commit so a demotion in between cannot be overtaken.
		obj, a, err := readAlliance(c, r.AllianceID)
		if err != nil {
			return b, nil, also{}, errNotRallyLeader
		}
		if _, err := requireRole(a, c.userID, actLaunchRally, rules); err != nil {
			return b, nil, also{}, errNotRallyLeader
		}
		if guard, err = guardAlliance(obj, a); err != nil {
			return b, nil, also{}, err
		}
	}

	members := map[string]base{c.userID: b}
	versions := map[string]string{}
	for _, m := range r.Members {
		if m.UserID == c.userID {
			continue
		}
		obj, mb, err := readBase(c.ctx, c.nk, m.UserID)
		if err != nil {
			return b, nil, also{}, err
		}
		if obj != nil {
			members[m.UserID], versions[m.UserID] = mb, obj.GetVersion()
		}
	}
	var def *base
	var defVersion string
	if obj, tb, err := readBase(c.ctx, c.nk, r.TargetUserID); err != nil {
		return b, nil, also{}, err
	} else if obj != nil {
		def, defVersion = &tb, obj.GetVersion()
	}

	nextMembers, nextDef, outcomes, err := cancelRally(r, members, def, now)
	if err != nil {
		return b, nil, also{}, err
	}

	var extra also
	for id, mb := range nextMembers {
		if id == c.userID {
			continue
		}
		w, err := baseWrite(id, mb, versions[id])
		if err != nil {
			return b, nil, also{}, err
		}
		extra.Writes = append(extra.Writes, w)
	}
	if nextDef != nil {
		w, err := baseWrite(r.TargetUserID, *nextDef, defVersion)
		if err != nil {
			return b, nil, also{}, err
		}
		extra.Writes = append(extra.Writes, w)
	}
	for _, o := range outcomes {
		home, err := scheduleReturn(o.UserID, o.Expedition, now)
		if err != nil {
			return b, nil, also{}, err
		}
		extra.Writes = append(extra.Writes, home)
	}
	if guard != nil {
		extra.Writes = append(extra.Writes, guard)
	}
	extra.Deletes = []*runtime.StorageDelete{{Collection: rallyCollection, Key: r.ID, Version: rallyObj.GetVersion()}}
	return nextMembers[c.userID], rallyOutcomeView{RallyID: r.ID}, extra, nil
}

// handleRallyLaunch resolves a rally at its deadline. It reads every member's base and the
// target's, advances each to the deadline (I7: a member's own commands were held back from
// going past it), runs the one combined fight, and commits every base, the return of each
// party, and the removal of the rally together, each base under the version it was read at.
func handleRallyLaunch(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, now time.Time) (duework.Effect, error) {
	p, ok := decodeDuePayload(logger, w)
	if !ok {
		return duework.Effect{}, nil
	}
	rallyObj, r, err := readRallyRecord(ctx, nk, p.ExpeditionID)
	if err != nil || rallyObj == nil {
		return duework.Effect{}, err // gone: resolved or cancelled already
	}
	rules := defaultTuning()
	dueAt := time.Unix(w.DueAtUnix, 0)

	members := map[string]base{}
	versions := map[string]string{}
	for _, m := range r.Members {
		obj, mb, err := readBase(ctx, nk, m.UserID)
		if err != nil {
			return duework.Effect{}, err
		}
		if obj != nil {
			advanced, err := advanceTo(mb, dueAt, rules)
			if err != nil {
				return duework.Effect{}, err
			}
			members[m.UserID], versions[m.UserID] = advanced, obj.GetVersion()
		}
	}
	var def *base
	var defVersion string
	if obj, tb, err := readBase(ctx, nk, r.TargetUserID); err != nil {
		return duework.Effect{}, err
	} else if obj != nil {
		advanced, err := advanceTo(tb, dueAt, rules)
		if err != nil {
			return duework.Effect{}, err
		}
		def, defVersion = &advanced, obj.GetVersion()
	}

	// The fight is under the table the rally launched with; the bases' own economies advance
	// under the current one.
	fightRules, known := rulesAt(r.RuleRevision)
	if !known {
		return duework.Effect{}, fmt.Errorf("rally %q was launched under unknown tuning revision %d", r.ID, r.RuleRevision)
	}
	nextMembers, nextDef, outcomes := resolveRally(r, members, def, dueAt, p.Seed, fightRules)

	var writes []*runtime.StorageWrite
	for _, o := range outcomes {
		bw, err := baseWrite(o.UserID, nextMembers[o.UserID], versions[o.UserID])
		if err != nil {
			return duework.Effect{}, err
		}
		home, err := scheduleReturn(o.UserID, o.Expedition, now)
		if err != nil {
			return duework.Effect{}, err
		}
		writes = append(writes, bw, home)
	}
	if nextDef != nil {
		dw, err := baseWrite(r.TargetUserID, *nextDef, defVersion)
		if err != nil {
			return duework.Effect{}, err
		}
		writes = append(writes, dw)
	}

	return duework.Effect{
		Writes:  writes,
		Deletes: []*runtime.StorageDelete{{Collection: rallyCollection, Key: r.ID, Version: rallyObj.GetVersion()}},
		After: func() {
			for _, o := range outcomes {
				notify(ctx, logger, nk, o.UserID, notificationCodeRallyResolved, "Your alliance's rally has landed",
					map[string]interface{}{"rally_id": r.ID, "outcome": o.Expedition.Outcome, "dead": o.Expedition.Dead, "wounded": o.Expedition.Wounded, "loot": o.Expedition.Loot})
			}
			if nextDef != nil {
				notify(ctx, logger, nk, r.TargetUserID, notificationCodeRaided, "Your base was attacked",
					map[string]interface{}{"attacker_id": r.LeaderID, "outcome": nextDef.Reports[len(nextDef.Reports)-1].Outcome})
			}
		},
	}, nil
}

func registerRally(initializer runtime.Initializer, worker *duework.Worker) error {
	worker.Handle(dueKindRally, handleRallyLaunch)
	if err := initializer.RegisterRpc(rpcIDLaunchRally, commandRPC(rpcIDLaunchRally, func(r launchRallyRequest) string { return r.RequestID }, launchRallyRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDJoinRally, commandRPC(rpcIDJoinRally, func(r joinRallyRequest) string { return r.RequestID }, joinRallyRule)); err != nil {
		return err
	}
	return initializer.RegisterRpc(rpcIDCancelRally, commandRPC(rpcIDCancelRally, func(r cancelRallyRequest) string { return r.RequestID }, cancelRallyRule))
}
