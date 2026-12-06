package survival

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
)

// The command adapters: each takes a pure rule from the rule files and adds what only
// the Nakama layer can: a server-made seed, the due work the command schedules, and
// reads of other records. They are the only place pure rules meet nk.

func startBuildRule(_ caller, b base, req startBuildRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := startBuild(b, req, now, rules)
	return next, out, also{}, err
}

func trainRule(_ caller, b base, req trainRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := train(b, req, now, rules)
	return next, out, also{}, err
}

func cancelJobRule(_ caller, b base, req cancelJobRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := cancelJob(b, req, now, rules)
	return next, out, also{}, err
}

func healRule(_ caller, b base, req healRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := heal(b, req, now, rules)
	return next, out, also{}, err
}

// recruitRule draws with a fresh server-made seed. A retry after a version conflict draws
// again, which is fine: nothing was committed. A repeat of a committed request returns
// its receipt and never draws.
func recruitRule(_ caller, b base, req recruitRequest, now time.Time, rules tuning) (base, any, also, error) {
	seed, err := newSeed()
	if err != nil {
		return b, nil, also{}, err
	}
	next, out, err := recruit(b, req, now, rules, seed)
	return next, out, also{}, err
}

func levelHeroRule(_ caller, b base, req levelHeroRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := levelHero(b, req, now, rules)
	return next, out, also{}, err
}

func starHeroRule(_ caller, b base, req starHeroRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := starHero(b, req, now, rules)
	return next, out, also{}, err
}

func exploreRule(_ caller, b base, req exploreRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := explore(b, req, now, rules)
	return next, out, also{}, err
}

// startMissionRule decides a mission fought from the base at once. For a march mission it
// schedules the arrival in the same commit that sends the party (I4); the fight needs no seed.
func startMissionRule(c caller, b base, req startMissionRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := startMission(b, req, now, rules)
	if err != nil || out.Expedition == nil {
		return next, out, also{}, err
	}
	exp := *out.Expedition
	arrival, err := scheduleArrive(c.userID, exp, now, 0)
	if err != nil {
		return b, nil, also{}, err
	}
	marker, err := markerWrite(marchMarker(c.userID, next, exp, rules))
	if err != nil {
		return b, nil, also{}, err
	}
	c.afterCommit(func() { publishRegion(c.logger, c.nk, exp.X, exp.Y, rules) })
	return next, out, also{Writes: scheduleWrites(arrival, marker)}, nil
}

func unlockHeroRule(_ caller, b base, req unlockHeroRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, out, err := unlockHero(b, req, now, rules)
	return next, out, also{}, err
}

// dispatchRule schedules the arrival in the same commit that creates the expedition (I4).
func dispatchRule(c caller, b base, req dispatchRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, exp, err := dispatch(b, req, now, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	seed, err := newSeed()
	if err != nil {
		return b, nil, also{}, err
	}
	arrival, err := scheduleArrive(c.userID, exp, now, seed)
	if err != nil {
		return b, nil, also{}, err
	}
	marker, err := markerWrite(marchMarker(c.userID, next, exp, rules))
	if err != nil {
		return b, nil, also{}, err
	}
	c.afterCommit(func() { publishRegion(c.logger, c.nk, exp.X, exp.Y, rules) })
	return next, exp, also{Writes: scheduleWrites(arrival, marker)}, nil
}

// recallRule schedules the return in the same commit that turns the expedition round.
// The arrival scheduled earlier is now stale by revision and needs no deletion.
func recallRule(c caller, b base, req recallRequest, now time.Time, rules tuning) (base, any, also, error) {
	next, exp, err := recall(b, req, now, rules)
	if err != nil {
		return b, nil, also{}, err
	}
	home, err := scheduleReturn(c.userID, exp, now)
	if err != nil {
		return b, nil, also{}, err
	}
	writes := scheduleWrites(home)
	if exp.Kind == expAttack {
		// A recalled attack never lands, so the defender's base must stop waiting for it.
		cleared, err := clearIncoming(c, exp)
		if err != nil {
			return b, nil, also{}, err
		}
		writes = append(writes, cleared...)
	}
	return next, exp, also{Writes: writes}, nil
}

// newSeed returns a random seed from a secure source. It is made on the server and kept
// where clients cannot read it.
func newSeed() (int64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, fmt.Errorf("make seed: %w", err)
	}
	// Dropping the top bit keeps the value in int64 range and leaves 63 random bits.
	return int64(binary.LittleEndian.Uint64(buf[:]) >> 1), nil
}
