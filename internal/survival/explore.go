package survival

import (
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Exploration: a fixed path of stages, each guarded by a stronger enemy, that a player clears in
// order. It exists to make a player keep growing: a stage is cleared only when the party's power
// reaches the stage's, and nothing is lost either way, so the only way forward is to get
// stronger (more units, a better hero).
//
// The fight is deterministic on purpose. A loss costs nothing, so a random roll would only teach
// players to retry until they were lucky; a fixed power check makes the next stage a target to
// grow towards. A stage may also require a building level (requirement), usually the
// headquarters. Its reward is paid once, on the first clear: the path cannot be farmed.
//
// The party is every ready unit plus an optional idle hero. Units away on an expedition or
// wounded do not count. No unit or hero leaves the base, so exploring needs no march, no due
// work, and no shared record: it is one command on the player's own base.

var (
	errPathComplete = runtime.NewError("every stage is already cleared", 9)         // FAILED_PRECONDITION
	errStageLocked  = runtime.NewError("the next stage needs a higher building", 9) // FAILED_PRECONDITION
)

// stageDef is one stage on the path. The stage's number is its position, from 1.
type stageDef struct {
	Power    int64         // the strength the party's power must reach
	Requires []requirement // besides clearing the stage before it
	Reward   reward        // paid on the first clear
}

type exploreRequest struct {
	RequestID string `json:"request_id"`
	HeroID    string `json:"hero_id,omitempty"` // an idle hero to fight with, if any
}

type exploreOutcome struct {
	Stage      int    `json:"stage"` // the stage fought
	Victory    bool   `json:"victory"`
	PartyPower int64  `json:"party_power"`
	StagePower int64  `json:"stage_power"`
	Reward     reward `json:"reward"` // empty on a defeat
}

// nextStage returns the stage after the highest one cleared, and its number from 1.
func nextStage(b base, rules tuning) (stageDef, int, bool) {
	if b.ExploreStage < 0 || b.ExploreStage >= len(rules.Stages) {
		return stageDef{}, 0, false
	}
	return rules.Stages[b.ExploreStage], b.ExploreStage + 1, true
}

// explore fights the next stage on a base already advanced to now. A victory records the stage
// as cleared and grants its reward. A defeat changes nothing: it is an outcome, not an error, so
// the client is told how far short the party was. A rejection (no stage left, a building too
// low, a hero that cannot fight) leaves the base unchanged.
func explore(b base, req exploreRequest, _ time.Time, rules tuning) (base, exploreOutcome, error) {
	stage, number, ok := nextStage(b, rules)
	if !ok {
		return b, exploreOutcome{}, errPathComplete
	}
	if !meets(b, stage.Requires) {
		return b, exploreOutcome{}, errStageLocked
	}

	p, err := homeParty(b, b.Units.Ready, req.HeroID, rules)
	if err != nil {
		return b, exploreOutcome{}, err
	}

	out := exploreOutcome{Stage: number, PartyPower: partyPower(p, rules), StagePower: stage.Power}
	if out.PartyPower < stage.Power {
		return b, out, nil
	}
	out.Victory = true
	out.Reward = stage.Reward.clone()
	next := grant(cloneBase(b), out.Reward)
	next.ExploreStage = number
	return next, out, nil
}
