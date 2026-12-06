package survival

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Alliances. The alliance record is the truth for who belongs and what role they hold: the
// roster, the leader, the admins, and who has been barred from rejoining. Every change to any of
// them is one commit of that record under the version it was read at, so competing changes
// (two joins for the last place, a kick racing a contribution, two promotions) serialize on the
// record by construction, and no retry ordering is needed to keep them right.
//
// The Nakama group is a mirror, kept in step after each commit on a best-effort basis, and used
// only for what groups are for (chat, a roster a client can list). A mirror call that fails loses
// nothing the game depends on. Nothing here asks the group who is a member or what they may do.
// A base also carries AllianceID, a cache that lets commands find the record without a search;
// the record is always checked, never the cache, before anything depends on membership.
//
// This file is the pure rules. alliance_rpc.go is the Nakama glue.

// Actions, for the role table (tuning.AllianceRoleLimit).
const (
	actContribute   = "contribute"
	actStartProject = "start_project"
	actKick         = "kick"
	actPromote      = "promote"
	actTransfer     = "transfer_leadership"
	actLaunchRally  = "launch_rally"
	actJoinRally    = "join_rally"
)

// Roles, most senior first. A lower number outranks a higher one.
const (
	roleLeader = 0
	roleAdmin  = 1
	roleMember = 2
)

const (
	projectActive   = "active"
	allianceNameMin = 3
	allianceNameMax = 30
)

var (
	errAlreadyInAlliance = runtime.NewError("you already belong to an alliance", 9)                         // FAILED_PRECONDITION
	errNotInAlliance     = runtime.NewError("you do not belong to that alliance", 9)                        // FAILED_PRECONDITION
	errNotAMember        = runtime.NewError("you are not a member of that alliance", 7)                     // PERMISSION_DENIED
	errNoPermission      = runtime.NewError("your role in the alliance does not allow that", 7)             // PERMISSION_DENIED
	errAllianceNotFound  = runtime.NewError("no such alliance", 5)                                          // NOT_FOUND
	errAllianceFull      = runtime.NewError("that alliance is full", 9)                                     // FAILED_PRECONDITION
	errNameTaken         = runtime.NewError("that alliance name is taken", 6)                               // ALREADY_EXISTS
	errBadName           = runtime.NewError("an alliance name must be 3 to 30 characters", 3)               // INVALID_ARGUMENT
	errNoProject         = runtime.NewError("the alliance has no project in progress", 9)                   // FAILED_PRECONDITION
	errProjectActive     = runtime.NewError("the alliance already has a project in progress", 9)            // FAILED_PRECONDITION
	errUnknownProject    = runtime.NewError("unknown project", 3)                                           // INVALID_ARGUMENT
	errProjectDone       = runtime.NewError("the alliance has already completed that project", 9)           // FAILED_PRECONDITION
	errNothingToGive     = runtime.NewError("name at least one resource to contribute", 3)                  // INVALID_ARGUMENT
	errNotNeeded         = runtime.NewError("the project does not need that resource", 3)                   // INVALID_ARGUMENT
	errNothingNeeded     = runtime.NewError("the project needs none of that any more", 9)                   // FAILED_PRECONDITION
	errLastLeader        = runtime.NewError("transfer leadership before you leave", 9)                      // FAILED_PRECONDITION
	errBarred            = runtime.NewError("you were removed from that alliance and cannot rejoin yet", 9) // FAILED_PRECONDITION
	errNotLeader         = runtime.NewError("only the alliance's leader can do that", 7)                    // PERMISSION_DENIED
	errBadRole           = runtime.NewError("that member cannot be given that role", 9)                     // FAILED_PRECONDITION
	errCannotKick        = runtime.NewError("you can only remove members ranked below you", 7)              // PERMISSION_DENIED
)

// projectDef is something an alliance can build together: what it needs.
type projectDef struct {
	ID     string
	Name   string
	Target map[string]int64 // milli-units needed, per resource
}

func defaultProjects() []projectDef {
	const unit = 1000
	return []projectDef{
		{ID: "watchtower", Name: "Watchtower", Target: map[string]int64{resourceWood: 400 * unit}},
		{ID: "granary", Name: "Granary", Target: map[string]int64{resourceFood: 600 * unit, resourceWood: 200 * unit}},
		{ID: "palisade", Name: "Palisade", Target: map[string]int64{resourceWood: 800 * unit, resourceStone: 400 * unit}},
	}
}

