package survival

import (
	"crypto/sha256"
	"sort"
	"time"
)

// base is one player's durable record. Only the server writes it.
type base struct {
	Balances           map[string]int64     `json:"balances"`   // milli-units
	Remainders         map[string]int64     `json:"remainders"` // carried fraction, in milli-unit-seconds per 3600
	Workers            int64                `json:"workers"`
	Buildings          map[string]int64     `json:"buildings"` // building -> level count
	X                  int                  `json:"x"`         // where the base stands on the map
	Y                  int                  `json:"y"`
	AllianceID         string               `json:"alliance_id,omitempty"`         // the alliance this player belongs to (its group ID); the record is the truth, this is a cache
	AllianceSinceUnix  int64                `json:"alliance_since_unix,omitempty"` // when they joined it: allies see each other only after AllianceTrustSeconds
	ProtectedUntilUnix int64                `json:"protected_until_unix"`          // no attack may land on this base before this time
	Incoming           []incoming           `json:"incoming"`                      // attacks marching on this base: it is not advanced past them
	Reports            []report             `json:"reports"`                       // the newest attacks on this base, oldest first
	Settling           bool                 `json:"settling,omitempty"`            // response only: a read shows the base as of an unapplied step
	Units              unitCounts           `json:"units"`
	Items              map[string]int64     `json:"items"`         // held items by item ID, shards included (items.go)
	Heroes             map[string]heroState `json:"heroes"`        // owned heroes, by hero ID
	RecruitPity        int                  `json:"recruit_pity"`  // recruits since the last pity-rarity hero
	ExploreStage       int                  `json:"explore_stage"` // the highest exploration stage cleared; 0 before the first (explore.go)
	Queue              []queueEntry         `json:"queue"`
	Expeditions        []expedition         `json:"expeditions"`          // the owner's marches; see expedition.go
	Missions           []mission            `json:"missions"`             // the mission board's offers (mission.go)
	BoardSeed          int64                `json:"board_seed,omitempty"` // draws the board's missions: never sent to a client (clientView), because it would preview every future mission
	BoardSerial        int64                `json:"board_serial"`         // missions drawn so far: each draw's ID and stream
	BoardRefilledUnix  int64                `json:"board_refilled_unix"`  // the last calendar refill the board took
	ShortageSecs       int64                `json:"shortage_secs"`        // seconds the upkeep resource was empty: a title's effect hooks here
	AdvancedAtUnix     int64                `json:"advanced_at_unix"`
	Revision           int64                `json:"revision"` // bumps on every change; clients reconcile against it
}

// clientView is the base as its owner is sent it: everything except what would let them predict
// a random outcome (I14). The stored record has the board's seed; a client that knew it could
// compute every mission the board will offer before it appears. The record itself is read-0, so
// get_base is the only way a client sees its base.
func clientView(b base) base {
	b.BoardSeed = 0
	return b
}

// maxReports is how many attack reports a base keeps: the newest.
const maxReports = 10

// report is what a defender is told about an attack on their base.
type report struct {
	AttackerID string           `json:"attacker_id"`
	AtUnix     int64            `json:"at_unix"`
	Outcome    string           `json:"outcome"` // reportRaided, reportDefended, or reportBlocked
	UnitsLost  int64            `json:"units_lost"`
	Wounded    int64            `json:"wounded"`
	Looted     map[string]int64 `json:"looted,omitempty"`
}

const (
	reportRaided   = "raided"   // the attackers won
	reportDefended = "defended" // the defenders won
	reportBlocked  = "blocked"  // a shield stopped the attack before any fighting
)

// incoming is an attack on this base that has been dispatched and has not landed. It is
// written to the defender in the same commit as the dispatch, so the defender's base is
// never advanced past the attack's arrival time: the attack meets the garrison as it
// stood then (I7).
type incoming struct {
	ID         string `json:"id"`          // the attacking expedition's, or a rally's, ID
	AttackerID string `json:"attacker_id"` // the attacking player
	ArriveUnix int64  `json:"arrive_unix"`
}

