package survival

import (
	"fmt"
	"testing"
	"time"
)

// describeBase is a one-line summary for logs and test failures.
func describeBase(b base) string {
	return fmt.Sprintf("rev %d at %d balances %v rem %v buildings %v queue %d shortage %ds",
		b.Revision, b.AdvancedAtUnix, b.Balances, b.Remainders, b.Buildings, len(b.Queue), b.ShortageSecs)
}

const t0 = int64(1_000_000)

func at(sec int64) time.Time { return time.Unix(t0+sec, 0) }

func freshBase(t *testing.T) (base, tuning) {
	t.Helper()
	rules := defaultTuning()
	return newBase(at(0), rules), rules
}
