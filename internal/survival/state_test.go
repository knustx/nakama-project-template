package survival

import (
	"testing"
)

func TestNewBase(t *testing.T) {
	b, rules := freshBase(t)
	if b.Balances[resourceFood] != rules.StartBalances[resourceFood] || b.Workers != rules.StartWorkers || b.Revision != 1 {
		t.Fatalf("new base = %s", describeBase(b))
	}
	if b.AdvancedAtUnix != t0 {
		t.Fatalf("advanced_at = %d, want %d", b.AdvancedAtUnix, t0)
	}
}