// unitCounts splits a player's units by where they are. The total never changes
// except by training (more) or a fight (fewer): dispatch and return only move units
// between the two.
type unitCounts struct {
	Ready   int64 `json:"ready"`
	Away    int64 `json:"away"`    // on an expedition: always the sum of those expeditions' units
	Wounded int64 `json:"wounded"` // hurt in a fight: not available until a heal job finishes
}

// Job kinds. An empty kind is a build, for bases saved before kinds existed.
const (
	kindBuild = "build"
	kindTrain = "train"
	kindHeal  = "heal"
)

// queueEntry is one timed job: a building under construction or a batch in training.
// Reserved is what the job charged, kept so a cancel can refund it.
type queueEntry struct {
	JobID        string           `json:"job_id"`
	Kind         string           `json:"kind"`
	Target       string           `json:"target"`   // the building, or the unit type
	Quantity     int64            `json:"quantity"` // units in a training batch
	Reserved     map[string]int64 `json:"reserved"`
	FinishUnix   int64            `json:"finish_unix"`
	RuleRevision int              `json:"rule_revision"` // which tuning priced it
}

// placeBase gives a player's base a position on the map, fixed by their user ID so it
// never changes and needs no coordination. Two bases may share a tile: a title with a
// designed map chooses positions itself.
func placeBase(userID string, rules tuning) (x, y int) {
	h := sha256.Sum256([]byte(userID))
	return int(h[0]) % rules.MapSize, int(h[1]) % rules.MapSize
}

// newBase returns a player's first base at now.
func newBase(now time.Time, rules tuning) base {
	b := base{
		Balances:       map[string]int64{},
		Remainders:     map[string]int64{},
		Workers:        rules.StartWorkers,
		Buildings:      map[string]int64{},
		Units:          unitCounts{Ready: rules.StartUnits},
		Items:          map[string]int64{},
		Heroes:         map[string]heroState{},
		Queue:          []queueEntry{}, // Never nil, so the JSON is [] and not null.
		Expeditions:    []expedition{}, // Likewise.
		Missions:       []mission{},
		Incoming:       []incoming{},
		Reports:        []report{},
		AdvancedAtUnix: now.Unix(),
		Revision:       1,

		BoardRefilledUnix: now.Unix(),

		ProtectedUntilUnix: now.Unix() + rules.StartProtectionSeconds,
	}
	for _, res := range rules.Resources {
		b.Balances[res] = rules.StartBalances[res]
		b.Remainders[res] = 0
	}
	for name, n := range rules.StartBuildings {
		b.Buildings[name] = n
	}
	return b
}

// cloneBase deep-copies b, so a rule never changes the state it was given.
func cloneBase(b base) base {
	out := b
	out.Balances = copyMap(b.Balances)
	out.Remainders = copyMap(b.Remainders)
	out.Buildings = copyMap(b.Buildings)
	out.Items = copyMap(b.Items) // Never nil after a clone, so a rule can add to it.
	out.Incoming = append([]incoming{}, b.Incoming...)
	out.Reports = make([]report, len(b.Reports))
	for i, r := range b.Reports {
		r.Looted = copyMapOrNil(r.Looted)
		out.Reports[i] = r
	}
	out.Heroes = make(map[string]heroState, len(b.Heroes))
	for id, h := range b.Heroes {
		out.Heroes[id] = h
	}
	out.Expeditions = make([]expedition, len(b.Expeditions))
	for i, e := range b.Expeditions {
		if e.Loot != nil { // Optional, and never written in place: keep nil as nil.
			e.Loot = copyMap(e.Loot)
		}
		if e.Reward != nil {
			r := e.Reward.clone()
			e.Reward = &r
		}
		out.Expeditions[i] = e
	}
	out.Missions = make([]mission, len(b.Missions))
	for i, m := range b.Missions {
		m.Reward = m.Reward.clone()
		out.Missions[i] = m
	}
	out.Queue = make([]queueEntry, len(b.Queue))
	for i, e := range b.Queue {
		e.Reserved = copyMap(e.Reserved)
		out.Queue[i] = e
	}
	return out
}

// copyMapOrNil is copyMap that keeps a nil map nil, for optional fields.
func copyMapOrNil(m map[string]int64) map[string]int64 {
	if m == nil {
		return nil
	}
	return copyMap(m)
}

func copyMap(m map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func sortedKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
