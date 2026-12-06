package survival

import (
	"math"
	"time"
)

const secondsPerHour = 3600

// netRates returns the net change per hour for every resource at the base's current
// buildings and workers, with no world event in force: production minus upkeep. It can be
// negative.
func netRates(b base, rules tuning) map[string]int64 {
	return ratesWith(b, rules, 0, 0)
}

// ratesAt is netRates with the world events that are active at time t applied.
func ratesAt(b base, rules tuning, t int64) map[string]int64 {
	productionPct, upkeepPct := eventModifiers(t, rules)
	return ratesWith(b, rules, productionPct, upkeepPct)
}

// ratesWith computes net rates with productionPct added to every resource's production and
// upkeepPct to upkeep. The percentages apply to each total once, so the result never depends
// on how many buildings made it up.
func ratesWith(b base, rules tuning, productionPct, upkeepPct int64) map[string]int64 {
	production := make(map[string]int64, len(rules.Resources))
	for name, count := range b.Buildings {
		rule, ok := rules.Buildings[name]
		if !ok {
			continue
		}
		for res, perHour := range rule.Produces {
			production[res] += perHour * count
		}
	}
	rates := make(map[string]int64, len(rules.Resources))
	for _, res := range rules.Resources {
		rates[res] = production[res] * (100 + productionPct) / 100
	}
	rates[rules.UpkeepResource] -= rules.UpkeepPerWorker * b.Workers * (100 + upkeepPct) / 100
	return rates
}

// storageCaps returns the cap for every resource at the base's current buildings.
func storageCaps(b base, rules tuning) map[string]int64 {
	caps := make(map[string]int64, len(rules.Resources))
	for _, res := range rules.Resources {
		caps[res] = rules.BaseCap
	}
	for name, count := range b.Buildings {
		rule, ok := rules.Buildings[name]
		if !ok {
			continue
		}
		for res, bonus := range rule.CapBonus {
			caps[res] += bonus * count
		}
	}
	return caps
}

// advanceResource moves one resource forward dt seconds at a constant net rate
// (milli-units per hour) and cap. It returns the new balance and remainder, and how
// many of the dt seconds the resource was empty while its rate was negative.
//
// The value is kept as balance*3600 + remainder, an exact integer, so splitting dt
// anywhere gives the same result as not splitting it.
func advanceResource(balance, remainder, rate, limit, dt int64) (newBalance, newRemainder, shortage int64) {
	if dt <= 0 {
		return balance, remainder, 0
	}
	if rate >= 0 {
		if balance >= limit {
			return balance, 0, 0
		}
		v := remainder + rate*dt
		balance += v / secondsPerHour
		if balance >= limit {
			return limit, 0, 0
		}
		return balance, v % secondsPerHour, 0
	}

	drain := -rate
	v := balance*secondsPerHour + remainder
	if v >= drain*dt {
		v -= drain * dt
		return v / secondsPerHour, v % secondsPerHour, 0
	}
	// The stock runs out partway through: it is empty for the rest of dt.
	return 0, 0, dt - v/drain
}

// accrue advances every resource from b.AdvancedAtUnix to the given time at the
// base's current rates and caps. It changes no buildings and completes no jobs.
func accrue(b base, to int64, rules tuning) base {
	dt := to - b.AdvancedAtUnix
	if dt <= 0 {
		return b
	}
	// The segment is entirely within one regime of world events, because advance splits it at
	// every change, so the rates are those in force when it starts.
	rates, caps := ratesAt(b, rules, b.AdvancedAtUnix), storageCaps(b, rules)
	for _, res := range rules.Resources {
		bal, rem, short := advanceResource(b.Balances[res], b.Remainders[res], rates[res], caps[res], dt)
		b.Balances[res], b.Remainders[res] = bal, rem
		if res == rules.UpkeepResource {
			b.ShortageSecs += short
		}
	}
	b.AdvancedAtUnix = to
	return b
}

// nextFinished returns the index of the queued job that finishes first at or before
// t, or -1. Jobs finishing at the same second resolve by job ID, so the order never
// depends on queue position.
func nextFinished(queue []queueEntry, t int64) int {
	best := -1
	for i, e := range queue {
		if e.FinishUnix > t {
			continue
		}
		if best < 0 || e.FinishUnix < queue[best].FinishUnix ||
			(e.FinishUnix == queue[best].FinishUnix && e.JobID < queue[best].JobID) {
			best = i
		}
	}
	return best
}

// advance catches the base up to now: it accrues production and upkeep, completes jobs as
// they finish, and applies world events as they begin and end, all in time order. The
// interval is split at every completion and at every change of a world event, so each stretch
// uses the rates and caps in force during it (I2, I13). A completed building changes the rates
// for the time after it, not before. The events are a calendar (events.go), so the points it
// splits at are the same however the base is advanced: in one step, or in many (I3). At the
// very second an event changes, the event comes first and a job finishing that second completes
// after it: the order is fixed, and an event is never skipped because a job landed on its second.
func advance(b base, now time.Time, rules tuning) base {
	b = cloneBase(b)
	t := now.Unix()
	if t < b.AdvancedAtUnix {
		return b // The clock went backwards. Never run time in reverse.
	}
	if b.BoardRefilledUnix == 0 {
		// A base saved before the board existed: its refills count from where it stands now. This
		// is pinned here, once, because the loop below moves AdvancedAtUnix, and a cursor that
		// followed it would skip a refill that lands on the same second as an event or a job.
		b.BoardRefilledUnix = b.AdvancedAtUnix
	}
	for {
		i := nextFinished(b.Queue, t)
		boundary, hasBoundary := nextEventChange(b.AdvancedAtUnix, rules)
		if hasBoundary && boundary > t {
			hasBoundary = false
		}
		refill, hasRefill := nextRefill(b, rules)
		if hasRefill && refill > t {
			hasRefill = false
		}
		if i < 0 && !hasBoundary && !hasRefill {
			break
		}
		// Of the three kinds of step, the earliest goes first. At the same second the order is
		// fixed: a world event, then a finished job, then the board's refill, so a tower level
		// finishing that second already counts for the refill.
		jobAt := int64(math.MaxInt64)
		if i >= 0 {
			jobAt = b.Queue[i].FinishUnix
		}
		if hasBoundary && boundary <= jobAt && (!hasRefill || boundary <= refill) {
			// A world event turns on or off before the next job finishes (or at the same second).
			b = accrue(b, boundary, rules)
			b = recoverHeroes(b, boundary) // a hero healed by now is available to the wave
			b = applyEventStarts(b, boundary, rules)
			continue
		}
		if hasRefill && refill < jobAt {
			b = accrue(b, refill, rules)
			b = recoverHeroes(b, refill)
			b = refillBoard(b, refill, rules)
			b.BoardRefilledUnix = refill
			continue
		}
		job := b.Queue[i]
		b = accrue(b, job.FinishUnix, rules)
		switch job.Kind {
		case kindTrain:
			b.Units.Ready += job.Quantity
		case kindHeal:
			healed := min(job.Quantity, b.Units.Wounded)
			b.Units.Wounded -= healed
			b.Units.Ready += healed
		default: // kindBuild, or an entry saved before kinds existed
			b.Buildings[job.Target]++
			if job.Target == rules.MissionBuilding {
				// A new tower level opens slots and types now, not at the next refill.
				b = refillBoard(b, job.FinishUnix, rules)
			}
		}
		b.Queue = append(b.Queue[:i], b.Queue[i+1:]...)
	}
	b = accrue(b, t, rules)
	return recoverHeroes(b, t)
}
