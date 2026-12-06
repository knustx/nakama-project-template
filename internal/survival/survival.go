// Package survival is the survival-strategy genre's compiled core: a persistent base that
// produces and consumes while its player is offline, timed jobs, heroes, expeditions on a
// shared map, fights, attacks between players, alliances and rallies, and world events.
//
// A game wires it in with three calls from InitModule: UseProfile (optional), Register, and
// Collections (passed to exposure.Register). Everything else is unexported: clients reach the
// package only through the RPCs Register installs, listed with their payloads in
// .claude/skills/survival-command/contract.md.
//
// # Layout
//
// Rules are pure functions of state, a request, the time, and the tuning. They never see nk
// or the clock, so the same function serves a player command, a due-work handler, and a
// test:
//
//   - state.go: the base record.
//   - items.go: items (shards included) and the reward bundle every source of gain pays.
//   - requirement.go, explore.go: building-level gates; the exploration path of stages.
//   - mission.go: the mission board, its calendar refill, and missions fought from the base or
//     at the end of a march.
//   - advance.go, events.go: production, upkeep, job completion, world events and waves
//     over time.
//   - build.go, hero.go: build, train, heal, cancel; recruit, level, and star a hero.
//   - combat.go, expedition.go, attack.go: guardians and fights, marches, attacks and
//     protection.
//   - alliance.go, rally.go: the alliance roster and roles, joint attacks.
//   - battle.go, encounter.go: fights played live.
//   - worldmap.go: what a viewer may be shown.
//   - settle.go: when a command must wait for a step that is due.
//
// The Nakama glue reads, calls a rule, and commits once: rpc.go (the command runner),
// commands.go, the *_rpc.go and *_due.go files, alliance_mirror.go, and battle_match.go.
//
// # Numbers
//
// Quantities are integer milli-units and rates are milli-units per hour, so advancing a base
// once or in many steps gives the same result (invariant I3 of the genre document). The
// fraction left when a rate does not divide evenly is carried in Remainders.
//
// Every name and number in tuning.go, roster.go, and profiles.go is a PLACEHOLDER for a
// title to replace. They belong in the game document's Vocabulary and Tuning sections.
package survival

import (
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
)

const (
	// Collection holds each player's base. Only the server writes it: pass it to
	// exposure.Register.
	Collection = "base"

	// worldID is the key of the player's base. A title with several worlds puts the
	// world ID here (a decision the genre document lists).
	worldID = "world1"
)

// RPC IDs are the client contract: lowercase, stable, and recorded in the game document's
// Client contract table. Each command's operation name in its receipt is its RPC ID.
const (
	rpcIDGetBase      = "get_base"
	rpcIDStartBuild   = "start_build"
	rpcIDTrain        = "train"
	rpcIDCancelJob    = "cancel_job"
	rpcIDDispatch     = "dispatch_expedition"
	rpcIDRecall       = "recall_expedition"
	rpcIDHeal         = "heal"
	rpcIDRecruit      = "recruit_hero"
	rpcIDLevelHero    = "level_hero"
	rpcIDStarHero     = "star_hero"
	rpcIDUnlockHero   = "unlock_hero"
	rpcIDExplore      = "explore"
	rpcIDStartMission = "start_mission"
	rpcIDAttack       = "attack"

	opStartBuild   = rpcIDStartBuild
	opTrain        = rpcIDTrain
	opCancelJob    = rpcIDCancelJob
	opDispatch     = rpcIDDispatch
	opRecall       = rpcIDRecall
	opHeal         = rpcIDHeal
	opRecruit      = rpcIDRecruit
	opLevelHero    = rpcIDLevelHero
	opStarHero     = rpcIDStarHero
	opUnlockHero   = rpcIDUnlockHero
	opExplore      = rpcIDExplore
	opStartMission = rpcIDStartMission
	opAttack       = rpcIDAttack
)

// Collections lists every collection this package owns. Only the server writes them:
// pass them to exposure.Register.
func Collections() []string {
	return []string{Collection, tileCollection, allianceCollection, rallyCollection, encounterCollection, markerCollection}
}

// Register registers the survival RPCs and binds the due-work kinds that apply the timed
// steps of an expedition. Call it before the worker's Register.
func Register(initializer runtime.Initializer, worker *duework.Worker) error {
	worker.Handle(dueKindArrive, handleArrive)
	worker.Handle(dueKindReturn, handleReturn)
	worker.Handle(dueKindMissionArrive, handleMissionArrive)
	worker.Handle(dueKindAttack, handleAttack)
	worker.Handle(dueKindEncounter, handleEncounterTimeout)
	worker.Handle(dueKindAllianceMirror, handleAllianceMirror)

	if err := initializer.RegisterRpc(rpcIDGetBase, rpcGetBase); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDStartBuild, commandRPC(opStartBuild, func(r startBuildRequest) string { return r.RequestID }, startBuildRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDTrain, commandRPC(opTrain, func(r trainRequest) string { return r.RequestID }, trainRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDCancelJob, commandRPC(opCancelJob, func(r cancelJobRequest) string { return r.RequestID }, cancelJobRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDDispatch, commandRPC(opDispatch, func(r dispatchRequest) string { return r.RequestID }, dispatchRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDRecall, commandRPC(opRecall, func(r recallRequest) string { return r.RequestID }, recallRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDHeal, commandRPC(opHeal, func(r healRequest) string { return r.RequestID }, healRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDRecruit, commandRPC(opRecruit, func(r recruitRequest) string { return r.RequestID }, recruitRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDLevelHero, commandRPC(opLevelHero, func(r levelHeroRequest) string { return r.RequestID }, levelHeroRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDStarHero, commandRPC(opStarHero, func(r starHeroRequest) string { return r.RequestID }, starHeroRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDUnlockHero, commandRPC(opUnlockHero, func(r unlockHeroRequest) string { return r.RequestID }, unlockHeroRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDExplore, commandRPC(opExplore, func(r exploreRequest) string { return r.RequestID }, exploreRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDStartMission, commandRPC(opStartMission, func(r startMissionRequest) string { return r.RequestID }, startMissionRule)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDAttack, commandRPC(opAttack, func(r attackRequest) string { return r.RequestID }, attackRule)); err != nil {
		return err
	}
	if err := registerAlliance(initializer); err != nil {
		return err
	}
	if err := registerRally(initializer, worker); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDStartBattle, rpcStartBattle); err != nil {
		return err
	}
	if err := initializer.RegisterMatch(battleModule, newBattleMatch); err != nil {
		return err
	}
	return registerWorldMap(initializer)
}
