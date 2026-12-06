package survival

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
)

// The alliance's Nakama group is a mirror of the alliance record, kept for what groups are for
// (chat channels, the console). It is not a second source of truth: nothing in the game asks the
// group who belongs or what they may do.
//
// A mirror that only ran after the commit could be lost for ever by a crash between the commit
// and the call. So every command that changes the roster schedules one item of due work in the
// same commit (I4), and the worker brings the group in line with the record as it stands when the
// item runs. That makes the work idempotent and order-free: it never replays a past change, so a
// delayed or repeated item can only move the group toward the truth. A group call that fails
// fails the item, which the worker retries and finally parks, so a failure is never silent.

const dueKindAllianceMirror = "alliance_mirror"

// Group states in Nakama: 0 superadmin, 1 admin, 2 member, 3 join request.
const (
	groupSuperadmin = 0
	groupMember     = 2
)

// groupMember is one user of the group, as the mirror sees it.
type groupSeat struct {
	UserID string
	State  int
}

// mirrorStep is one change to the group.
type mirrorStep struct {
	Action string // "join", "promote", "kick" or "delete"
	UserID string
}

// mirrorPlan is what to do to a group so that it matches the alliance record. A missing record
// (nil) means the alliance no longer exists, so the group goes too. The order matters: members are
// added first, then the leader is raised to superadmin (so the group is never without one), and
// only then are the people the record does not list removed. A promotion moves a seat one step up,
// so a member needs two to reach superadmin; the plan has as many steps as it takes.
func mirrorPlan(rec *allianceRecord, seats []groupSeat) []mirrorStep {
	if rec == nil {
		return []mirrorStep{{Action: "delete"}}
	}
	state := make(map[string]int, len(seats))
	for _, s := range seats {
		state[s.UserID] = s.State
	}
	var steps []mirrorStep
	for _, id := range rec.Members {
		if _, in := state[id]; !in {
			steps = append(steps, mirrorStep{Action: "join", UserID: id})
			state[id] = groupMember
		}
	}
	for st := state[rec.Leader]; st > groupSuperadmin; st-- {
		steps = append(steps, mirrorStep{Action: "promote", UserID: rec.Leader})
	}
	for _, s := range seats {
		if !slices.Contains(rec.Members, s.UserID) {
			steps = append(steps, mirrorStep{Action: "kick", UserID: s.UserID})
		}
	}
	return steps
}

// mirrorKey says which item belongs to which version of the record. Each roster change bumps the
// record's revision, so each gets its own item; a dissolved alliance has no record left to ask,
// and happens once.
func mirrorKey(groupID string, rec *allianceRecord) []string {
	if rec == nil {
		return []string{groupID, "gone"}
	}
	return []string{groupID, "r" + strconv.FormatInt(rec.Revision, 10)}
}

// scheduleMirror returns the write that schedules a mirror pass, for the commit that changes the
// record. Pass the record as it will be after the commit, or nil if it is being deleted.
func scheduleMirror(groupID string, rec *allianceRecord, now time.Time) (*runtime.StorageWrite, error) {
	return duework.Schedule(dueKindAllianceMirror, mirrorKey(groupID, rec), now, now.UnixNano(), duePayload{UserID: groupID})
}

// handleAllianceMirror runs one mirror pass. It changes the group, not the game's records, and
// returns an empty effect, which makes the worker delete the item once it has succeeded.
func handleAllianceMirror(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, _ time.Time) (duework.Effect, error) {
	p, ok := decodeDuePayload(logger, w)
	if !ok {
		return duework.Effect{}, nil
	}
	groupID := p.UserID
	if !validUserID(groupID) {
		return duework.Effect{}, nil // not a group ID: nothing to mirror, and retrying cannot help
	}
	c := caller{ctx: ctx, nk: nk, logger: logger}
	var rec *allianceRecord
	if _, a, err := readAlliance(c, groupID); err == nil {
		rec = &a
	} else if !errors.Is(err, errAllianceNotFound) {
		return duework.Effect{}, err
	}

	seats, err := groupSeats(ctx, nk, groupID)
	if err != nil {
		if rec == nil && errors.Is(err, runtime.ErrGroupNotFound) {
			return duework.Effect{}, nil // already gone
		}
		return duework.Effect{}, err
	}
	for _, step := range mirrorPlan(rec, seats) {
		if err := applyMirrorStep(ctx, nk, groupID, step); err != nil {
			if step.Action == "delete" && errors.Is(err, runtime.ErrGroupNotFound) {
				continue
			}
			return duework.Effect{}, fmt.Errorf("mirror %s %s in %s: %w", step.Action, step.UserID, groupID, err)
		}
	}
	return duework.Effect{}, nil
}

func applyMirrorStep(ctx context.Context, nk runtime.NakamaModule, groupID string, s mirrorStep) error {
	switch s.Action {
	case "delete":
		return nk.GroupDelete(ctx, groupID)
	case "join":
		account, err := nk.AccountGetId(ctx, s.UserID)
		if err != nil {
			return err
		}
		return nk.GroupUserJoin(ctx, groupID, s.UserID, account.GetUser().GetUsername())
	case "promote":
		return nk.GroupUsersPromote(ctx, "", groupID, []string{s.UserID})
	case "kick":
		// An empty caller makes the call authoritative: the game has decided who may remove whom.
		return nk.GroupUsersKick(ctx, "", groupID, []string{s.UserID})
	}
	return fmt.Errorf("unknown mirror action %q", s.Action)
}

// groupSeats lists every user of the group.
func groupSeats(ctx context.Context, nk runtime.NakamaModule, groupID string) ([]groupSeat, error) {
	var out []groupSeat
	cursor := ""
	for {
		users, next, err := nk.GroupUsersList(ctx, groupID, groupPageSize, nil, cursor)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			out = append(out, groupSeat{UserID: u.GetUser().GetId(), State: int(u.GetState().GetValue())})
		}
		if next == "" {
			return out, nil
		}
		cursor = next
	}
}
