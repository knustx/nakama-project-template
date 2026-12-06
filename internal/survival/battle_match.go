package survival

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// The authoritative match that plays an interactive encounter live. It owns nothing durable:
// it holds the fight's state in memory, relays the player's stance each round into the pure
// battleRound, tells the player what happened, and when the fight is over applies the result
// through applyEncounterNow, the same function the timeout uses. If the match is lost (a
// restart) or the player never comes, the encounter's timeout decides the fight instead, so
// nothing depends on this match finishing.
//
// Messages, as JSON:
//
//	client -> server  op 1 (opStance):  {"stance": "assault" | "guard" | "retreat"}
//	server -> client  op 2 (opState):   the battleState after each round, and on joining
//	server -> client  op 3 (opResult):  {"outcome": ..., "dead": n, "wounded": n} once applied

const (
	battleModule = "survival_battle"

	// outcomeDecidedElsewhere is what the player is told when the timeout decided the fight
	// before their finished battle could be applied.
	outcomeDecidedElsewhere = "decided_elsewhere"

	opStance = 1
	opState  = 2
	opResult = 3

	battleTickRate      = 2   // ticks a second
	battleIdleTicks     = 120 // with nobody joined for this long, the match closes itself
	battleApplyAttempts = 20  // ticks a finished fight keeps trying to be applied before the timeout is left to do it
)

type stanceMessage struct {
	Stance string `json:"stance"`
}

type resultMessage struct {
	Outcome string `json:"outcome"`
	Dead    int64  `json:"dead"`
	Wounded int64  `json:"wounded"`
}

// battleMatchState is the match's in-memory state.
type battleMatchState struct {
	encounter encounter
	party     party
	enemy     enemyDef
	rules     tuning
	battle    battleState
	presence  runtime.Presence // nil until the player joins
	idleTicks int
	applyTry  int
}

type battleMatch struct{}

// newBattleMatch is the factory registered with Nakama.
func newBattleMatch(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule) (runtime.Match, error) {
	return &battleMatch{}, nil
}

func (m *battleMatch) MatchInit(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, params map[string]interface{}) (interface{}, int, string) {
	id, _ := params["encounter_id"].(string)
	if id == "" {
		logger.Error("Battle match started without an encounter ID")
		return nil, 0, ""
	}
	encObj, enc, err := readEncounter(ctx, nk, id)
	if err != nil || encObj == nil {
		logger.Warn("Battle match cannot load encounter %q (err=%v): closing", id, err)
		return nil, 0, ""
	}
	rules, known := rulesAt(enc.RuleRevision)
	enemy, found := enc.enemy(rules)
	if !known || !found {
		logger.Error("Battle match for encounter %q has no tuning or enemy: closing", id)
		return nil, 0, ""
	}
	p := enc.party(rules)
	state := &battleMatchState{encounter: enc, party: p, enemy: enemy, rules: rules, battle: newBattle(p, enemy, rules)}
	// An empty label: a match label is visible to clients that list matches, and the encounter's
	// ID contains the player's user ID. Nothing looks a battle up by label.
	return state, battleTickRate, ""
}

func (m *battleMatch) MatchJoinAttempt(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ runtime.MatchDispatcher, _ int64, state interface{}, presence runtime.Presence, _ map[string]string) (interface{}, bool, string) {
	s, ok := state.(*battleMatchState)
	if !ok {
		return state, false, "the battle has no state"
	}
	switch {
	case presence.GetUserId() != s.encounter.UserID:
		return s, false, "this battle belongs to another player"
	case s.presence != nil && s.presence.GetSessionId() != presence.GetSessionId():
		return s, false, "this battle is already open on another connection"
	}
	return s, true, ""
}

func (m *battleMatch) MatchJoin(_ context.Context, logger runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, dispatcher runtime.MatchDispatcher, _ int64, state interface{}, presences []runtime.Presence) interface{} {
	s, ok := state.(*battleMatchState)
	if !ok {
		return state
	}
	if len(presences) > 0 {
		s.presence, s.idleTicks = presences[0], 0
		sendState(logger, dispatcher, s)
	}
	return s
}

