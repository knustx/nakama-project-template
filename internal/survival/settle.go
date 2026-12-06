package survival

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Settling (I7). A due step, such as an expedition arriving, is applied by the worker
// at its due time. Until then the base must not be advanced past that time: production
// between the step's due time and now would be computed without the step's effect (a
// party's cargo, a returning unit), and then the step would be applied "late". So while
// a step is overdue and unapplied, a command waits for it, and a read shows the base as
// of the step's due time and says it is settling.
//
// The worker normally applies a step within a tick, so the wait is brief. If the worker
// is stalled the player's commands return ABORTED (retry) until it recovers, which is
// the honest answer: acting on a base with results missing from it would be wrong.

var errSettling = runtime.NewError("results of an earlier step are being applied: retry shortly", 10) // ABORTED

const settleRetries = 5

// settleDelay is how long a command waits between tries. A variable only so a test need
// not sleep.
var settleDelay = 300 * time.Millisecond

// overdueStep returns the due time of the earliest step that is due at or before now and
// not yet applied, and whether there is one. A step is unapplied while its expedition
// is still in the phase the step moves it out of.
func overdueStep(b base, now time.Time) (int64, bool) {
	t := now.Unix()
	earliest, found := int64(0), false
	consider := func(due int64) {
		if due <= t && (!found || due < earliest) {
			earliest, found = due, true
		}
	}
	for _, e := range b.Expeditions {
		switch e.Phase {
		case phaseMarching, phaseMustering:
			consider(e.ArriveUnix)
		case phaseEngaged:
			consider(e.DeadlineUnix)
		case phaseReturning:
			consider(e.HomeUnix)
		}
	}
	for _, in := range b.Incoming {
		consider(in.ArriveUnix)
	}
	return earliest, found
}

// retrySettling runs attempt again, a few times with a short pause, while it fails with
// errSettling, so a command that arrives in the moment before the worker applies a step
// succeeds instead of bouncing to the client.
func retrySettling(ctx context.Context, attempt func() error) error {
	var err error
	for i := 0; i < settleRetries; i++ {
		if err = attempt(); !errors.Is(err, errSettling) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(settleDelay):
		}
	}
	return err
}

// tuningHistory holds every tuning table that has been in force, by revision. A title that
// retunes adds a new revision and bumps currentRevision, and keeps the old ones: work
// already in flight (an expedition) resolves under the table that priced it, not under
// whatever is current when the worker gets to it.
const currentRevision = 1

var tuningHistory = map[int]func() tuning{
	currentRevision: defaultTuning,
}

// rulesAt returns the tuning table for a revision. A zero revision, from a record saved
// before revisions were stored, is revision 1. It reports false for a revision that was
// never defined, which is an error to surface rather than to paper over with the current
// table.
func rulesAt(revision int) (tuning, bool) {
	if revision == 0 {
		revision = 1
	}
	build, ok := tuningHistory[revision]
	if !ok {
		return tuning{}, false
	}
	return build(), true
}

// advanceTo advances b to a due step's time for a due-work handler. It refuses, with an
// error that makes the worker retry the item later, when an earlier step on this base has
// not been applied yet: advancing past it would compute production without that step's
// effect (I7). The worker normally applies a base's steps in due order, so this only bites
// when an earlier step failed and a later one reached the front.
func advanceTo(b base, dueAt time.Time, rules tuning) (base, error) {
	if earlier, overdue := overdueStep(b, dueAt); overdue && earlier < dueAt.Unix() {
		return b, fmt.Errorf("a step due at %d has not been applied; cannot advance the base to %d", earlier, dueAt.Unix())
	}
	return advance(b, dueAt, rules), nil
}

// overdueIncoming lists the incoming marks that are due at or before now.
func overdueIncoming(b base, now time.Time) []incoming {
	var out []incoming
	for _, in := range b.Incoming {
		if in.ArriveUnix <= now.Unix() {
			out = append(out, in)
		}
	}
	return out
}

// dropOrphanedIncoming removes the overdue incoming marks whose cause no longer exists.
//
// A mark makes the defender wait for an attack (I7), and the attack's due work was committed
// with it (I4) and is deleted in the same commit that clears the mark (I8). So a live mark always
// has a live cause, and the worker will land it, however late: nothing is ever dropped for being
// old, which would lose an attack the worker was merely slow to apply. The one way a mark can
// outlive its cause is a fault outside the rules, such as an operator deleting records by hand.
// That must not lock the defender for ever, so an overdue mark is checked against its cause: an
// attack mark needs its attacker's expedition still marching as an attack, and a rally mark needs
// the rally record. The returned base is a copy; the caller's commit (or no commit, for a read)
// decides whether the removal lasts. It reads only when a mark is overdue.
func dropOrphanedIncoming(ctx context.Context, nk runtime.NakamaModule, b base, now time.Time) (base, error) {
	overdue := overdueIncoming(b, now)
	if len(overdue) == 0 {
		return b, nil
	}
	next := b
	for _, in := range overdue {
		live, err := incomingHasCause(ctx, nk, in)
		if err != nil {
			return b, err
		}
		if !live {
			next = removeIncoming(next, in.AttackerID, in.ID)
		}
	}
	return next, nil
}

// incomingHasCause reports whether the attack or rally a mark stands for is still pending.
func incomingHasCause(ctx context.Context, nk runtime.NakamaModule, in incoming) (bool, error) {
	if strings.HasPrefix(in.ID, rallyIDPrefix) {
		if !validRallyID(in.ID) {
			return false, nil
		}
		obj, _, err := readRallyRecord(ctx, nk, in.ID)
		return obj != nil, err
	}
	if !validUserID(in.AttackerID) {
		return false, nil
	}
	obj, attacker, err := readBase(ctx, nk, in.AttackerID)
	if err != nil || obj == nil {
		return false, err
	}
	return attackStillPending(attacker, in.ID), nil
}

// attackStillPending reports whether the attacker's base has the attack with this ID on its way.
func attackStillPending(attacker base, id string) bool {
	i, found := findExpedition(attacker, id)
	return found && attacker.Expeditions[i].Kind == expAttack && attacker.Expeditions[i].Phase == phaseMarching
}
