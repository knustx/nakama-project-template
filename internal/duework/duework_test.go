package duework

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestClaimable(t *testing.T) {
	now := time.Unix(1000, 0)
	tests := []struct {
		name string
		w    Work
		want bool
	}{
		{"pending, due one second ago", Work{DueAtUnix: 999, State: dueStatePending}, true},
		{"pending, due exactly now", Work{DueAtUnix: 1000, State: dueStatePending}, true},
		{"pending, due one second from now", Work{DueAtUnix: 1001, State: dueStatePending}, false},
		{"claimed, claim still valid", Work{DueAtUnix: 900, State: dueStateClaimed, ClaimExpiresUnix: 1001}, false},
		{"claimed, claim expires exactly now", Work{DueAtUnix: 900, State: dueStateClaimed, ClaimExpiresUnix: 1000}, true},
		{"claimed, claim expired", Work{DueAtUnix: 900, State: dueStateClaimed, ClaimExpiresUnix: 500}, true},
		{"parked is never claimable", Work{DueAtUnix: 1, State: dueStateFailed}, false},
		{"unknown state", Work{DueAtUnix: 1, State: "weird"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := claimable(tc.w, now); got != tc.want {
				t.Fatalf("claimable = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClaimed(t *testing.T) {
	now := time.Unix(1000, 0)
	w := Work{ID: "x", DueAtUnix: 900, State: dueStatePending, Attempts: 1}
	got := claimed(w, "worker-a", now, 30*time.Second)
	if got.State != dueStateClaimed || got.ClaimOwner != "worker-a" || got.ClaimExpiresUnix != 1030 {
		t.Fatalf("claimed = %+v", got)
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts = %d: taking a claim must not use an attempt, only a failure does", got.Attempts)
	}
	if w.State != dueStatePending || w.ClaimOwner != "" {
		t.Fatal("claimed must not modify its argument")
	}
}

func TestReleased(t *testing.T) {
	held := claimed(Work{ID: "x", DueAtUnix: 900, State: dueStatePending, Attempts: 2}, "worker-a", time.Unix(1000, 0), 30*time.Second)

	t.Run("a failure uses an attempt", func(t *testing.T) {
		got := released(held, true)
		if got.State != dueStatePending || got.ClaimOwner != "" || got.ClaimExpiresUnix != 0 || got.Attempts != 3 {
			t.Fatalf("released = %+v", got)
		}
		if !claimable(got, time.Unix(1000, 0)) {
			t.Fatal("a released item is claimable again at once, without waiting for the claim to expire")
		}
	})
	t.Run("a conflict or shutdown does not", func(t *testing.T) {
		if got := released(held, false); got.Attempts != 2 || got.State != dueStatePending {
			t.Fatalf("released = %+v", got)
		}
	})
	t.Run("abandoned claims never park a healthy item", func(t *testing.T) {
		w := Work{State: dueStatePending}
		for i := 0; i < 100; i++ {
			w = released(claimed(w, "o", time.Unix(1000, 0), time.Second), false)
		}
		if exhausted(w, dueWorkMaxAttempts) {
			t.Fatal("repeated uncounted releases must not exhaust the item")
		}
	})
	t.Run("repeated failures do park it", func(t *testing.T) {
		w := Work{State: dueStatePending}
		for i := 0; i < dueWorkMaxAttempts; i++ {
			w = released(claimed(w, "o", time.Unix(1000, 0), time.Second), true)
		}
		if !exhausted(w, dueWorkMaxAttempts) {
			t.Fatal("counted failures must exhaust the item")
		}
	})
}

func TestExhausted(t *testing.T) {
	for attempts, want := range map[int]bool{0: false, 4: false, 5: true, 6: true} {
		if got := exhausted(Work{Attempts: attempts}, 5); got != want {
			t.Errorf("exhausted(attempts=%d) = %v, want %v", attempts, got, want)
		}
	}
}

func TestSortDue(t *testing.T) {
	items := []Work{
		{ID: "c", DueAtUnix: 20, Seq: 1},
		{ID: "b", DueAtUnix: 10, Seq: 2},
		{ID: "a", DueAtUnix: 10, Seq: 1},
		{ID: "d", DueAtUnix: 10, Seq: 2},
	}
	sortDue(items)
	var order []string
	for _, w := range items {
		order = append(order, w.ID)
	}
	if got := strings.Join(order, ""); got != "abdc" {
		t.Fatalf("order = %s, want abdc (due time, then seq, then ID)", got)
	}
}

func TestDueWorkID(t *testing.T) {
	if got := ID("deposit_mature", "user1", "req1"); got != "deposit_mature:user1:req1" {
		t.Fatalf("id = %q", got)
	}
	if ID("k", "a", "b") == ID("k", "a", "c") {
		t.Fatal("different parts must give different IDs")
	}
}

func TestSweepDue(t *testing.T) {
	last := time.Unix(1000, 0)
	tests := []struct {
		name string
		now  time.Time
		last time.Time
		want bool
	}{
		{"never swept sweeps at once", time.Unix(5, 0), time.Time{}, true},
		{"just before the interval", last.Add(time.Minute - time.Second), last, false},
		{"exactly the interval", last.Add(time.Minute), last, true},
		{"after the interval", last.Add(time.Hour), last, true},
		{"immediately after a sweep", last, last, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sweepDue(tc.now, tc.last, time.Minute); got != tc.want {
				t.Fatalf("sweepDue = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDueWorkQuery(t *testing.T) {
	q := dueWorkQuery(time.Unix(1234, 0))
	if !strings.Contains(q, "1234") || !strings.Contains(q, dueStateFailed) {
		t.Fatalf("query %q must bound due_at at now and exclude parked items", q)
	}
}

func TestNewDueWork(t *testing.T) {
	w, err := Schedule("deposit_mature", []string{"u", "r"}, time.Unix(500, 0), 3, map[string]string{"user_id": "u"})
	if err != nil {
		t.Fatal(err)
	}
	if w.Version != "*" {
		t.Errorf("version = %q, want \"*\"", w.Version)
	}
	if w.UserID != "" || w.PermissionRead != 0 || w.PermissionWrite != 0 {
		t.Errorf("due work must be system-owned with no client access: %+v", w)
	}
	if w.Collection != Collection || w.Key != "deposit_mature:u:r" {
		t.Errorf("identity = %s/%s", w.Collection, w.Key)
	}
	var got Work
	if err := json.Unmarshal([]byte(w.Value), &got); err != nil {
		t.Fatal(err)
	}
	if got.DueAtUnix != 500 || got.Seq != 3 || got.State != dueStatePending || got.Kind != "deposit_mature" {
		t.Errorf("stored record = %+v", got)
	}
	if _, err := Schedule("k", nil, time.Unix(1, 0), 0, make(chan int)); err == nil {
		t.Error("an unmarshalable payload must return an error")
	}
}

func TestRedrivable(t *testing.T) {
	cool := int64(dueWorkRedriveAfter / time.Second)
	parked := func(at, due int64) Work { return Work{State: dueStateFailed, ParkedAtUnix: at, DueAtUnix: due} }
	now := time.Unix(10_000, 0)
	tests := []struct {
		name string
		w    Work
		want bool
	}{
		{"parked long enough ago", parked(10_000-cool-1, 100), true},
		{"parked exactly the cool-off ago", parked(10_000-cool, 100), true},
		{"one second short of the cool-off", parked(10_000-cool+1, 100), false},
		{"parked just now", parked(10_000, 100), false},
		{"parked before parking was timestamped", parked(0, 100), false},
		{"a pending item is not parked", Work{State: dueStatePending, ParkedAtUnix: 1, DueAtUnix: 100}, false},
		{"not due yet", parked(10_000-cool-1, 10_001), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := redrivable(tc.w, now); got != tc.want {
				t.Fatalf("redrivable = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRedriven(t *testing.T) {
	w := Work{ID: "x", Kind: "k", DueAtUnix: 5, State: dueStateFailed, Attempts: dueWorkMaxAttempts, ParkedAtUnix: 99, ClaimOwner: "o", ClaimExpiresUnix: 7}
	got := redriven(w)
	if got.State != dueStatePending || got.Attempts != 0 || got.ParkedAtUnix != 0 || got.ClaimOwner != "" || got.ClaimExpiresUnix != 0 {
		t.Fatalf("redriven = %+v", got)
	}
	if got.ID != "x" || got.Kind != "k" || got.DueAtUnix != 5 {
		t.Fatal("redriving must keep what the item is and when it was due")
	}
	if !claimable(got, time.Unix(100, 0)) || exhausted(got, dueWorkMaxAttempts) {
		t.Fatal("a redriven item must be claimable and have its attempts back")
	}
	if w.State != dueStateFailed {
		t.Fatal("redriven must not modify its argument")
	}
}
