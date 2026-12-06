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

	"github.com/knustx/nakama-project-template/internal/exposure"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// The alliance commands. The alliance record is the truth for membership and roles
// (alliance.go): each command reads it, checks the caller against it, changes it through a pure
// rule, and writes it back under the version it read, in the same commit as the caller's base. A
// competing change to the record makes the commit fail and the command run again from the
// reads, so nothing needs retry ordering to stay right.
//
// The Nakama group is a mirror, kept in line by durable due work scheduled in the same commit as
// each roster change (alliance_mirror.go), and only for what groups are for: nothing in the game
// asks the group who belongs or what they may do.

const (
	allianceCollection = "alliance"

	rpcIDCreateAlliance = "create_alliance"
	rpcIDJoinAlliance   = "join_alliance"
	rpcIDLeaveAlliance  = "leave_alliance"
	rpcIDKickMember     = "kick_member"
	rpcIDPromoteMember  = "promote_member"
	rpcIDDemoteMember   = "demote_member"
	rpcIDTransfer       = "transfer_leadership"
	rpcIDStartProject   = "start_project"
	rpcIDContribute     = "contribute"
	rpcIDGetAlliance    = "get_alliance"

	groupPageSize = 100
)

// allianceWrite is the write of an alliance record under version. Alliance records are
// system-owned and read-0: clients see an alliance only through RPCs.
func allianceWrite(a allianceRecord, version string) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("marshal alliance: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      allianceCollection,
		Key:             a.GroupID,
		UserID:          "",
		Value:           string(value),
		Version:         version,
		PermissionRead:  0,
		PermissionWrite: 0,
	}, nil
}

// guardAlliance returns a write that rewrites the alliance record exactly as it was read, under
// the version it was read at. A command that decided something from the roster (this player is
// an officer, this player is a member) adds it to its commit, so the commit fails, and the
// command retries, if the roster changed in between: a demotion or a removal cannot be
// overtaken by a command that read the old roster. Nothing changes in the record itself.
func guardAlliance(obj *api.StorageObject, a allianceRecord) (*runtime.StorageWrite, error) {
	return allianceWrite(a, obj.GetVersion())
}

// readAlliance returns the alliance record for a group and its object, for the version.
func readAlliance(c caller, groupID string) (*api.StorageObject, allianceRecord, error) {
	if !validUserID(groupID) { // a group ID is a UUID, like a user ID
		return nil, allianceRecord{}, errAllianceNotFound
	}
	objects, err := c.nk.StorageRead(c.ctx, []*runtime.StorageRead{{Collection: allianceCollection, Key: groupID, UserID: ""}})
	if err != nil {
		return nil, allianceRecord{}, fmt.Errorf("read alliance: %w", err)
	}
	obj := rpcutil.FindObject(objects, allianceCollection, groupID)
	if obj == nil {
		return nil, allianceRecord{}, errAllianceNotFound
	}
	var a allianceRecord
	if err := json.Unmarshal([]byte(obj.GetValue()), &a); err != nil {
		return nil, allianceRecord{}, fmt.Errorf("decode alliance: %w", err)
	}
	return obj, a, nil
}

// ownAlliance reads the record of the alliance the caller's base says they belong to. The
// cache only says where to look: the caller is checked against the record that comes back.
func ownAlliance(c caller, b base) (*api.StorageObject, allianceRecord, error) {
	if b.AllianceID == "" {
		return nil, allianceRecord{}, errNotInAlliance
	}
	return readAlliance(c, b.AllianceID)
}

// mapGroupError turns a group call's error into a client error where the client should see
// one, and leaves anything else to be logged as an internal failure.
func mapGroupError(err error) error {
	switch {
	case errors.Is(err, runtime.ErrGroupFull):
		return errAllianceFull
	case errors.Is(err, runtime.ErrGroupNotFound):
		return errAllianceNotFound
	case errors.Is(err, runtime.ErrGroupNameInUse):
		return errNameTaken
	case errors.Is(err, runtime.ErrGroupPermissionDenied):
		return errNoPermission
	}
	return err
}