// project is the alliance's current work: what it needs and what it has so far.
type project struct {
	ID       string           `json:"id"`
	Target   map[string]int64 `json:"target"`
	Progress map[string]int64 `json:"progress"`
}

// barred is a player who was removed and may not rejoin until UntilUnix.
type barred struct {
	UserID    string `json:"user_id"`
	UntilUnix int64  `json:"until_unix"`
}

// allianceRecord is what an alliance owns, and the truth for who belongs to it. Members includes
// the leader and the admins. Barred holds the players who were removed, until their bar expires.
type allianceRecord struct {
	GroupID   string   `json:"group_id"` // the mirror group
	Leader    string   `json:"leader"`
	Admins    []string `json:"admins"`
	Members   []string `json:"members"`
	Barred    []barred `json:"barred"`
	Level     int      `json:"level"` // rises with each completed project
	Project   *project `json:"project,omitempty"`
	Completed []string `json:"completed"`
	Revision  int64    `json:"revision"`
}

// newAlliance is the record for an alliance that has just been created by leader.
func newAlliance(groupID, leader string) allianceRecord {
	return allianceRecord{
		GroupID: groupID, Leader: leader, Admins: []string{}, Members: []string{leader},
		Barred: []barred{}, Level: 1, Completed: []string{}, Revision: 1,
	}
}

