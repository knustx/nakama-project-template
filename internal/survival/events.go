package survival

import (
	"sort"
	"strconv"
)

// World events: things that happen to every player on a shared calendar, whether or not
// they are online. A rule repeats on a schedule, so what is active at any moment, and when
// the next change comes, are pure functions of the time. That means no storage, no due work,
// and no fan-out over players: a base that has been away for days finds out what it missed the
// next time it is advanced, with each event applied at its own time (I2, I13).
//
// Two kinds, from one rule. A rate event changes production or upkeep for as long as it is
// active (a blizzard that raises the cost of keeping warm, a thaw that eases it). A wave also
// attacks: at its start every base that is not shielded is raided by the rule's enemy, with the
// base's own garrison defending, and the result is decided by a seed made from the event and
// the base's position, so it is the same however the base is advanced to that time.

// eventRule is one repeating event.
type eventRule struct {
	ID              string
	Name            string
	PeriodSeconds   int64  // how often it repeats
	OffsetSeconds   int64  // when the first one starts, from the Unix epoch
	DurationSeconds int64  // how long each lasts
	ProductionPct   int64  // added to every resource's production while active
	UpkeepPct       int64  // added to upkeep while active: 100 doubles it
	WaveEnemyID     string // if set, this enemy attacks every unshielded base at each start
}

func defaultEvents() []eventRule {
	return []eventRule{
		{ID: "blizzard", Name: "Blizzard", PeriodSeconds: 24 * 3600, OffsetSeconds: 0, DurationSeconds: 2 * 3600, UpkeepPct: 100},
		{ID: "thaw", Name: "Thaw", PeriodSeconds: 24 * 3600, OffsetSeconds: 6 * 3600, DurationSeconds: 3 * 3600, ProductionPct: 25},
		{ID: "raiders", Name: "Raider Wave", PeriodSeconds: 3 * 24 * 3600, OffsetSeconds: 20 * 3600, DurationSeconds: 3600, WaveEnemyID: "scavengers"},
	}
}

// floorMod is a mod that is never negative.
func floorMod(a, m int64) int64 { return ((a % m) + m) % m }

// valid reports whether the rule can repeat: a positive period, and a duration within it.
func (e eventRule) valid() bool {
	return e.PeriodSeconds > 0 && e.DurationSeconds > 0 && e.DurationSeconds <= e.PeriodSeconds
}

// activeAt reports whether the event is on at time t. A start is inclusive and an end is
// exclusive, so it is active for exactly DurationSeconds.
func (e eventRule) activeAt(t int64) bool {
	return e.valid() && floorMod(t-e.OffsetSeconds, e.PeriodSeconds) < e.DurationSeconds
}

// startsAt reports whether one of the event's starts falls exactly at t.
func (e eventRule) startsAt(t int64) bool {
	return e.valid() && floorMod(t-e.OffsetSeconds, e.PeriodSeconds) == 0
}

// nextChange returns the first time after t at which the event turns on or off.
func (e eventRule) nextChange(t int64) (int64, bool) {
	if !e.valid() {
		return 0, false
	}
	into := floorMod(t-e.OffsetSeconds, e.PeriodSeconds) // seconds since the latest start
	next := t - into + e.PeriodSeconds                   // the next start
	if into < e.DurationSeconds && e.DurationSeconds < e.PeriodSeconds {
		next = t - into + e.DurationSeconds // it ends first
	}
	return next, true
}

// nextEventChange is the first time after t at which any rule turns on or off.
func nextEventChange(t int64, rules tuning) (int64, bool) {
	found, earliest := false, int64(0)
	for _, e := range rules.Events {
		if c, ok := e.nextChange(t); ok && (!found || c < earliest) {
			earliest, found = c, true
		}
	}
	return earliest, found
}

// eventModifiers is the sum of the percentages of the events active at t.
func eventModifiers(t int64, rules tuning) (productionPct, upkeepPct int64) {
	for _, e := range rules.Events {
		if e.activeAt(t) {
			productionPct += e.ProductionPct
			upkeepPct += e.UpkeepPct
		}
	}
	return productionPct, upkeepPct
}

// eventWindow is one occurrence of an event, for a client to show.
type eventWindow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	StartUnix int64  `json:"start_unix"`
	EndUnix   int64  `json:"end_unix"`
	Active    bool   `json:"active"`
	Wave      bool   `json:"wave,omitempty"`
}

