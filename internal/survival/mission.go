package survival

import (
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// The mission board: a building (the tower) offers a few missions at a time, and its level
// decides how many, how hard, and which kinds. Missions are battles that can be lost but never
// cost a unit or a hero, like the exploration path: the party wins when its power reaches the
// mission's. A lost mission stays on the board until it expires, so the player can grow and come
// back; a won one pays its reward and frees its slot.
//
// A mission type says what opens it (requirements, usually a tower level), how often a refill
// draws it, whether it is fought at the end of a march (a beast in its lair) or from the base,
// whether a hero fights it alone (a story chapter), and, for each tower level, its power and the
// rewards one of which a mission of that level pays.
//
// The board refills on a calendar: at every multiple of MissionRefillSeconds, missions that have
// expired and are not being fought leave, and empty slots fill from the types open at that
// moment. A tower finishing a level also fills the board at once. Both happen inside advance, at
// their own second, so advancing a base in one step or in many draws the same missions (I3). The
// draws come from the base's BoardSeed and a counter; the seed is not secret (the owner can read
// the base), and nothing it decides is worth predicting: every fight is a fixed power check.

var (
	errMissionNotFound  = runtime.NewError("no such mission on the board", 5)                  // NOT_FOUND
	errMissionExpired   = runtime.NewError("that mission has expired", 9)                      // FAILED_PRECONDITION
	errMissionUnderway  = runtime.NewError("a party is already on its way to that mission", 9) // FAILED_PRECONDITION
	errMissionNeedsHero = runtime.NewError("a hero fights this mission alone: name one", 3)    // INVALID_ARGUMENT
	errMissionNoUnits   = runtime.NewError("units are sent only to a mission that marches", 3) // INVALID_ARGUMENT
)

// missionType is one kind of mission.
type missionType struct {
	ID       string
	Requires []requirement // what must be true for a refill to draw it
	Weight   int64         // relative chance a refill draws it among the open types
	March    bool          // fought at the end of a march to a spot on the map, not from the base
	HeroOnly bool          // fought by a hero alone, with no units
	Levels   []missionLevel
}

// missionLevel is a mission type at one tower level, from 1. Above the last, the last applies.
type missionLevel struct {
	Power   int64    // the strength the party's power must reach
	Rewards []reward // a mission of this level pays one, drawn when it is offered
}

// mission is one offer on the board. Everything that decides it is copied in when it is drawn,
// so a retune never changes a mission already offered.
type mission struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Level        int    `json:"level"`
	Power        int64  `json:"power"`
	Reward       reward `json:"reward"`
	March        bool   `json:"march,omitempty"`
	HeroOnly     bool   `json:"hero_only,omitempty"`
	X            int    `json:"x,omitempty"` // a march mission's spot
	Y            int    `json:"y,omitempty"`
	ExpiresUnix  int64  `json:"expires_unix"`
	ExpeditionID string `json:"expedition_id,omitempty"` // the party marching to it; it cannot expire meanwhile
}

// towerLevel is the level of the building that holds the board.
func towerLevel(b base, rules tuning) int {
	return int(b.Buildings[rules.MissionBuilding])
}

// boardSlots is how many missions the board holds at the base's tower level: none without a
// tower, the last entry above the table.
func boardSlots(b base, rules tuning) int {
	level := towerLevel(b, rules)
	if level <= 0 || len(rules.MissionSlots) == 0 {
		return 0
	}
	return rules.MissionSlots[min(level, len(rules.MissionSlots))-1]
}

// nextRefill returns the first refill boundary after the last one the board took. advance pins
// the cursor of a base saved before the board existed (BoardRefilledUnix zero) before it looks.
func nextRefill(b base, rules tuning) (int64, bool) {
	if rules.MissionRefillSeconds <= 0 {
		return 0, false
	}
	return (b.BoardRefilledUnix/rules.MissionRefillSeconds + 1) * rules.MissionRefillSeconds, true
}