// groupRequestID reads the request ID that a group was created for from its metadata.
func groupRequestID(metadata string) string {
	var m struct {
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal([]byte(metadata), &m) != nil {
		return ""
	}
	return m.RequestID
}

type createAllianceRequest struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
}

type allianceOutcome struct {
	AllianceID string `json:"alliance_id,omitempty"`
}

// findOrCreateGroup returns the group this request created, making it only if the caller has
// none for it yet. A group is stamped with the request ID, so a retry after a failed commit, or
// after a crash between creating the group and committing, finds it again and no orphan is
// left behind.
func findOrCreateGroup(c caller, req createAllianceRequest, rules tuning) (string, error) {
	leader := 0 // the group's own superadmin state, which a creator always has
	cursor := ""
	for {
		groups, next, err := c.nk.UserGroupsList(c.ctx, c.userID, groupPageSize, &leader, cursor)
		if err != nil {
			return "", mapGroupError(err)
		}
		for _, g := range groups {
			if groupRequestID(g.GetGroup().GetMetadata()) == req.RequestID {
				return g.GetGroup().GetId(), nil
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	g, err := c.nk.GroupCreate(c.ctx, c.userID, req.Name, c.userID, "", "", "", true,
		map[string]interface{}{"request_id": req.RequestID}, rules.AllianceMaxMembers)
	if err != nil {
		return "", mapGroupError(err)
	}
	return g.GetId(), nil
}

func createAllianceRule(c caller, b base, req createAllianceRequest, now time.Time, rules tuning) (base, any, also, error) {
	if !validAllianceName(req.Name) {
		return b, nil, also{}, errBadName
	}
	if b.AllianceID != "" {
		return b, nil, also{}, errAlreadyInAlliance
	}
	next, err := charge(b, rules.AllianceCreateCost)
	if err != nil {
		return b, nil, also{}, err
	}
	groupID, err := findOrCreateGroup(c, req, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	next = joinedBase(next, groupID, now)
	record, err := allianceWrite(newAlliance(groupID, c.userID), "*")
	if err != nil {
		return b, nil, also{}, err
	}
	markers, err := ownerMarkerWrites(c.userID, next, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	created := newAlliance(groupID, c.userID)
	mirrorW, err := scheduleMirror(groupID, &created, now)
	if err != nil {
		return b, nil, also{}, err
	}
	return next, allianceOutcome{AllianceID: groupID}, also{Writes: append(scheduleWrites(record, mirrorW), markers...)}, nil
}

type joinAllianceRequest struct {
	RequestID  string `json:"request_id"`
	AllianceID string `json:"alliance_id"`
}

func joinAllianceRule(c caller, b base, req joinAllianceRequest, now time.Time, rules tuning) (base, any, also, error) {
	if b.AllianceID != "" && b.AllianceID != req.AllianceID {
		return b, nil, also{}, errAlreadyInAlliance
	}
	obj, a, err := readAlliance(c, req.AllianceID)
	if err != nil {
		return b, nil, also{}, err
	}
	nextAlliance, changed, err := joinRoster(a, c.userID, now.Unix(), rules)
	if err != nil {
		return b, nil, also{}, err
	}
	next := joinedBase(b, req.AllianceID, now)

	var extra also
	if changed {
		w, err := allianceWrite(nextAlliance, obj.GetVersion())
		if err != nil {
			return b, nil, also{}, err
		}
		mirrorW, err := scheduleMirror(a.GroupID, &nextAlliance, now)
		if err != nil {
			return b, nil, also{}, err
		}
		extra.Writes = scheduleWrites(w, mirrorW)
	}
	markers, err := ownerMarkerWrites(c.userID, next, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	extra.Writes = append(extra.Writes, markers...)
	return next, allianceOutcome{AllianceID: req.AllianceID}, extra, nil
}

type leaveAllianceRequest struct {
	RequestID  string `json:"request_id"`
	AllianceID string `json:"alliance_id"`
}

// leaveAllianceRule removes the caller from the roster in the same commit that clears their
// cache. The leader can only leave alone, which dissolves the alliance: the record is deleted
// under the version it was read at, so a join that raced it is not lost but retried.
func leaveAllianceRule(c caller, b base, req leaveAllianceRequest, now time.Time, rules tuning) (base, any, also, error) {
	gid := req.AllianceID
	if b.AllianceID != "" && b.AllianceID != gid {
		return b, nil, also{}, errNotInAlliance
	}
	left := leaveAlliance(b)
	markers, err := ownerMarkerWrites(c.userID, left, rules)
	if err != nil {
		return b, nil, also{}, err
	}

	obj, a, err := readAlliance(c, gid)
	if err != nil {
		if errors.Is(err, errAllianceNotFound) && b.AllianceID == gid {
			// The alliance is gone and the cache is stale: just clear it.
			return left, allianceOutcome{}, also{Writes: markers}, nil
		}
		return b, nil, also{}, err
	}
	if _, member := roleOf(a, c.userID); !member {
		if b.AllianceID == gid { // the cache was stale
			return left, allianceOutcome{}, also{Writes: markers}, nil
		}
		return b, nil, also{}, errNotInAlliance
	}

	nextAlliance, dissolved, err := leaveRoster(a, c.userID)
	if err != nil {
		return b, nil, also{}, err
	}
	var extra also
	if dissolved {
		extra.Deletes = []*runtime.StorageDelete{{Collection: allianceCollection, Key: gid, Version: obj.GetVersion()}}
		mirrorW, err := scheduleMirror(gid, nil, now)
		if err != nil {
			return b, nil, also{}, err
		}
		extra.Writes = scheduleWrites(mirrorW)
	} else {
		w, err := allianceWrite(nextAlliance, obj.GetVersion())
		if err != nil {
			return b, nil, also{}, err
		}
		mirrorW, err := scheduleMirror(gid, &nextAlliance, now)
		if err != nil {
			return b, nil, also{}, err
		}
		extra.Writes = scheduleWrites(w, mirrorW)
	}
	extra.Writes = append(extra.Writes, markers...)
	return left, allianceOutcome{}, extra, nil
}

type memberRequest struct {
	RequestID    string `json:"request_id"`
	TargetUserID string `json:"target_user_id"`
}

type memberOutcome struct {
	TargetUserID string `json:"target_user_id"`
	Role         string `json:"role"`
}

// kickMemberRule removes a member the caller outranks. The roster change, the rejoin bar, and
// the target's cleared cache commit together, each under its version, so the removal cannot be
// undone by the target joining again at once, and no command of theirs can slip in between.
func kickMemberRule(c caller, b base, req memberRequest, now time.Time, rules tuning) (base, any, also, error) {
	if !validUserID(req.TargetUserID) {
		return b, nil, also{}, errNotAMember
	}
	obj, a, err := ownAlliance(c, b)
	if err != nil {
		return b, nil, also{}, err
	}
	if _, err := requireRole(a, c.userID, actKick, rules); err != nil {
		return b, nil, also{}, err
	}
	nextAlliance, err := kickFromRoster(a, c.userID, req.TargetUserID, now.Unix(), rules)
	if err != nil {
		return b, nil, also{}, err
	}
	allianceW, err := allianceWrite(nextAlliance, obj.GetVersion())
	if err != nil {
		return b, nil, also{}, err
	}
	mirrorW, err := scheduleMirror(a.GroupID, &nextAlliance, now)
	if err != nil {
		return b, nil, also{}, err
	}
	writes := scheduleWrites(allianceW, mirrorW)

	if targetObj, target, err := readBase(c.ctx, c.nk, req.TargetUserID); err != nil {
		return b, nil, also{}, err
	} else if targetObj != nil {
		cleared := leaveAlliance(target)
		cleared.Revision++
		targetW, err := baseWrite(req.TargetUserID, cleared, targetObj.GetVersion())
		if err != nil {
			return b, nil, also{}, err
		}
		markers, err := ownerMarkerWrites(req.TargetUserID, cleared, rules)
		if err != nil {
			return b, nil, also{}, err
		}
		writes = append(writes, targetW)
		writes = append(writes, markers...)
	}
	return b, memberOutcome{TargetUserID: req.TargetUserID, Role: "removed"}, also{Writes: writes}, nil
}

// roleChangeRule is the shape of promote, demote, and transfer: change the record, write it under
// its version, and say what the target's role now is.
func roleChangeRule(action string, mirrored bool, change func(allianceRecord, string, string) (allianceRecord, bool, error)) rule[memberRequest] {
	return func(c caller, b base, req memberRequest, now time.Time, rules tuning) (base, any, also, error) {
		obj, a, err := ownAlliance(c, b)
		if err != nil {
			return b, nil, also{}, err
		}
		if _, err := requireRole(a, c.userID, action, rules); err != nil {
			return b, nil, also{}, err
		}
		next, changed, err := change(a, c.userID, req.TargetUserID)
		if err != nil {
			return b, nil, also{}, err
		}
		var extra also
		if changed {
			w, err := allianceWrite(next, obj.GetVersion())
			if err != nil {
				return b, nil, also{}, err
			}
			extra.Writes = scheduleWrites(w)
			if mirrored { // only leadership is mirrored: the group has no admin tier of ours
				mirrorW, err := scheduleMirror(next.GroupID, &next, now)
				if err != nil {
					return b, nil, also{}, err
				}
				extra.Writes = append(extra.Writes, mirrorW)
			}
		}
		role, _ := roleOf(next, req.TargetUserID)
		return b, memberOutcome{TargetUserID: req.TargetUserID, Role: roleNames[role]}, extra, nil
	}
}

var (
	promoteMemberRule = roleChangeRule(actPromote, false, func(a allianceRecord, _, target string) (allianceRecord, bool, error) {
		return promoteAdmin(a, target)
	})
	demoteMemberRule = roleChangeRule(actPromote, false, func(a allianceRecord, _, target string) (allianceRecord, bool, error) {
		return demoteAdmin(a, target)
	})
	transferLeadershipRule = roleChangeRule(actTransfer, true, func(a allianceRecord, from, to string) (allianceRecord, bool, error) {
		next, err := transferLeader(a, from, to)
		return next, err == nil, err
	})
)

type projectOutcome struct {
	ProjectID string `json:"project_id"`
}

func startProjectRule(c caller, b base, req startProjectRequest, _ time.Time, rules tuning) (base, any, also, error) {
	obj, a, err := ownAlliance(c, b)
	if err != nil {
		return b, nil, also{}, err
	}
	if _, err := requireRole(a, c.userID, actStartProject, rules); err != nil {
		return b, nil, also{}, err
	}
	next, err := startProject(a, req.ProjectID, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	w, err := allianceWrite(next, obj.GetVersion())
	if err != nil {
		return b, nil, also{}, err
	}
	return b, projectOutcome{ProjectID: req.ProjectID}, also{Writes: scheduleWrites(w)}, nil
}

// contributeRule gives resources to the alliance's project. The caller is checked against the
// record, and the record is written under the version that check read, so a removal that
// commits first makes this commit conflict and run again against the new roster, instead of
// crediting someone who has just been removed.
func contributeRule(c caller, b base, req contributeRequest, _ time.Time, rules tuning) (base, any, also, error) {
	obj, a, err := ownAlliance(c, b)
	if err != nil {
		return b, nil, also{}, err
	}
	if _, err := requireRole(a, c.userID, actContribute, rules); err != nil {
		return b, nil, also{}, err
	}
	next, nextAlliance, out, err := contribute(b, a, req, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	w, err := allianceWrite(nextAlliance, obj.GetVersion())
	if err != nil {
		return b, nil, also{}, err
	}
	return next, out, also{Writes: scheduleWrites(w)}, nil
}

// rpcGetAlliance shows a member their alliance: the roster and roles, the level, the project.
func rpcGetAlliance(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	if len(payload) > 0 {
		return "", rpcutil.ErrNoInputAllowed
	}
	baseObj, b, err := readBase(ctx, nk, userID)
	if err != nil {
		logger.Error("get_alliance failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	if baseObj == nil {
		return "", errBaseMissing
	}
	c := caller{ctx: ctx, nk: nk, logger: logger, userID: userID}
	_, a, err := ownAlliance(c, b)
	if err != nil {
		if rtErr, ok := rpcutil.ClientError(err); ok {
			return "", rtErr
		}
		logger.Error("get_alliance failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	view, err := viewFor(a, userID)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(view)
	if err != nil {
		return "", rpcutil.ErrMarshal
	}
	return string(out), nil
}

// rpcHandler is the shape of an RPC function.
type rpcHandler = func(context.Context, runtime.Logger, *sql.DB, runtime.NakamaModule, string) (string, error)

// registerAlliance registers the alliance RPCs and closes the direct group APIs, which would
// let a client skip every rule above.
func registerAlliance(initializer runtime.Initializer) error {
	register := func(id string, handler rpcHandler) error { return initializer.RegisterRpc(id, handler) }
	for _, r := range []struct {
		id      string
		handler rpcHandler
	}{
		{rpcIDCreateAlliance, commandRPC(rpcIDCreateAlliance, func(r createAllianceRequest) string { return r.RequestID }, createAllianceRule)},
		{rpcIDJoinAlliance, commandRPC(rpcIDJoinAlliance, func(r joinAllianceRequest) string { return r.RequestID }, joinAllianceRule)},
		{rpcIDLeaveAlliance, commandRPC(rpcIDLeaveAlliance, func(r leaveAllianceRequest) string { return r.RequestID }, leaveAllianceRule)},
		{rpcIDKickMember, commandRPC(rpcIDKickMember, func(r memberRequest) string { return r.RequestID }, kickMemberRule)},
		{rpcIDPromoteMember, commandRPC(rpcIDPromoteMember, func(r memberRequest) string { return r.RequestID }, promoteMemberRule)},
		{rpcIDDemoteMember, commandRPC(rpcIDDemoteMember, func(r memberRequest) string { return r.RequestID }, demoteMemberRule)},
		{rpcIDTransfer, commandRPC(rpcIDTransfer, func(r memberRequest) string { return r.RequestID }, transferLeadershipRule)},
		{rpcIDStartProject, commandRPC(rpcIDStartProject, func(r startProjectRequest) string { return r.RequestID }, startProjectRule)},
		{rpcIDContribute, commandRPC(rpcIDContribute, func(r contributeRequest) string { return r.RequestID }, contributeRule)},
		{rpcIDGetAlliance, rpcGetAlliance},
	} {
		if err := register(r.id, r.handler); err != nil {
			return err
		}
	}
	return denyDirectGroupAPIs(initializer)
}

// denyDirectGroupAPIs rejects every client call that changes a group. The list calls stay open:
// seeing alliances is harmless, and a client needs it to find one to join.
func denyDirectGroupAPIs(i runtime.Initializer) error {
	const msg = "alliances are managed through the alliance RPCs"
	for _, register := range []func() error{
		func() error { return i.RegisterBeforeCreateGroup(exposure.Deny[*api.CreateGroupRequest](msg)) },
		func() error { return i.RegisterBeforeUpdateGroup(exposure.Deny[*api.UpdateGroupRequest](msg)) },
		func() error { return i.RegisterBeforeDeleteGroup(exposure.Deny[*api.DeleteGroupRequest](msg)) },
		func() error { return i.RegisterBeforeJoinGroup(exposure.Deny[*api.JoinGroupRequest](msg)) },
		func() error { return i.RegisterBeforeLeaveGroup(exposure.Deny[*api.LeaveGroupRequest](msg)) },
		func() error { return i.RegisterBeforeAddGroupUsers(exposure.Deny[*api.AddGroupUsersRequest](msg)) },
		func() error { return i.RegisterBeforeBanGroupUsers(exposure.Deny[*api.BanGroupUsersRequest](msg)) },
		func() error { return i.RegisterBeforeKickGroupUsers(exposure.Deny[*api.KickGroupUsersRequest](msg)) },
		func() error {
			return i.RegisterBeforePromoteGroupUsers(exposure.Deny[*api.PromoteGroupUsersRequest](msg))
		},
		func() error {
			return i.RegisterBeforeDemoteGroupUsers(exposure.Deny[*api.DemoteGroupUsersRequest](msg))
		},
	} {
		if err := register(); err != nil {
			return err
		}
	}
	return nil
}
