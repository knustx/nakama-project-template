package survival

import (
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Expeditions: units leave the base, march to a tile on the shared map, gather what
// the tile and their carrying capacity allow, and march home. Everything here is pure.
// expedition_due.go applies the timed steps (arrival, return) from the due-work worker
// while the player is offline.
//
// An expedition lives inside its owner's base while only the owner needs to see it,
// so dispatch, recall, and return are single-record commands guarded by the base's
// version. The tile is the only shared record. A title that shows other players'
// marches (survival-map) moves expeditions into shared records.
//
// The phases: marching, then returning. When an expedition gets home it is removed.
// Each change bumps its Revision, and the timed work for a step records the revision
// it was scheduled against, so a recall makes the pending arrival stale (I6).

const (
	phaseMarching  = "marching"
	phaseReturning = "returning"
	// phaseMustering is a rally member's committed units, waiting for the join window to
	// close. Its ArriveUnix is the moment the rally resolves.
	phaseMustering = "mustering"
	// phaseEngaged is an interactive expedition in a fight that is being played out. Its
	// DeadlineUnix is when the fight is decided for the player if they have not finished it.
	phaseEngaged = "engaged"

	tileCollection = "tile"

	// How an arrival went. A tile with no guardian, or whose guardian is down, is unopposed.
	outcomeUnopposed = "unopposed"
	outcomeVictory   = "victory"
	outcomeDefeat    = "defeat"
	outcomeRetreat   = "retreat" // an interactive fight the player broke off
	outcomeBlocked   = "blocked" // an attack that met a shielded or missing target and did not fight

	expGather = "gather"
	expAttack = "attack"
	expRally  = "rally"
	// expMission is a march to a mission on the board (mission.go): it fights the mission's power
	// check on arrival, loses nothing, and carries the mission's reward home.
	expMission = "mission"

	outcomeCancelled = "cancelled" // a rally that was called off before it fought
)

var (
	errBadTarget          = runtime.NewError("no such tile", 3)                              // INVALID_ARGUMENT
	errNotEnoughUnits     = runtime.NewError("not enough ready units", 9)                    // FAILED_PRECONDITION
	errTooManyExpeditions = runtime.NewError("too many expeditions are out", 9)              // FAILED_PRECONDITION
	errNotRecallable      = runtime.NewError("this expedition can no longer be recalled", 9) // FAILED_PRECONDITION
	errExpeditionNotFound = runtime.NewError("no such expedition", 5)                        // NOT_FOUND
)

// expedition is one march. Resource and Cargo are set when it reaches its tile.
type expedition struct {
	ID     string `json:"id"` // the request ID that dispatched it
	Phase  string `json:"phase"`
	Units  int64  `json:"units"`
	HeroID string `json:"hero_id,omitempty"` // the hero that went with it, if any
	Kind   string `json:"kind,omitempty"`    // expGather (the default) or expAttack
	// TargetUserID is the player an attack is aimed at.
	TargetUserID string `json:"target_user_id,omitempty"`
	// Interactive: when it meets a guardian, the fight is played out live (an encounter)
	// instead of being decided at once. DeadlineUnix is set while it is engaged.
	Interactive  bool   `json:"interactive,omitempty"`
	DeadlineUnix int64  `json:"deadline_unix,omitempty"`
	X            int    `json:"x"`
	Y            int    `json:"y"`
	Resource     string `json:"resource"`
	Cargo        int64  `json:"cargo"` // milli-units
	StartUnix    int64  `json:"start_unix"`
	ArriveUnix   int64  `json:"arrive_unix"`
	HomeUnix     int64  `json:"home_unix"` // zero until it turns round
	Revision     int64  `json:"revision"`
	// RuleRevision is the tuning table in force when it was dispatched. Its timed steps
	// resolve under that table even if the game is retuned while it is out (rulesAt).
	RuleRevision int `json:"rule_revision"`

	// Set on arrival. The fight's seed is not stored here: it is in the due-work record,
	// which clients cannot read, so a player cannot predict a defeat and recall.
	Outcome     string           `json:"outcome,omitempty"`
	EnemyID     string           `json:"enemy_id,omitempty"`
	Dead        int64            `json:"dead,omitempty"`
	Wounded     int64            `json:"wounded,omitempty"` // come home wounded
	HeroWounded bool             `json:"hero_wounded,omitempty"`
	Loot        map[string]int64 `json:"loot,omitempty"` // taken from a beaten guardian, milli-units

	// A march to a mission: which one, and, once it has won, the reward it carries home.
	MissionID string  `json:"mission_id,omitempty"`
	Reward    *reward `json:"reward,omitempty"`
}

// tile is a spot on the shared map with a stock to gather from. It is system-owned
// and read-0: players see tiles only through RPCs that filter them.
type tile struct {
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Resource string `json:"resource"`
	Stock    int64  `json:"stock"` // milli-units left
	Revision int64  `json:"revision"`

	// GuardianDownUntilUnix is when a beaten guardian returns. Until then the tile is open.
	GuardianDownUntilUnix int64 `json:"guardian_down_until_unix,omitempty"`
}

// tileKey is the storage key of a tile: it includes the world, so worlds never collide.
func tileKey(x, y int) string { return fmt.Sprintf("%s:%d:%d", worldID, x, y) }

// validTile reports whether (x, y) is on the map.
func validTile(x, y int, rules tuning) bool {
	return x >= 0 && y >= 0 && x < rules.MapSize && y < rules.MapSize
}

// newTile is the tile as it is before anyone has gathered from it. Tiles are created
// the first time an expedition arrives. Which resource a tile holds is the title's
// map design: here it cycles through every resource by position, so the map holds all of
// them whatever a title calls or counts them.
func newTile(x, y int, rules tuning) tile {
	resource := rules.Resources[(x+y)%len(rules.Resources)]
	return tile{X: x, Y: y, Resource: resource, Stock: rules.TileStock, Revision: 1}
}

// marchSeconds is the one-way trip time between two tiles: the tiles apart, by rows and
// columns, times the march speed. It is never zero.
func marchSeconds(fromX, fromY, toX, toY int, rules tuning) int64 {
	return max(1, int64(abs(toX-fromX)+abs(toY-fromY))*rules.MarchSecondsPerTile)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// findExpedition returns the index of the expedition with the given ID.
func findExpedition(b base, id string) (int, bool) {
	for i, e := range b.Expeditions {
		if e.ID == id {
			return i, true
		}
	}
	return -1, false
}

type dispatchRequest struct {
	RequestID string `json:"request_id"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Units     int64  `json:"units"`
	HeroID    string `json:"hero_id,omitempty"` // optional: a hero to lead the party
	// Interactive plays out a fight with a guardian live, round by round, instead of
	// deciding it at once. The result is decided for the player after EncounterWindowSeconds.
	Interactive bool `json:"interactive,omitempty"`
}

// dispatch sends ready units to a tile to gather, on a base already advanced to now. The
// units move from ready to away (I10), and the new expedition, marching, is returned as the
// outcome. A rejection leaves the base unchanged.
func dispatch(b base, req dispatchRequest, now time.Time, rules tuning) (base, expedition, error) {
	if !validTile(req.X, req.Y, rules) {
		return b, expedition{}, errBadTarget
	}
	return launch(b, launchSpec{ID: req.RequestID, Units: req.Units, HeroID: req.HeroID, X: req.X, Y: req.Y, Kind: expGather, Interactive: req.Interactive}, now, rules)
}

// launchSpec is what any expedition needs to leave: who goes, where, and what for.
type launchSpec struct {
	ID           string
	Units        int64
	HeroID       string
	X, Y         int
	Kind         string
	TargetUserID string
	Interactive  bool
	MissionID    string
}

// launch checks that the party can go (units, the limit, the hero), moves the units and the
// hero out, and adds the marching expedition. It is shared by every kind of expedition. A
// rejection leaves the base unchanged.
func launch(b base, s launchSpec, now time.Time, rules tuning) (base, expedition, error) {
	if s.Units < 1 || s.Units > b.Units.Ready {
		return b, expedition{}, errNotEnoughUnits
	}
	if len(b.Expeditions) >= rules.MaxExpeditions {
		return b, expedition{}, errTooManyExpeditions
	}
	if s.HeroID != "" {
		hero, owned := b.Heroes[s.HeroID]
		if !owned {
			return b, expedition{}, errHeroNotOwned
		}
		if hero.Status != heroIdle {
			return b, expedition{}, errHeroBusy
		}
	}

	exp := expedition{
		ID:           s.ID,
		Phase:        phaseMarching,
		Units:        s.Units,
		HeroID:       s.HeroID,
		Kind:         s.Kind,
		TargetUserID: s.TargetUserID,
		Interactive:  s.Interactive,
		MissionID:    s.MissionID,
		X:            s.X,
		Y:            s.Y,
		StartUnix:    now.Unix(),
		ArriveUnix:   now.Unix() + marchSeconds(b.X, b.Y, s.X, s.Y, rules),
		Revision:     1,
		RuleRevision: rules.RuleRevision,
	}
	next := cloneBase(b)
	next.Units.Ready -= s.Units
	next.Units.Away += s.Units
	if s.HeroID != "" {
		hero := next.Heroes[s.HeroID]
		hero.Status = heroAway
		next.Heroes[s.HeroID] = hero
	}
	next.Expeditions = append(next.Expeditions, exp)
	return next, exp, nil
}

type recallRequest struct {
	RequestID    string `json:"request_id"`
	ExpeditionID string `json:"expedition_id"`
}

// recall turns a marching expedition round, on a base already advanced to now. It
// comes home after as long as it has already been marching, with no cargo. Its revision
// bumps, so the arrival scheduled for it becomes stale and does nothing (I6). A march to a
// mission frees the mission for another try.
//
// An expedition whose arrival time has come is no longer recallable, even if the
// worker has not applied the arrival yet: the arrival is authoritative (I7).
func recall(b base, req recallRequest, now time.Time, _ tuning) (base, expedition, error) {
	idx, ok := findExpedition(b, req.ExpeditionID)
	if !ok {
		return b, expedition{}, errExpeditionNotFound
	}
	exp := b.Expeditions[idx]
	if exp.Phase != phaseMarching || now.Unix() >= exp.ArriveUnix {
		return b, expedition{}, errNotRecallable
	}

	exp.Phase = phaseReturning
	exp.HomeUnix = now.Unix() + max(1, now.Unix()-exp.StartUnix)
	exp.Revision++
	next := cloneBase(b)
	next.Expeditions[idx] = exp
	return releaseMission(next, exp), exp, nil
}

// fightResult is the outcome of a fight as the arrival bookkeeping needs it, whether it was
// decided at once (resolveCombat) or played out live (battleFight).
type fightResult struct {
	Victory     bool
	Retreated   bool // the party withdrew: no loot, no gathering, and the guardian stays up
	Dead        int64
	Wounded     int64
	HeroWounded bool
}

// fightFromCombat turns an automatic fight's result into a fightResult.
func fightFromCombat(res combatResult) fightResult {
	return fightResult{Victory: res.Victory, Dead: res.UnitsDead, Wounded: res.UnitsWounded, HeroWounded: res.HeroWounded}
}

// guardianAt returns the guardian a party arriving at t at dueAt would face, and whether
// there is one: a beaten guardian leaves its tile open until its respawn time.
func guardianAt(t tile, dueAt time.Time, rules tuning) (enemyDef, bool) {
	enemy, guarded := guardianFor(t.X, t.Y, rules)
	if guarded && t.GuardianDownUntilUnix > dueAt.Unix() {
		return enemyDef{}, false
	}
	return enemy, guarded
}

// arrive applies the arrival of the marching expedition id, scheduled against revision,
// at dueAt, and decides any fight at once. The base must already be advanced to dueAt (I7).
// If the tile has a guardian that is not down, the party fights it, decided by seed. The
// survivors then gather what they can (settleArrival), and the expedition turns round.
//
// An expedition sent as interactive does not come through here when it meets a guardian:
// it is engaged instead (engage), and its fight is played out or timed out later.
//
// It reports false, changing nothing, when the expedition is gone, has been recalled
// since (revision), or is not marching: the work was stale or already applied.
func arrive(b base, id string, revision int64, t tile, dueAt time.Time, seed int64, rules tuning) (base, tile, expedition, bool) {
	idx, ok := findExpedition(b, id)
	if !ok {
		return b, t, expedition{}, false
	}
	exp := b.Expeditions[idx]
	if exp.Revision != revision || exp.Phase != phaseMarching {
		return b, t, expedition{}, false
	}

	var fight *fightResult
	enemy, guarded := guardianAt(t, dueAt, rules)
	if guarded {
		f := fightFromCombat(resolveCombat(partyFor(b, exp, rules), enemy, seed, rules))
		fight = &f
	}
	next, nextTile, settled := settleArrival(b, idx, t, enemy, fight, dueAt, rules)
	return next, nextTile, settled, true
}

// settleArrival applies the result of an arrival to the expedition at index idx: the fight
// if there was one, then the gathering, then the turn for home. A fight's casualties leave
// the party whatever happened. A win takes the guardian's loot and holds it down for
// GuardianRespawnSeconds. A defeat or a retreat gathers nothing. A party that was not
// beaten gathers the smaller of what the tile holds and what its survivors can carry (a
// ranger hero carries more), and the tile loses that. now is when the result takes effect,
// and the march home is measured from it.
func settleArrival(b base, idx int, t tile, enemy enemyDef, fight *fightResult, now time.Time, rules tuning) (base, tile, expedition) {
	exp := b.Expeditions[idx]
	p := partyFor(b, exp, rules)

	exp.Outcome = outcomeUnopposed
	survivors := exp.Units
	if fight != nil {
		exp.EnemyID = enemy.ID
		exp.Dead, exp.Wounded, exp.HeroWounded = fight.Dead, fight.Wounded, fight.HeroWounded
		survivors = exp.Units - exp.Dead - exp.Wounded
		switch {
		case fight.Retreated:
			exp.Outcome = outcomeRetreat
		case fight.Victory:
			exp.Outcome = outcomeVictory
			exp.Loot = copyMap(enemy.Loot)
			t.GuardianDownUntilUnix = now.Unix() + rules.GuardianRespawnSeconds
			t.Revision++
		default:
			exp.Outcome = outcomeDefeat
		}
	}

	if exp.Outcome != outcomeDefeat && exp.Outcome != outcomeRetreat {
		capacity := survivors * rules.CarryPerUnit
		if p.HasHero {
			capacity = capacity * (100 + rules.Classes[p.Hero.Class].GatherBonusPct) / 100
		}
		gathered := min(t.Stock, capacity)
		t.Stock -= gathered
		t.Revision++
		exp.Resource = t.Resource
		exp.Cargo = gathered
	}

	exp.Phase = phaseReturning
	exp.HomeUnix = now.Unix() + marchSeconds(b.X, b.Y, exp.X, exp.Y, rules)
	exp.Revision++

	next := cloneBase(b)
	next.Expeditions[idx] = exp
	next.Revision++
	return next, t, exp
}

// finishReturn applies the homecoming of the returning expedition id, scheduled against
// revision, at dueAt. The base must already be advanced to the due time. The cargo and
// any loot, and a won mission's reward, are credited (not clamped to the storage cap: a title decides whether carried
// goods can overflow storage). The survivors move from away to ready, the wounded join
// the wounded pool, the dead leave the count, and the hero comes home idle, or wounded for
// HeroWoundSeconds if the fight went badly. The expedition is removed (I8, I10). It
// reports false, changing nothing, when the work is stale or already applied.
func finishReturn(b base, id string, revision int64, dueAt time.Time, rules tuning) (base, expedition, bool) {
	idx, ok := findExpedition(b, id)
	if !ok {
		return b, expedition{}, false
	}
	exp := b.Expeditions[idx]
	if exp.Revision != revision || exp.Phase != phaseReturning {
		return b, expedition{}, false
	}

	next := cloneBase(b)
	if exp.Resource != "" {
		next.Balances[exp.Resource] += exp.Cargo
	}
	for res, amount := range exp.Loot {
		next.Balances[res] += amount
	}
	if exp.Reward != nil {
		next = grant(next, *exp.Reward)
	}
	next.Units.Away -= exp.Units
	next.Units.Ready += exp.Units - exp.Dead - exp.Wounded
	next.Units.Wounded += exp.Wounded
	if hero, owned := next.Heroes[exp.HeroID]; exp.HeroID != "" && owned {
		if exp.HeroWounded {
			hero.Status = heroWounded
			hero.WoundedUntilUnix = dueAt.Unix() + rules.HeroWoundSeconds
		} else {
			hero.Status = heroIdle
		}
		next.Heroes[exp.HeroID] = hero
	}
	next.Expeditions = append(next.Expeditions[:idx], next.Expeditions[idx+1:]...)
	next.Revision++
	return next, exp, true
}