// drawMissionType picks an open type by weight, in tuning order.
func drawMissionType(r *rand.Rand, open []missionType) missionType {
	var total int64
	for _, mt := range open {
		total += mt.Weight
	}
	roll := r.Int64N(total)
	for _, mt := range open {
		roll -= mt.Weight
		if roll < 0 {
			return mt
		}
	}
	return open[len(open)-1]
}

// refillBoard is the board's refill at second at, on a base already advanced to it: expired
// missions nobody is fighting leave, and empty slots fill. b must be the caller's own copy.
func refillBoard(b base, at int64, rules tuning) base {
	kept := make([]mission, 0, len(b.Missions))
	for _, m := range b.Missions {
		if m.ExpeditionID == "" && m.ExpiresUnix <= at {
			continue
		}
		kept = append(kept, m)
	}
	b.Missions = kept

	free := boardSlots(b, rules) - len(b.Missions)
	if free <= 0 {
		return b
	}
	var open []missionType
	for _, mt := range rules.MissionTypes {
		if mt.Weight > 0 && len(mt.Levels) > 0 && meets(b, mt.Requires) {
			open = append(open, mt)
		}
	}
	if len(open) == 0 {
		return b
	}
	level := towerLevel(b, rules)
	for range free {
		b.BoardSerial++
		r := newRand(mixSeed(b.BoardSeed, "mission", b.BoardSerial))
		mt := drawMissionType(r, open)
		lv := mt.Levels[min(level, len(mt.Levels))-1]
		m := mission{
			ID:          "m" + strconv.FormatInt(b.BoardSerial, 10),
			Type:        mt.ID,
			Level:       min(level, len(mt.Levels)),
			Power:       lv.Power,
			March:       mt.March,
			HeroOnly:    mt.HeroOnly,
			ExpiresUnix: at + rules.MissionExpireSeconds,
		}
		if len(lv.Rewards) > 0 {
			m.Reward = lv.Rewards[r.IntN(len(lv.Rewards))].clone()
		}
		if mt.March {
			m.X, m.Y = r.IntN(rules.MapSize), r.IntN(rules.MapSize)
		}
		b.Missions = append(b.Missions, m)
	}
	return b
}

// findMission returns the index of the mission with the given ID.
func findMission(b base, id string) (int, bool) {
	for i, m := range b.Missions {
		if m.ID == id {
			return i, true
		}
	}
	return -1, false
}

// homeParty is a party fighting from the base: units ready units and, if heroID is set, that
// hero, who must be owned and idle. Exploration and missions fought from the base use it.
func homeParty(b base, units int64, heroID string, rules tuning) (party, error) {
	p := party{Units: units}
	if heroID == "" {
		return p, nil
	}
	st, owned := b.Heroes[heroID]
	def, known := heroDefByID(heroID, rules)
	if !owned || !known {
		return party{}, errHeroNotOwned
	}
	if st.Status != heroIdle {
		return party{}, errHeroBusy
	}
	p.HasHero, p.Hero, p.HeroState = true, def, st
	return p, nil
}

type startMissionRequest struct {
	RequestID string `json:"request_id"`
	MissionID string `json:"mission_id"`
	Units     int64  `json:"units,omitempty"`   // a march mission: how many go; otherwise every ready unit fights
	HeroID    string `json:"hero_id,omitempty"` // required for a hero-only mission
}

// missionOutcome answers start_mission. A mission fought from the base is decided at once:
// Victory, both powers, and the reward paid. A march mission is decided when the party arrives:
// Expedition is the party sent.
type missionOutcome struct {
	MissionID    string      `json:"mission_id"`
	Type         string      `json:"type"`
	Victory      bool        `json:"victory"`
	PartyPower   int64       `json:"party_power,omitempty"`
	MissionPower int64       `json:"mission_power"`
	Reward       reward      `json:"reward"`
	Expedition   *expedition `json:"expedition,omitempty"`
}