func (m *battleMatch) MatchLeave(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ runtime.MatchDispatcher, _ int64, state interface{}, presences []runtime.Presence) interface{} {
	s, ok := state.(*battleMatchState)
	if !ok {
		return state
	}
	for _, p := range presences {
		if s.presence != nil && p.GetSessionId() == s.presence.GetSessionId() {
			s.presence = nil // the fight stays where it is; the player may come back
		}
	}
	return s
}

func (m *battleMatch) MatchLoop(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, _ int64, state interface{}, messages []runtime.MatchData) interface{} {
	s, ok := state.(*battleMatchState)
	if !ok {
		return nil // nothing to play: end the match, and the timeout decides the fight
	}
	if time.Now().Unix() >= s.encounter.DeadlineUnix {
		return nil // out of time: the timeout decides it
	}
	if s.presence == nil {
		if s.idleTicks++; s.idleTicks > battleIdleTicks {
			return nil
		}
	}

	if !s.battle.Done {
		for _, msg := range messages {
			if msg.GetOpCode() != opStance || s.presence == nil || msg.GetUserId() != s.presence.GetUserId() {
				continue
			}
			var in stanceMessage
			if json.Unmarshal(msg.GetData(), &in) != nil || !validStance(in.Stance) {
				continue
			}
			s.battle = battleRound(s.battle, s.party, s.enemy, in.Stance, s.encounter.Seed, s.rules)
			sendState(logger, dispatcher, s)
			break // one move per tick
		}
	}

	if !s.battle.Done {
		return s
	}
	fight := battleFight(s.battle, s.party, s.rules)
	err := applyEncounterNow(ctx, logger, nk, s.encounter.ID, fight, time.Now().UTC())
	if err == nil {
		sendResult(logger, dispatcher, s, fight)
		return nil
	}
	if errors.Is(err, errEncounterGone) {
		// The timeout got there first, so this fight's result was not the one applied. Say so
		// instead of reporting a result that did not happen.
		sendDecidedElsewhere(logger, dispatcher, s)
		return nil
	}
	s.applyTry++
	if s.applyTry >= battleApplyAttempts {
		logger.Warn("Giving up applying battle %q, leaving it to the timeout: %v", s.encounter.ID, err)
		return nil
	}
	return s // a step on the base is still being applied, or a write raced: try again next tick
}

func (m *battleMatch) MatchTerminate(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ runtime.MatchDispatcher, _ int64, state interface{}, _ int) interface{} {
	return state
}

func (m *battleMatch) MatchSignal(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ runtime.MatchDispatcher, _ int64, state interface{}, _ string) (interface{}, string) {
	return state, ""
}

func sendState(logger runtime.Logger, dispatcher runtime.MatchDispatcher, s *battleMatchState) {
	if s.presence == nil {
		return
	}
	data, err := json.Marshal(s.battle)
	if err != nil {
		logger.Error("Marshal battle state: %v", err)
		return
	}
	if err := dispatcher.BroadcastMessage(opState, data, []runtime.Presence{s.presence}, nil, true); err != nil {
		logger.Warn("Broadcast battle state: %v", err)
	}
}

func sendDecidedElsewhere(logger runtime.Logger, dispatcher runtime.MatchDispatcher, s *battleMatchState) {
	if s.presence == nil {
		return
	}
	data, err := json.Marshal(resultMessage{Outcome: outcomeDecidedElsewhere})
	if err != nil {
		return
	}
	if err := dispatcher.BroadcastMessage(opResult, data, []runtime.Presence{s.presence}, nil, true); err != nil {
		logger.Warn("Broadcast battle result: %v", err)
	}
}

func sendResult(logger runtime.Logger, dispatcher runtime.MatchDispatcher, s *battleMatchState, fight fightResult) {
	if s.presence == nil {
		return
	}
	outcome := s.battle.Outcome
	data, err := json.Marshal(resultMessage{Outcome: outcome, Dead: fight.Dead, Wounded: fight.Wounded})
	if err != nil {
		return
	}
	if err := dispatcher.BroadcastMessage(opResult, data, []runtime.Presence{s.presence}, nil, true); err != nil {
		logger.Warn("Broadcast battle result: %v", err)
	}
}
