package survival

import (
	"encoding/json"
	"strings"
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

// The board's seed decides every mission the board will offer. It lives in the stored base and
// must never be in what a client is sent (I14).
func TestClientViewHidesTheBoardSeed(t *testing.T) {
	b, _ := freshBase(t)
	b.BoardSeed = 987654321

	view := clientView(b)
	if view.BoardSeed != 0 || b.BoardSeed != 987654321 {
		t.Fatalf("view seed %d, stored seed %d: the view must hide it and leave the base alone", view.BoardSeed, b.BoardSeed)
	}
	sent, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sent), "seed") || strings.Contains(string(sent), "987654321") {
		t.Fatalf("a client would be sent the seed: %s", sent)
	}
	stored, _ := json.Marshal(b)
	if !strings.Contains(string(stored), "987654321") {
		t.Fatal("the stored base lost its seed: the board could not draw the same missions after a restart")
	}
}