// startMission fights a mission on the board, on a base already advanced to now. A mission
// fought from the base is decided at once: a win pays its reward and takes it off the board; a
// defeat changes nothing, and the mission stays for another try. A march mission sends the
// party (launch, as any expedition) and marks the mission as being fought; the arrival decides it
// (arriveMission). A rejection leaves the base unchanged.
func startMission(b base, req startMissionRequest, now time.Time, rules tuning) (base, missionOutcome, error) {
	idx, ok := findMission(b, req.MissionID)
	if !ok {
		return b, missionOutcome{}, errMissionNotFound
	}
	m := b.Missions[idx]
	if m.ExpeditionID != "" {
		return b, missionOutcome{}, errMissionUnderway
	}
	if now.Unix() >= m.ExpiresUnix {
		return b, missionOutcome{}, errMissionExpired
	}
	if m.HeroOnly && req.HeroID == "" {
		return b, missionOutcome{}, errMissionNeedsHero
	}
	out := missionOutcome{MissionID: m.ID, Type: m.Type, MissionPower: m.Power}

	if m.March {
		next, exp, err := launch(b, launchSpec{ID: req.RequestID, Units: req.Units, HeroID: req.HeroID, X: m.X, Y: m.Y, Kind: expMission, MissionID: m.ID}, now, rules)
		if err != nil {
			return b, missionOutcome{}, err
		}
		next.Missions[idx].ExpeditionID = exp.ID
		out.Expedition = &exp
		return next, out, nil
	}

	if req.Units != 0 {
		return b, missionOutcome{}, errMissionNoUnits
	}
	units := b.Units.Ready
	if m.HeroOnly {
		units = 0
	}
	p, err := homeParty(b, units, req.HeroID, rules)
	if err != nil {
		return b, missionOutcome{}, err
	}
	out.PartyPower = partyPower(p, rules)
	if out.PartyPower < m.Power {
		return b, out, nil
	}
	out.Victory = true
	out.Reward = m.Reward.clone()
	next := grant(cloneBase(b), out.Reward)
	next.Missions = append(next.Missions[:idx], next.Missions[idx+1:]...)
	return next, out, nil
}

// arriveMission applies the arrival of the march mission expedition id, scheduled against
// revision, at dueAt, on a base already advanced to it (I7). The party fights the mission with
// what it took; nothing is lost either way. A win takes the mission off the board and the party
// carries its reward home (finishReturn grants it); a defeat frees the mission for another try.
// The expedition turns for home. It reports false, changing nothing, when the work is stale or
// already applied.
func arriveMission(b base, id string, revision int64, dueAt time.Time, rules tuning) (base, expedition, bool) {
	idx, ok := findExpedition(b, id)
	if !ok {
		return b, expedition{}, false
	}
	exp := b.Expeditions[idx]
	if exp.Revision != revision || exp.Phase != phaseMarching || exp.Kind != expMission {
		return b, expedition{}, false
	}

	next := cloneBase(b)
	exp.Outcome = outcomeDefeat
	if mi, found := findMission(next, exp.MissionID); found {
		m := next.Missions[mi]
		if partyPower(partyFor(b, exp, rules), rules) >= m.Power {
			exp.Outcome = outcomeVictory
			r := m.Reward.clone()
			exp.Reward = &r
			next.Missions = append(next.Missions[:mi], next.Missions[mi+1:]...)
		} else {
			next.Missions[mi].ExpeditionID = ""
		}
	}
	exp.Phase = phaseReturning
	exp.HomeUnix = dueAt.Unix() + marchSeconds(b.X, b.Y, exp.X, exp.Y, rules)
	exp.Revision++
	next.Expeditions[idx] = exp
	next.Revision++
	return next, exp, true
}

// releaseMission frees the mission a recalled march was going to fight, so it can be tried
// again. b must be the caller's own copy.
func releaseMission(b base, exp expedition) base {
	if exp.Kind != expMission {
		return b
	}
	if mi, found := findMission(b, exp.MissionID); found && b.Missions[mi].ExpeditionID == exp.ID {
		b.Missions[mi].ExpeditionID = ""
	}
	return b
}