func cloneAlliance(a allianceRecord) allianceRecord {
	out := a
	out.Admins = append([]string{}, a.Admins...)
	out.Members = append([]string{}, a.Members...)
	out.Barred = append([]barred{}, a.Barred...)
	out.Completed = append([]string{}, a.Completed...)
	if a.Project != nil {
		p := *a.Project
		p.Target, p.Progress = copyMap(a.Project.Target), copyMap(a.Project.Progress)
		out.Project = &p
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func without(list []string, s string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

// roleOf is a player's role in the alliance, and false if they are not a member.
func roleOf(a allianceRecord, userID string) (int, bool) {
	switch {
	case !contains(a.Members, userID):
		return 0, false
	case a.Leader == userID:
		return roleLeader, true
	case contains(a.Admins, userID):
		return roleAdmin, true
	}
	return roleMember, true
}

// requireRole checks, from the record, that userID is a member whose role may do the action,
// and returns that role.
func requireRole(a allianceRecord, userID, action string, rules tuning) (int, error) {
	role, member := roleOf(a, userID)
	if !member {
		return 0, errNotAMember
	}
	if !canAct(role, action, rules) {
		return 0, errNoPermission
	}
	return role, nil
}

// joinRoster adds userID to the roster at now. Joining when already a member changes nothing
// and is not an error, so a join that is repeated, or whose base cache was lost, simply
// completes. A player who was removed cannot rejoin until their bar expires, and a full alliance
// takes no one. changed reports whether the record needs writing.
func joinRoster(a allianceRecord, userID string, now int64, rules tuning) (next allianceRecord, changed bool, err error) {
	if contains(a.Members, userID) {
		return a, false, nil
	}
	for _, bar := range a.Barred {
		if bar.UserID == userID && bar.UntilUnix > now {
			return a, false, errBarred
		}
	}
	if len(a.Members) >= rules.AllianceMaxMembers {
		return a, false, errAllianceFull
	}
	next = cloneAlliance(a)
	next.Members = append(next.Members, userID)
	next.Barred = liveBars(next.Barred, now)
	next.Revision++
	return next, true, nil
}

// liveBars drops the bars that have expired.
func liveBars(bars []barred, now int64) []barred {
	out := make([]barred, 0, len(bars))
	for _, bar := range bars {
		if bar.UntilUnix > now {
			out = append(out, bar)
		}
	}
	return out
}

// leaveRoster removes userID from the roster. The leader may only leave when they are the last
// member, which dissolves the alliance (dissolved is true, and the caller deletes the record);
// otherwise they must transfer leadership first, so an alliance is never left without one.
func leaveRoster(a allianceRecord, userID string) (next allianceRecord, dissolved bool, err error) {
	role, member := roleOf(a, userID)
	if !member {
		return a, false, errNotAMember
	}
	if role == roleLeader {
		if len(a.Members) == 1 {
			return a, true, nil
		}
		return a, false, errLastLeader
	}
	next = cloneAlliance(a)
	next.Members = without(next.Members, userID)
	next.Admins = without(next.Admins, userID)
	next.Revision++
	return next, false, nil
}

// kickFromRoster removes target on callerID's authority. A caller can only remove someone they
// outrank: the leader anyone, an admin only a plain member, never themselves. The target is
// barred from rejoining for AllianceRejoinCooldownSeconds, so removing someone from an open
// alliance is not undone by their joining again at once. The caller has checked that callerID
// may kick at all (requireRole).
func kickFromRoster(a allianceRecord, callerID, targetID string, now int64, rules tuning) (allianceRecord, error) {
	callerRole, ok := roleOf(a, callerID)
	if !ok {
		return a, errNotAMember
	}
	targetRole, ok := roleOf(a, targetID)
	if !ok {
		return a, errNotAMember
	}
	if callerID == targetID || targetRole <= callerRole {
		return a, errCannotKick
	}
	next := cloneAlliance(a)
	next.Members = without(next.Members, targetID)
	next.Admins = without(next.Admins, targetID)
	next.Barred = append(liveBars(next.Barred, now), barred{UserID: targetID, UntilUnix: now + rules.AllianceRejoinCooldownSeconds})
	next.Revision++
	return next, nil
}

// promoteAdmin makes a plain member an admin. Repeating it is not an error and changes nothing,
// which is what makes it safe: two requests to promote the same member give one admin, however
// they interleave, because both are changes to one record.
func promoteAdmin(a allianceRecord, targetID string) (next allianceRecord, changed bool, err error) {
	role, member := roleOf(a, targetID)
	if !member {
		return a, false, errNotAMember
	}
	if role != roleMember {
		return a, false, nil // already an admin, or the leader
	}
	next = cloneAlliance(a)
	next.Admins = append(next.Admins, targetID)
	next.Revision++
	return next, true, nil
}

// demoteAdmin makes an admin a plain member. Demoting someone who is not an admin changes nothing.
func demoteAdmin(a allianceRecord, targetID string) (next allianceRecord, changed bool, err error) {
	if _, member := roleOf(a, targetID); !member {
		return a, false, errNotAMember
	}
	if !contains(a.Admins, targetID) {
		return a, false, nil
	}
	next = cloneAlliance(a)
	next.Admins = without(next.Admins, targetID)
	next.Revision++
	return next, true, nil
}

// transferLeader hands leadership from the current leader to another member. The old leader
// becomes an admin, so they keep a say, and the new leader stops being listed as one.
func transferLeader(a allianceRecord, fromID, toID string) (allianceRecord, error) {
	if a.Leader != fromID {
		return a, errNotLeader
	}
	if toID == fromID || !contains(a.Members, toID) {
		return a, errBadRole
	}
	next := cloneAlliance(a)
	next.Leader = toID
	next.Admins = append(without(next.Admins, toID), fromID)
	next.Revision++
	return next, nil
}

// allianceView is the alliance as a member is shown it.
type allianceView struct {
	AllianceID string   `json:"alliance_id"`
	Level      int      `json:"level"`
	Leader     string   `json:"leader"`
	Admins     []string `json:"admins"`
	Members    []string `json:"members"`
	MyRole     string   `json:"my_role"`
	Project    *project `json:"project,omitempty"`
	Completed  []string `json:"completed"`
}

var roleNames = map[int]string{roleLeader: "leader", roleAdmin: "admin", roleMember: "member"}

// viewFor builds what a member sees of the alliance: the roster and roles, the level and the
// project. The rejoin bars are not shown.
func viewFor(a allianceRecord, userID string) (allianceView, error) {
	role, member := roleOf(a, userID)
	if !member {
		return allianceView{}, errNotAMember
	}
	v := allianceView{
		AllianceID: a.GroupID, Level: a.Level, Leader: a.Leader, MyRole: roleNames[role],
		Admins: append([]string{}, a.Admins...), Members: append([]string{}, a.Members...), Completed: append([]string{}, a.Completed...),
	}
	if a.Project != nil {
		p := *a.Project
		v.Project = &p
	}
	return v, nil
}

// canAct reports whether a role may do an action, by the tuning's role table. An
// action the table does not list is allowed to nobody.
func canAct(role int, action string, rules tuning) bool {
	limit, ok := rules.AllianceRoleLimit[action]
	return ok && role >= roleLeader && role <= limit
}

// validAllianceName reports whether name is an acceptable alliance name: trimmed, and 3 to
// 30 characters.
func validAllianceName(name string) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(name))
	return n >= allianceNameMin && n <= allianceNameMax && strings.TrimSpace(name) == name
}

// charge returns b with cost taken from its balances, or errCannotAfford.
func charge(b base, cost map[string]int64) (base, error) {
	for res, c := range cost {
		if b.Balances[res] < c {
			return b, errCannotAfford
		}
	}
	next := cloneBase(b)
	for res, c := range cost {
		next.Balances[res] -= c
	}
	return next, nil
}

// joinAlliance records that the player now belongs to the group.
func joinAlliance(b base, groupID string) (base, error) {
	if b.AllianceID != "" {
		return b, errAlreadyInAlliance
	}
	next := cloneBase(b)
	next.AllianceID = groupID
	return next, nil
}

// joinedBase caches membership of groupID on a base, dated now. A repeat of the same join keeps
// the original date, so repeating the command cannot restart the trust period, and cannot be
// used to skip it either.
func joinedBase(b base, groupID string, now time.Time) base {
	next := cloneBase(b)
	if b.AllianceID != groupID {
		next.AllianceSinceUnix = now.Unix()
	}
	next.AllianceID = groupID
	return next
}

// leaveAlliance clears the player's cached membership.
func leaveAlliance(b base) base {
	next := cloneBase(b)
	next.AllianceID = ""
	next.AllianceSinceUnix = 0
	return next
}

type startProjectRequest struct {
	RequestID string `json:"request_id"`
	ProjectID string `json:"project_id"`
}

// startProject begins a project the alliance has not completed, when none is in progress.
// The caller has already checked the role.
func startProject(a allianceRecord, id string, rules tuning) (allianceRecord, error) {
	if a.Project != nil {
		return a, errProjectActive
	}
	var def *projectDef
	for i := range rules.AllianceProjects {
		if rules.AllianceProjects[i].ID == id {
			def = &rules.AllianceProjects[i]
		}
	}
	if def == nil {
		return a, errUnknownProject
	}
	for _, done := range a.Completed {
		if done == id {
			return a, errProjectDone
		}
	}
	next := cloneAlliance(a)
	progress := make(map[string]int64, len(def.Target))
	for res := range def.Target {
		progress[res] = 0
	}
	next.Project = &project{ID: id, Target: copyMap(def.Target), Progress: progress}
	next.Revision++
	return next, nil
}

type contributeRequest struct {
	RequestID string           `json:"request_id"`
	Resources map[string]int64 `json:"resources"`
}

type contributeOutcome struct {
	Contributed map[string]int64 `json:"contributed"`
	Completed   bool             `json:"completed"` // this contribution finished the project
	Level       int              `json:"level"`
}

// contribute gives resources to the alliance's project, from a base already advanced to
// now. Each resource is capped at what the project still needs, so nobody overpays, and
// only what is actually taken is charged. The contribution that brings every resource to
// its target completes the project: the alliance levels up and the project is cleared, in
// the same new record, so a second contribution that raced it finds no project (I8). The
// caller has already checked membership and holds the alliance record's version. A
// rejection leaves both unchanged.
func contribute(b base, a allianceRecord, req contributeRequest, rules tuning) (base, allianceRecord, contributeOutcome, error) {
	if a.Project == nil {
		return b, a, contributeOutcome{}, errNoProject
	}
	if len(req.Resources) == 0 {
		return b, a, contributeOutcome{}, errNothingToGive
	}

	names := make([]string, 0, len(req.Resources))
	for res := range req.Resources {
		names = append(names, res)
	}
	sort.Strings(names) // the same request always takes the same amounts

	taken := make(map[string]int64, len(names))
	for _, res := range names {
		offered := req.Resources[res]
		if offered <= 0 {
			return b, a, contributeOutcome{}, errNothingToGive
		}
		need, wanted := a.Project.Target[res]
		if !wanted {
			return b, a, contributeOutcome{}, errNotNeeded
		}
		give := min(offered, need-a.Project.Progress[res])
		if give > 0 {
			taken[res] = give
		}
	}
	if len(taken) == 0 {
		return b, a, contributeOutcome{}, errNothingNeeded
	}
	nextBase, err := charge(b, taken)
	if err != nil {
		return b, a, contributeOutcome{}, err
	}

	next := cloneAlliance(a)
	for res, give := range taken {
		next.Project.Progress[res] += give
	}
	complete := true
	for res, need := range next.Project.Target {
		if next.Project.Progress[res] < need {
			complete = false
		}
	}
	if complete {
		next.Completed = append(next.Completed, next.Project.ID)
		next.Project = nil
		next.Level++
	}
	next.Revision++
	return nextBase, next, contributeOutcome{Contributed: taken, Completed: complete, Level: next.Level}, nil
}
