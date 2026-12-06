package survival

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestOverdueStep(t *testing.T) {
	now := at(100)
	withExpeditions := func(es ...expedition) base {
		b, _ := freshBase(t)
		b.Expeditions = es
		return b
	}
	tests := []struct {
		name string
		b    base
		want int64
		ok   bool
	}{
		{"nothing out", withExpeditions(), 0, false},
		{"arrival one second in the future is not overdue", withExpeditions(expedition{Phase: phaseMarching, ArriveUnix: t0 + 101}), 0, false},
		{"arrival at exactly now is overdue", withExpeditions(expedition{Phase: phaseMarching, ArriveUnix: t0 + 100}), t0 + 100, true},
		{"arrival in the past is overdue", withExpeditions(expedition{Phase: phaseMarching, ArriveUnix: t0 + 40}), t0 + 40, true},
		{"a return is a step too", withExpeditions(expedition{Phase: phaseReturning, HomeUnix: t0 + 90}), t0 + 90, true},
		{"a marching party's return time does not count yet", withExpeditions(expedition{Phase: phaseMarching, ArriveUnix: t0 + 500, HomeUnix: t0 + 1}), 0, false},
		{"a returning party's arrival time is already applied", withExpeditions(expedition{Phase: phaseReturning, ArriveUnix: t0 + 1, HomeUnix: t0 + 500}), 0, false},
		{"a rally's units are waiting on its deadline", withExpeditions(expedition{Phase: phaseMustering, ArriveUnix: t0 + 100}), t0 + 100, true},
		{"a rally whose deadline is still ahead is not overdue", withExpeditions(expedition{Phase: phaseMustering, ArriveUnix: t0 + 101}), 0, false},
		{"the earliest of several", withExpeditions(
			expedition{ID: "a", Phase: phaseMarching, ArriveUnix: t0 + 80},
			expedition{ID: "b", Phase: phaseReturning, HomeUnix: t0 + 30},
			expedition{ID: "c", Phase: phaseMarching, ArriveUnix: t0 + 60}), t0 + 30, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := overdueStep(tc.b, now)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("overdueStep = (%d, %v), want (%d, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}

	t.Run("an attack marching on this base is a step too", func(t *testing.T) {
		b, _ := freshBase(t)
		b.Incoming = []incoming{{ID: "x", AttackerID: "u", ArriveUnix: t0 + 70}}
		if got, ok := overdueStep(b, now); !ok || got != t0+70 {
			t.Fatalf("got (%d, %v)", got, ok)
		}
		if _, ok := overdueStep(b, at(69)); ok {
			t.Fatal("not overdue before it lands")
		}
	})
}

func TestReadViewStopsAtAnUnappliedStep(t *testing.T) {
	b, rules := freshBase(t)
	b.Expeditions = []expedition{{ID: "e", Phase: phaseMarching, ArriveUnix: t0 + 50}}

	view := readView(b, at(500), rules)
	if !view.Settling || view.AdvancedAtUnix != t0+50 {
		t.Fatalf("settling=%v advanced to +%d, want a view as of the step's due time +50", view.Settling, view.AdvancedAtUnix-t0)
	}
	if want := advance(b, at(50), rules); !reflect.DeepEqual(view.Balances, want.Balances) {
		t.Fatal("the view must be exactly the base as of the due time")
	}

	// With nothing overdue the read is simply advanced to now.
	b.Expeditions = []expedition{{ID: "e", Phase: phaseMarching, ArriveUnix: t0 + 5000}}
	view = readView(b, at(500), rules)
	if view.Settling || view.AdvancedAtUnix != t0+500 {
		t.Fatalf("settling=%v advanced to +%d", view.Settling, view.AdvancedAtUnix-t0)
	}
}

func TestRulesAt(t *testing.T) {
	if r, ok := rulesAt(currentRevision); !ok || r.RuleRevision != currentRevision {
		t.Fatalf("current revision: %v %v", r.RuleRevision, ok)
	}
	if r, ok := rulesAt(0); !ok || r.RuleRevision != 1 {
		t.Fatalf("a record saved before revisions existed is revision 1: %v %v", r.RuleRevision, ok)
	}
	if _, ok := rulesAt(999); ok {
		t.Fatal("an undefined revision must not be silently replaced by the current table")
	}

	t.Run("an old revision keeps resolving under its own table after a retune", func(t *testing.T) {
		old := tuningHistory[1]
		defer func() { tuningHistory[1] = old; delete(tuningHistory, 2) }()
		tuningHistory[1] = func() tuning { r := defaultTuning(); r.CarryPerUnit = 111; return r }
		tuningHistory[2] = func() tuning { r := defaultTuning(); r.CarryPerUnit = 222; r.RuleRevision = 2; return r }
		one, _ := rulesAt(1)
		two, _ := rulesAt(2)
		if one.CarryPerUnit != 111 || two.CarryPerUnit != 222 {
			t.Fatalf("revision 1 carries %d, revision 2 carries %d", one.CarryPerUnit, two.CarryPerUnit)
		}
	})
}

func TestDispatchRecordsTheRuleRevision(t *testing.T) {
	b, rules := freshBase(t)
	rules.RuleRevision = 7
	_, exp, err := dispatch(b, dispatchRequest{RequestID: "e", X: 1, Y: 1, Units: 1}, at(0), rules)
	if err != nil || exp.RuleRevision != 7 {
		t.Fatalf("err=%v revision=%d", err, exp.RuleRevision)
	}
}

func TestPlaceBase(t *testing.T) {
	rules := defaultTuning()
	x1, y1 := placeBase("user-1", rules)
	x2, y2 := placeBase("user-1", rules)
	if x1 != x2 || y1 != y2 {
		t.Fatal("a base's position must never change")
	}
	seen := map[[2]int]bool{}
	for i := 0; i < 2000; i++ {
		x, y := placeBase(fmt.Sprintf("user-%d", i), rules)
		if !validTile(x, y, rules) {
			t.Fatalf("user-%d placed off the map at (%d,%d)", i, x, y)
		}
		seen[[2]int{x, y}] = true
	}
	if len(seen) < rules.MapSize*rules.MapSize*6/10 {
		t.Fatalf("2000 users landed on only %d of %d tiles: positions are not spread out", len(seen), rules.MapSize*rules.MapSize)
	}
}

func TestMarchSecondsUsesBothEnds(t *testing.T) {
	rules := defaultTuning()
	step := rules.MarchSecondsPerTile
	tests := []struct {
		fx, fy, tx, ty int
		want           int64
	}{
		{3, 3, 3, 3, 1},         // the same tile still takes a second
		{3, 3, 3, 4, step},      // one tile
		{3, 3, 5, 1, 4 * step},  // rows and columns both count
		{5, 1, 3, 3, 4 * step},  // and it is the same either way
		{0, 0, 9, 9, 18 * step}, // the far corner
	}
	for _, tc := range tests {
		if got := marchSeconds(tc.fx, tc.fy, tc.tx, tc.ty, rules); got != tc.want {
			t.Errorf("(%d,%d)->(%d,%d) = %d, want %d", tc.fx, tc.fy, tc.tx, tc.ty, got, tc.want)
		}
	}

	b, _ := freshBase(t)
	b.X, b.Y = 4, 4
	_, exp, err := dispatch(b, dispatchRequest{RequestID: "e", X: 4, Y: 6, Units: 1}, at(0), rules)
	if err != nil || exp.ArriveUnix != t0+2*step {
		t.Fatalf("a base at (4,4) is two tiles from (4,6): arrival +%d, err %v", exp.ArriveUnix-t0, err)
	}
	// The way home is measured from the same base.
	_, _, arrived, ok := arrive(advance(withExp(b, exp), time.Unix(exp.ArriveUnix, 0), rules), "e", exp.Revision, newTile(4, 6, rules), time.Unix(exp.ArriveUnix, 0), 1, rules)
	if !ok || arrived.HomeUnix != exp.ArriveUnix+2*step {
		t.Fatalf("home +%d after arrival, want +%d", arrived.HomeUnix-exp.ArriveUnix, 2*step)
	}
}

// withExp returns b with exp added, as dispatch would leave it.
func withExp(b base, exp expedition) base {
	b = cloneBase(b)
	b.Expeditions = append(b.Expeditions, exp)
	return b
}

func TestRetrySettling(t *testing.T) {
	old := settleDelay
	settleDelay = time.Millisecond
	defer func() { settleDelay = old }()

	t.Run("succeeds once the step has been applied", func(t *testing.T) {
		calls := 0
		err := retrySettling(context.Background(), func() error {
			calls++
			if calls < 3 {
				return errSettling
			}
			return nil
		})
		if err != nil || calls != 3 {
			t.Fatalf("err=%v calls=%d", err, calls)
		}
	})
	t.Run("gives up after the retry limit and says why", func(t *testing.T) {
		calls := 0
		err := retrySettling(context.Background(), func() error { calls++; return errSettling })
		if !errors.Is(err, errSettling) || calls != settleRetries {
			t.Fatalf("err=%v calls=%d, want %d", err, calls, settleRetries)
		}
	})
	t.Run("any other error is returned at once", func(t *testing.T) {
		boom, calls := errors.New("boom"), 0
		err := retrySettling(context.Background(), func() error { calls++; return boom })
		if !errors.Is(err, boom) || calls != 1 {
			t.Fatalf("err=%v calls=%d", err, calls)
		}
	})
	t.Run("stops waiting when the caller is gone", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		err := retrySettling(ctx, func() error { calls++; return errSettling })
		if !errors.Is(err, errSettling) || calls != 1 {
			t.Fatalf("err=%v calls=%d", err, calls)
		}
	})
}
