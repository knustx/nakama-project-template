package survival

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Rallies (sieges): alliance members commit units to one joint attack while a join window
// is open, then the combined force fights once. It is pure here; rally_rpc.go commits it.
//
//   - launch_rally opens the window. The leader's units are committed at once, and the
//     target's base is marked incoming until the deadline, so the target is not advanced
//     past it (I7).
//   - join_rally commits a member's units. They sit in the member's own base as a
//     "mustering" expedition, so reserving units and heroes, and the settling rule, work as
//     they do for any expedition. A member can only join if they could reach the target
//     before the deadline.
//   - At the deadline one fight resolves for all of them (resolveRally). Casualties and loot
//     are split by committed units with exact integer rounding, so nothing is created or
//     lost, and each member's party then marches home as an ordinary returning expedition.
//   - cancel_rally returns everyone's units at once.
//
// The strongest hero among the members leads the fight and gives its class perk. The other
// members' heroes go with the force and come home unharmed.

var (
	errRallyNotFound  = runtime.NewError("no such rally", 5)                                          // NOT_FOUND
	errRallyClosed    = runtime.NewError("that rally is no longer open", 9)                           // FAILED_PRECONDITION
	errRallyFull      = runtime.NewError("that rally is full", 9)                                     // FAILED_PRECONDITION
	errAlreadyJoined  = runtime.NewError("you have already joined that rally", 9)                     // FAILED_PRECONDITION
	errRallyTooLate   = runtime.NewError("you could not reach the target before the rally leaves", 9) // FAILED_PRECONDITION
	errRallyWindow    = runtime.NewError("the join window is shorter than the leader's march", 9)     // FAILED_PRECONDITION
	errWrongAlliance  = runtime.NewError("that rally belongs to another alliance", 7)                 // PERMISSION_DENIED
	errNotRallyLeader = runtime.NewError("only the rally's leader or an officer can call it off", 7)  // PERMISSION_DENIED
)

type rallyMember struct {
	UserID string `json:"user_id"`
	Units  int64  `json:"units"`
	HeroID string `json:"hero_id,omitempty"`
}

// rally is a joint attack being assembled. It exists while the window is open and is
// removed when it resolves or is cancelled.
type rally struct {
	ID               string        `json:"id"` // the leader's request ID
	AllianceID       string        `json:"alliance_id"`
	LeaderID         string        `json:"leader_id"`
	TargetUserID     string        `json:"target_user_id"`
	JoinDeadlineUnix int64         `json:"join_deadline_unix"` // when it resolves
	Members          []rallyMember `json:"members"`
	Revision         int64         `json:"revision"`
	// RuleRevision is the tuning in force when the rally was launched: it fights under that
	// table even if the game is retuned while it assembles (rulesAt).
	RuleRevision int `json:"rule_revision"`
}

func cloneRally(r rally) rally {
	out := r
	out.Members = append([]rallyMember{}, r.Members...)
	return out
}

// maxRallyMembers is how many members a rally of an alliance at this level can hold.
func maxRallyMembers(level int, rules tuning) int {
	return rules.RallyBaseMembers + max(level-1, 0)
}

// rallyIDPrefix starts every rally ID. A request ID cannot contain a tilde, so a rally's ID can
// never equal an ID a player chose for one of their own expeditions, which a rally's mustering
// expedition shares a base with.
const rallyIDPrefix = "rally~"

// rallyIDFor is a rally's ID: a short hash of the leader and the request ID they launched it
// with, so two leaders using the same request ID never share a rally. It is short on purpose:
// the ID is part of storage keys (the rally's own, and the due work that returns each member's
// party), and a key longer than 128 bytes cannot be written. A leader's user ID alone is 36.
func rallyIDFor(leaderID, requestID string) string {
	sum := sha256.Sum256([]byte(leaderID + ":" + requestID))
	return rallyIDPrefix + hex.EncodeToString(sum[:16])
}