// eventTimeline lists the occurrences of every event that are active at now or begin within
// the next horizonSeconds, soonest first.
func eventTimeline(now, horizonSeconds int64, rules tuning) []eventWindow {
	var out []eventWindow
	for _, e := range rules.Events {
		if !e.valid() {
			continue
		}
		start := now - floorMod(now-e.OffsetSeconds, e.PeriodSeconds) // the latest start at or before now
		for ; start <= now+horizonSeconds; start += e.PeriodSeconds {
			end := start + e.DurationSeconds
			if end <= now {
				continue
			}
			out = append(out, eventWindow{ID: e.ID, Name: e.Name, StartUnix: start, EndUnix: end, Active: start <= now, Wave: e.WaveEnemyID != ""})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartUnix != out[j].StartUnix {
			return out[i].StartUnix < out[j].StartUnix
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// waveSeed decides a wave's fight for one base. It depends only on the event, when it started,
// and where the base stands, so advancing a base to that time in one step or many gives the
// same result. It is not secret: the outcome depends only on numbers the player can see, and
// the only thing they can do about it is build a stronger garrison.
func waveSeed(e eventRule, startUnix int64, b base) int64 {
	return mixSeed(startUnix, "wave:"+e.ID+":"+strconv.Itoa(b.X)+","+strconv.Itoa(b.Y), 0)
}

// applyEventStarts applies the waves that begin at time at, in the order the rules are listed.
func applyEventStarts(b base, at int64, rules tuning) base {
	for _, e := range rules.Events {
		if e.WaveEnemyID != "" && e.startsAt(at) {
			b = applyWave(b, e, at, rules)
		}
	}
	return b
}

// applyWave sends a wave's enemy against b at the moment the wave starts, and returns the
// base after it. A base that is shielded at that moment is not attacked (I13) and is only told.
// Otherwise the enemy's power swings by the seeded roll against the base's garrison, as in an
// attack: a win for the enemy costs the garrison dearly, takes loot above the vault, wounds the
// defending hero, and shields the base for a while so waves do not chain; a win for the
// garrison costs it little. Either way the base is told, in its reports.
func applyWave(b base, e eventRule, startUnix int64, rules tuning) base {
	enemy, known := rules.enemyByID(e.WaveEnemyID)
	if !known {
		return b
	}
	next := cloneBase(b)
	rep := report{AttackerID: "wave:" + e.ID, AtUnix: startUnix, Outcome: reportDefended}

	if b.ProtectedUntilUnix > startUnix {
		rep.Outcome = reportBlocked
		return withReport(next, rep)
	}

	defp := defenders(b, rules)
	dp := partyPower(defp, rules)
	ep := enemyPower(enemy)
	roll := newRand(waveSeed(e, startUnix, b)).Int64N(2*rules.RollSpreadPct+1) - rules.RollSpreadPct
	effective := ep * (100 + roll) / 100
	enemyWins := effective >= dp

	dead, wounded := casualtiesFor(defp.Units, !enemyWins, dp, effective, heroReduction(defp, rules), rules.WoundedPct)
	next.Units.Ready -= dead + wounded
	next.Units.Wounded += wounded
	rep.UnitsLost, rep.Wounded = dead+wounded, wounded

	if enemyWins {
		rep.Outcome = reportRaided
		loot := lootFrom(b.Balances, 1<<60, rules)
		for res, n := range loot {
			next.Balances[res] -= n
		}
		rep.Looted = loot
		if defp.HasHero {
			if h, ok := next.Heroes[defp.Hero.ID]; ok {
				h.Status = heroWounded
				h.WoundedUntilUnix = startUnix + rules.HeroWoundSeconds
				next.Heroes[defp.Hero.ID] = h
			}
		}
		next.ProtectedUntilUnix = max(next.ProtectedUntilUnix, startUnix+rules.HitProtectionSeconds)
	}
	return withReport(next, rep)
}

// withReport adds a report to b, keeping the newest maxReports.
func withReport(b base, r report) base {
	b.Reports = append(b.Reports, r)
	if len(b.Reports) > maxReports {
		b.Reports = append([]report{}, b.Reports[len(b.Reports)-maxReports:]...)
	}
	b.Revision++
	return b
}

// enemyByID returns the roster enemy with the ID.
func (t tuning) enemyByID(id string) (enemyDef, bool) {
	for _, e := range t.Enemies {
		if e.ID == id {
			return e, true
		}
	}
	return enemyDef{}, false
}