// validRallyID reports whether s has the shape of a rally ID, so a client's string is never
// used as a storage key without being checked.
func validRallyID(s string) bool {
	if len(s) != len(rallyIDPrefix)+32 || s[:len(rallyIDPrefix)] != rallyIDPrefix {
		return false
	}
	for _, c := range s[len(rallyIDPrefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type launchRallyRequest struct {
	RequestID    string `json:"request_id"`
	TargetUserID string `json:"target_user_id"`
	Units        int64  `json:"units"`
	HeroID       string `json:"hero_id,omitempty"`
}

// muster commits units (and a hero) to a rally from a base already advanced to now. The
// units move from ready to away, and a mustering expedition records them, due at the
// deadline. Joining a rally breaks the member's own shield, as attacking does.
func muster(b base, rallyID, targetUserID string, units int64, heroID string, tx, ty int, deadline int64, now time.Time, rules tuning) (base, error) {
	next, exp, err := launch(b, launchSpec{ID: rallyID, Units: units, HeroID: heroID, X: tx, Y: ty, Kind: expRally, TargetUserID: targetUserID}, now, rules)
	if err != nil {
		return b, err
	}
	exp.Phase = phaseMustering
	exp.ArriveUnix = deadline
	next.Expeditions[len(next.Expeditions)-1] = exp
	next.ProtectedUntilUnix = 0
	return next, nil
}

// newRally opens a rally against target, with the leader b already advanced to now. It
// returns the leader's base (units committed), the target's base (marked incoming until
// the deadline), and the rally. The same checks as an ordinary attack apply, and the join
// window must be long enough for the leader to arrive. A rejection leaves both unchanged.
func newRally(leader, target base, leaderID string, req launchRallyRequest, now time.Time, rules tuning) (base, base, rally, error) {
	if req.TargetUserID == "" {
		return leader, target, rally{}, errNoSuchPlayer
	}
	if req.TargetUserID == leaderID {
		return leader, target, rally{}, errAttackSelf
	}
	if leader.AllianceID != "" && leader.AllianceID == target.AllianceID {
		return leader, target, rally{}, errFriendlyFire
	}
	deadline := now.Unix() + rules.RallyWindowSeconds
	if marchSeconds(leader.X, leader.Y, target.X, target.Y, rules) > rules.RallyWindowSeconds {
		return leader, target, rally{}, errRallyWindow
	}
	if target.ProtectedUntilUnix > deadline {
		return leader, target, rally{}, errTargetProtected
	}
	// The rally's ID includes the leader, so two leaders who happen to pick the same request ID
	// never share a rally, a storage key, or an expedition ID. A request ID cannot contain a
	// colon, so it cannot collide with any of the player's own expeditions either.
	id := rallyIDFor(leaderID, req.RequestID)
	nextLeader, err := muster(leader, id, req.TargetUserID, req.Units, req.HeroID, target.X, target.Y, deadline, now, rules)
	if err != nil {
		return leader, target, rally{}, err
	}

	hit := cloneBase(target)
	hit.Incoming = append(hit.Incoming, incoming{ID: id, AttackerID: leaderID, ArriveUnix: deadline})
	hit.Revision++
	return nextLeader, hit, rally{
		ID: id, AllianceID: leader.AllianceID, LeaderID: leaderID, TargetUserID: req.TargetUserID,
		JoinDeadlineUnix: deadline, Revision: 1, RuleRevision: rules.RuleRevision,
		Members: []rallyMember{{UserID: leaderID, Units: req.Units, HeroID: req.HeroID}},
	}, nil
}

type joinRallyRequest struct {
	RequestID string `json:"request_id"`
	RallyID   string `json:"rally_id"`
	Units     int64  `json:"units"`
	HeroID    string `json:"hero_id,omitempty"`
}

// joinRally commits a member's units to an open rally, with b already advanced to now.
// target is the target's base, and maxMembers the most the rally holds. The member must
// belong to the rally's alliance, must not be the target or an ally of the target (the same
// checks as launching: a player must never be able to join an attack on themselves), the
// window must still be open, and they must be able to reach the target before it closes. A
// rejection leaves both unchanged.
func joinRally(b base, userID string, r rally, req joinRallyRequest, target base, maxMembers int, now time.Time, rules tuning) (base, rally, error) {
	tx, ty := target.X, target.Y
	if b.AllianceID != r.AllianceID {
		return b, r, errWrongAlliance
	}
	if userID == r.TargetUserID {
		return b, r, errAttackSelf
	}
	if b.AllianceID != "" && b.AllianceID == target.AllianceID {
		return b, r, errFriendlyFire
	}
	if now.Unix() >= r.JoinDeadlineUnix {
		return b, r, errRallyClosed
	}
	for _, m := range r.Members {
		if m.UserID == userID {
			return b, r, errAlreadyJoined
		}
	}
	if len(r.Members) >= maxMembers {
		return b, r, errRallyFull
	}
	if now.Unix()+marchSeconds(b.X, b.Y, tx, ty, rules) > r.JoinDeadlineUnix {
		return b, r, errRallyTooLate
	}
	next, err := muster(b, r.ID, r.TargetUserID, req.Units, req.HeroID, tx, ty, r.JoinDeadlineUnix, now, rules)
	if err != nil {
		return b, r, err
	}
	nextRally := cloneRally(r)
	nextRally.Members = append(nextRally.Members, rallyMember{UserID: userID, Units: req.Units, HeroID: req.HeroID})
	nextRally.Revision++
	return next, nextRally, nil
}

// splitProRata divides total among the weights in proportion, exactly: the shares always
// add up to total. Each gets the floor of its proportion, and what is left over goes one
// unit at a time to the largest remainders, the earliest first on a tie, so the result
// never depends on anything but the inputs.
func splitProRata(total int64, weights []int64) []int64 {
	shares := make([]int64, len(weights))
	var sum int64
	for _, w := range weights {
		sum += w
	}
	if sum <= 0 || total <= 0 {
		return shares
	}
	type rem struct {
		idx int
		r   int64
	}
	rems := make([]rem, len(weights))
	var given int64
	for i, w := range weights {
		shares[i] = total * w / sum
		rems[i] = rem{i, total * w % sum}
		given += shares[i]
	}
	sort.SliceStable(rems, func(a, b int) bool { return rems[a].r > rems[b].r })
	for i := int64(0); i < total-given; i++ {
		shares[rems[i].idx]++
	}
	return shares
}

// splitCasualties divides a rally's casualties among its members, who committed the given
// numbers of units. It splits what was lost in total first, so that no member loses more than
// they committed, and then splits the wounded among what each lost. Splitting the dead and
// the wounded separately could hand one member both of two casualties and leave them losing
// more than they sent. The shares always add up to the totals.
func splitCasualties(dead, wounded int64, units []int64) (deadShares, woundedShares []int64) {
	lost := splitProRata(dead+wounded, units)
	woundedShares = splitProRata(wounded, lost)
	deadShares = make([]int64, len(lost))
	for i := range lost {
		deadShares[i] = lost[i] - woundedShares[i]
	}
	return deadShares, woundedShares
}

// rallyOutcome is how the rally went for one member.
type rallyOutcome struct {
	UserID     string
	Expedition expedition
}

// leadingHero picks the hero that leads the combined force: the one with the most power on
// its own among the members' heroes, the lowest user ID breaking a tie. It returns false
// when no member brought a hero.
func leadingHero(r rally, members map[string]base, rules tuning) (userID string, p party, ok bool) {
	best := int64(-1)
	for _, m := range r.Members {
		b, present := members[m.UserID]
		if !present || m.HeroID == "" {
			continue
		}
		def, known := heroDefByID(m.HeroID, rules)
		if !known {
			continue
		}
		cand := party{HasHero: true, Hero: def, HeroState: b.Heroes[m.HeroID]}
		if pow := partyPower(cand, rules); pow > best {
			best, userID, p, ok = pow, m.UserID, cand, true
		}
	}
	return userID, p, ok
}

// resolveRally fights the rally at its deadline. members holds the bases of those who
// joined, def the target's base (nil if it is gone), all already advanced to the deadline
// (I7). The combined units fight the target as one party led by the strongest hero. The
// fight's casualties and the loot are split among the members by their committed units,
// each member's mustering expedition becomes a returning one with its share, and the
// target takes its losses, loses its incoming mark, and is told. It returns the updated
// members, the updated target, and each member's resulting expedition.
func resolveRally(r rally, members map[string]base, def *base, deadline time.Time, seed int64, rules tuning) (map[string]base, *base, []rallyOutcome) {
	type part struct {
		userID string
		idx    int
		exp    expedition
	}
	var parts []part
	var weights []int64
	var total int64
	for _, m := range r.Members {
		b, present := members[m.UserID]
		if !present {
			continue
		}
		idx, found := findExpedition(b, r.ID)
		if !found || b.Expeditions[idx].Phase != phaseMustering {
			continue
		}
		parts = append(parts, part{m.UserID, idx, b.Expeditions[idx]})
		weights = append(weights, b.Expeditions[idx].Units)
		total += b.Expeditions[idx].Units
	}

	leaderID, lead, hasLead := leadingHero(r, members, rules)
	combined := lead
	combined.Units = total
	combined.HasHero = hasLead

	var res strikeResult
	var nextDef *base
	if def == nil {
		res = strikeResult{Blocked: true}
	} else {
		res = strike(combined, *def, deadline, seed, rules)
		applied := applyDefence(*def, r.LeaderID, r.ID, res, deadline, rules)
		nextDef = &applied
	}

	dead, wounded := splitCasualties(res.AttDead, res.AttWounded, weights)
	resources := make([]string, 0, len(res.Loot))
	for name := range res.Loot {
		resources = append(resources, name)
	}
	sort.Strings(resources)
	loot := make([]map[string]int64, len(parts))
	for _, name := range resources {
		for i, share := range splitProRata(res.Loot[name], weights) {
			if share > 0 {
				if loot[i] == nil {
					loot[i] = map[string]int64{}
				}
				loot[i][name] = share
			}
		}
	}

	outcome := outcomeDefeat
	switch {
	case res.Blocked:
		outcome = outcomeBlocked
	case res.Victory:
		outcome = outcomeVictory
	}

	next := make(map[string]base, len(members))
	for id, b := range members {
		next[id] = b
	}
	results := make([]rallyOutcome, 0, len(parts))
	for i, p := range parts {
		b := next[p.userID]
		exp := p.exp
		exp.Outcome = outcome
		exp.Dead, exp.Wounded = dead[i], wounded[i]
		exp.HeroWounded = res.AttHeroWounded && p.userID == leaderID && exp.HeroID != ""
		exp.Loot = loot[i]
		exp.Phase = phaseReturning
		exp.HomeUnix = deadline.Unix() + marchSeconds(b.X, b.Y, exp.X, exp.Y, rules)
		exp.Revision++

		nb := cloneBase(b)
		nb.Expeditions[p.idx] = exp
		nb.Revision++
		next[p.userID] = nb
		results = append(results, rallyOutcome{UserID: p.userID, Expedition: exp})
	}
	return next, nextDef, results
}

// cancelRally calls a rally off before its deadline. After it, the rally is due and is refused. members and def are the bases involved,
// advanced to now. Every member's mustering expedition becomes a returning one that is
// home in a second, with nothing lost, and the target's incoming mark is removed. It
// returns the updated members, the updated target, and each member's expedition.
func cancelRally(r rally, members map[string]base, def *base, now time.Time) (map[string]base, *base, []rallyOutcome, error) {
	if now.Unix() >= r.JoinDeadlineUnix {
		// The rally is due: the worker is about to fight it, and calling it off now would let
		// the target escape an attack that was already due (I7).
		return members, def, nil, errRallyClosed
	}
	next := make(map[string]base, len(members))
	for id, b := range members {
		next[id] = b
	}
	var results []rallyOutcome
	for _, m := range r.Members {
		b, present := next[m.UserID]
		if !present {
			continue
		}
		idx, found := findExpedition(b, r.ID)
		if !found || b.Expeditions[idx].Phase != phaseMustering {
			continue
		}
		exp := b.Expeditions[idx]
		exp.Outcome = outcomeCancelled
		exp.Phase = phaseReturning
		exp.HomeUnix = now.Unix() + 1
		exp.Revision++
		nb := cloneBase(b)
		nb.Expeditions[idx] = exp
		nb.Revision++
		next[m.UserID] = nb
		results = append(results, rallyOutcome{UserID: m.UserID, Expedition: exp})
	}
	var nextDef *base
	if def != nil {
		cleared := removeIncoming(*def, r.LeaderID, r.ID)
		cleared.Revision++
		nextDef = &cleared
	}
	return next, nextDef, results, nil
}
