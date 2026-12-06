package survival

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCanAct(t *testing.T) {
	rules := defaultTuning()
	tests := []struct {
		state  int
		action string
		want   bool
	}{
		{roleLeader, actContribute, true},
		{roleAdmin, actContribute, true},
		{roleMember, actContribute, true},
		{roleMember, actStartProject, false},
		{roleAdmin, actStartProject, true},
		{roleLeader, actStartProject, true},
		{roleAdmin, actKick, true},
		{roleMember, actKick, false},
		{roleLeader, actPromote, true},
		{roleAdmin, actPromote, false},
		{roleMember, actJoinRally, true},
		{roleAdmin, actLaunchRally, true},
		{roleMember, actLaunchRally, false},
		{3, actContribute, false},  // not a role
		{4, actContribute, false},  // nor this
		{-1, actContribute, false}, // nor is garbage
		{roleAdmin, actTransfer, false},
		{roleLeader, actTransfer, true},
		{roleLeader, "an action nobody defined", false},
	}
	for _, tc := range tests {
		if got := canAct(tc.state, tc.action, rules); got != tc.want {
			t.Errorf("canAct(%d, %q) = %v, want %v", tc.state, tc.action, got, tc.want)
		}
	}
}

func TestValidAllianceName(t *testing.T) {
	for name, want := range map[string]bool{
		"":                      false,
		"ab":                    false,
		"abc":                   true,
		strings.Repeat("a", 30): true,
		strings.Repeat("a", 31): false,
		" padded":               false,
		"padded ":               false,
		"Frost Wardens":         true,
		strings.Repeat("é", 30): true, // counted in characters, not bytes
		strings.Repeat("é", 31): false,
	} {
		if got := validAllianceName(name); got != want {
			t.Errorf("validAllianceName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestGroupRequestID(t *testing.T) {
	for in, want := range map[string]string{
		`{"request_id":"r1"}`:       "r1",
		`{"request_id":"r1","x":2}`: "r1",
		`{}`:                        "",
		``:                          "",
		`not json`:                  "",
		`{"request_id":7}`:          "",
	} {
		if got := groupRequestID(in); got != want {
			t.Errorf("groupRequestID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCharge(t *testing.T) {
	b, _ := richBase(t)
	b.Balances = map[string]int64{resourceFood: 500, resourceWood: 500}
	next, err := charge(b, map[string]int64{resourceWood: 500})
	if err != nil || next.Balances[resourceWood] != 0 || b.Balances[resourceWood] != 500 {
		t.Fatalf("exactly affordable: err=%v wood=%d", err, next.Balances[resourceWood])
	}
	before := cloneBase(b)
	same, err := charge(b, map[string]int64{resourceFood: 100, resourceWood: 501})
	if !errors.Is(err, errCannotAfford) || !reflect.DeepEqual(same, before) {
		t.Fatalf("one short must charge nothing at all: err=%v", err)
	}
}

func TestJoinAndLeave(t *testing.T) {
	b, _ := freshBase(t)
	joined, err := joinAlliance(b, "g1")
	if err != nil || joined.AllianceID != "g1" || b.AllianceID != "" {
		t.Fatalf("err=%v id=%q", err, joined.AllianceID)
	}
	if _, err := joinAlliance(joined, "g2"); !errors.Is(err, errAlreadyInAlliance) {
		t.Fatalf("joining a second alliance: %v", err)
	}
	if left := leaveAlliance(joined); left.AllianceID != "" || joined.AllianceID != "g1" {
		t.Fatal("leave must clear the cache on a copy")
	}
}

func startedAlliance(t *testing.T, id string) (allianceRecord, tuning) {
	t.Helper()
	rules := defaultTuning()
	a, err := startProject(newAlliance("g1", "leader"), id, rules)
	if err != nil {
		t.Fatal(err)
	}
	return a, rules
}

func TestStartProject(t *testing.T) {
	rules := defaultTuning()
	t.Run("opens a project with zero progress on every resource it needs", func(t *testing.T) {
		a := newAlliance("g1", "leader")
		next, err := startProject(a, "granary", rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Project == nil || next.Project.ID != "granary" || len(next.Project.Progress) != 2 {
			t.Fatalf("project = %+v", next.Project)
		}
		for res, p := range next.Project.Progress {
			if p != 0 || next.Project.Target[res] <= 0 {
				t.Fatalf("%s: progress %d target %d", res, p, next.Project.Target[res])
			}
		}
		if a.Project != nil || next.Revision != a.Revision+1 {
			t.Fatal("startProject must work on a copy and bump the revision")
		}
	})
	t.Run("rejections", func(t *testing.T) {
		active, _ := startedAlliance(t, "watchtower")
		done := newAlliance("g1", "leader")
		done.Completed = []string{"watchtower"}
		for name, tc := range map[string]struct {
			a    allianceRecord
			id   string
			want error
		}{
			"one is already in progress": {active, "granary", errProjectActive},
			"an unknown project":         {newAlliance("g1", "leader"), "moon base", errUnknownProject},
			"a completed project":        {done, "watchtower", errProjectDone},
		} {
			before := cloneAlliance(tc.a)
			next, err := startProject(tc.a, tc.id, rules)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(next, before) {
				t.Errorf("%s: err = %v", name, err)
			}
		}
	})
}

func TestContribute(t *testing.T) {
	need := defaultProjects()[0].Target[resourceWood] // the watchtower: wood only

	t.Run("takes what is offered and charges exactly that", func(t *testing.T) {
		b, _ := richBase(t)
		a, rules := startedAlliance(t, "watchtower")
		nb, na, out, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: 100_000}}, rules)
		if err != nil {
			t.Fatal(err)
		}
		if nb.Balances[resourceWood] != b.Balances[resourceWood]-100_000 || na.Project.Progress[resourceWood] != 100_000 {
			t.Fatalf("wood %d, progress %d", nb.Balances[resourceWood], na.Project.Progress[resourceWood])
		}
		if out.Completed || out.Contributed[resourceWood] != 100_000 || out.Level != 1 {
			t.Fatalf("outcome = %+v", out)
		}
		if a.Project.Progress[resourceWood] != 0 || b.Balances[resourceWood] != 100_000_000 {
			t.Fatal("contribute modified its inputs")
		}
	})

	t.Run("nobody overpays: only what the project still needs is taken", func(t *testing.T) {
		b, _ := richBase(t)
		a, rules := startedAlliance(t, "watchtower")
		a.Project.Progress[resourceWood] = need - 30_000
		nb, _, out, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: 90_000_000}}, rules)
		if err != nil {
			t.Fatal(err)
		}
		if out.Contributed[resourceWood] != 30_000 || nb.Balances[resourceWood] != b.Balances[resourceWood]-30_000 {
			t.Fatalf("contributed %d, wood now %d", out.Contributed[resourceWood], nb.Balances[resourceWood])
		}
	})

	t.Run("the contribution that reaches the target completes it, once", func(t *testing.T) {
		b, _ := richBase(t)
		a, rules := startedAlliance(t, "watchtower")
		_, done, out, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: need}}, rules)
		if err != nil || !out.Completed {
			t.Fatalf("err=%v outcome=%+v", err, out)
		}
		if done.Project != nil || done.Level != 2 || len(done.Completed) != 1 || done.Completed[0] != "watchtower" || out.Level != 2 {
			t.Fatalf("alliance after completion: %+v", done)
		}
		// A second contribution that raced the first finds no project: nothing is taken (I8).
		same, _, _, err := contribute(b, done, contributeRequest{Resources: map[string]int64{resourceWood: 1000}}, rules)
		if !errors.Is(err, errNoProject) || !reflect.DeepEqual(same, b) {
			t.Fatalf("a contribution after completion: err=%v", err)
		}
	})

	t.Run("one unit short of the target does not complete it, and the next unit does", func(t *testing.T) {
		b, _ := richBase(t)
		a, rules := startedAlliance(t, "watchtower")
		_, short, out, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: need - 1}}, rules)
		if err != nil || out.Completed || short.Project == nil || short.Level != 1 {
			t.Fatalf("one short: err=%v outcome=%+v", err, out)
		}
		_, done, out, err := contribute(b, short, contributeRequest{Resources: map[string]int64{resourceWood: 1}}, rules)
		if err != nil || !out.Completed || done.Project != nil || done.Level != 2 {
			t.Fatalf("the last unit: err=%v outcome=%+v", err, out)
		}
	})

	t.Run("two donors whose gifts together exceed the target complete it once and pay only what was needed", func(t *testing.T) {
		a, rules := startedAlliance(t, "watchtower")
		first, _ := richBase(t)
		second, _ := richBase(t)
		gift := need*3/5 + 1
		b1, a1, o1, err := contribute(first, a, contributeRequest{Resources: map[string]int64{resourceWood: gift}}, rules)
		if err != nil || o1.Completed {
			t.Fatalf("first: err=%v %+v", err, o1)
		}
		b2, a2, o2, err := contribute(second, a1, contributeRequest{Resources: map[string]int64{resourceWood: gift}}, rules)
		if err != nil || !o2.Completed || a2.Level != 2 {
			t.Fatalf("second: err=%v %+v", err, o2)
		}
		spent := (first.Balances[resourceWood] - b1.Balances[resourceWood]) + (second.Balances[resourceWood] - b2.Balances[resourceWood])
		if spent != need {
			t.Fatalf("the two donors spent %d for a project that needed %d", spent, need)
		}
	})

	t.Run("a project needing two resources completes only when both are met", func(t *testing.T) {
		b, _ := richBase(t)
		a, rules := startedAlliance(t, "granary")
		food, wood := a.Project.Target[resourceFood], a.Project.Target[resourceWood]
		_, mid, out, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceFood: food}}, rules)
		if err != nil || out.Completed || mid.Project == nil {
			t.Fatalf("food only: err=%v %+v", err, out)
		}
		_, end, out, err := contribute(b, mid, contributeRequest{Resources: map[string]int64{resourceWood: wood}}, rules)
		if err != nil || !out.Completed || end.Project != nil {
			t.Fatalf("then wood: err=%v %+v", err, out)
		}
	})

	t.Run("a request with several resources is repeatable", func(t *testing.T) {
		b, _ := richBase(t)
		a, rules := startedAlliance(t, "granary")
		req := contributeRequest{Resources: map[string]int64{resourceFood: 7000, resourceWood: 3000}}
		_, a1, _, _ := contribute(b, a, req, rules)
		_, a2, _, _ := contribute(b, a, req, rules)
		if !reflect.DeepEqual(a1, a2) {
			t.Fatal("the same request gave two different results")
		}
	})

	rejections := []struct {
		name string
		do   func() (base, allianceRecord, error)
		want error
	}{
		{"no project in progress", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			_, na, _, err := contribute(b, newAlliance("g1", "leader"), contributeRequest{Resources: map[string]int64{resourceWood: 1}}, defaultTuning())
			return b, na, err
		}, errNoProject},
		{"nothing named", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			a, rules := startedAlliance(t, "watchtower")
			_, _, _, err := contribute(b, a, contributeRequest{}, rules)
			return b, a, err
		}, errNothingToGive},
		{"a zero amount", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			a, rules := startedAlliance(t, "watchtower")
			_, _, _, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: 0}}, rules)
			return b, a, err
		}, errNothingToGive},
		{"a negative amount", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			a, rules := startedAlliance(t, "watchtower")
			_, _, _, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: -5}}, rules)
			return b, a, err
		}, errNothingToGive},
		{"a resource the project does not need", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			a, rules := startedAlliance(t, "watchtower")
			_, _, _, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceFood: 5}}, rules)
			return b, a, err
		}, errNotNeeded},
		{"a resource whose need is already met", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			a, rules := startedAlliance(t, "granary")
			a.Project.Progress[resourceFood] = a.Project.Target[resourceFood]
			_, _, _, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceFood: 5}}, rules)
			return b, a, err
		}, errNothingNeeded},
		{"more than the player has", func() (base, allianceRecord, error) {
			b, _ := richBase(t)
			b.Balances[resourceWood] = 99
			a, rules := startedAlliance(t, "watchtower")
			_, _, _, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: 100}}, rules)
			return b, a, err
		}, errCannotAfford},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			if _, _, err := tc.do(); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("a rejected contribution leaves both the base and the alliance unchanged", func(t *testing.T) {
		b, _ := richBase(t)
		b.Balances[resourceWood] = 5
		a, rules := startedAlliance(t, "watchtower")
		bb, ba := cloneBase(b), cloneAlliance(a)
		nb, na, _, err := contribute(b, a, contributeRequest{Resources: map[string]int64{resourceWood: 100}}, rules)
		if err == nil || !reflect.DeepEqual(nb, bb) || !reflect.DeepEqual(na, ba) {
			t.Fatal("a rejection must change nothing")
		}
	})
}

func TestDefaultAllianceTuning(t *testing.T) {
	rules := defaultTuning()
	for _, act := range []string{actContribute, actStartProject, actKick, actPromote, actTransfer, actLaunchRally, actJoinRally} {
		if _, ok := rules.AllianceRoleLimit[act]; !ok {
			t.Errorf("no role limit for action %q: nobody could do it", act)
		}
	}
	resources := map[string]bool{}
	for _, r := range rules.Resources {
		resources[r] = true
	}
	seen := map[string]bool{}
	for _, p := range rules.AllianceProjects {
		if seen[p.ID] || p.ID == "" || p.Name == "" || len(p.Target) == 0 {
			t.Errorf("project %+v is empty or duplicated", p)
		}
		seen[p.ID] = true
		for res, amount := range p.Target {
			if !resources[res] || amount <= 0 {
				t.Errorf("project %q needs %d of %q", p.ID, amount, res)
			}
		}
	}
	if rules.AllianceMaxMembers < 2 {
		t.Error("an alliance must hold more than one player")
	}
}

// roster builds an alliance of a leader, an admin, and two members.
func roster(t *testing.T) (allianceRecord, tuning) {
	t.Helper()
	rules := defaultTuning()
	a := newAlliance("g1", "leader")
	a.Members = []string{"leader", "admin", "m1", "m2"}
	a.Admins = []string{"admin"}
	return a, rules
}

func TestRoleOf(t *testing.T) {
	a, _ := roster(t)
	for id, want := range map[string]struct {
		role int
		ok   bool
	}{"leader": {roleLeader, true}, "admin": {roleAdmin, true}, "m1": {roleMember, true}, "stranger": {0, false}} {
		if role, ok := roleOf(a, id); role != want.role || ok != want.ok {
			t.Errorf("roleOf(%q) = (%d, %v), want (%d, %v)", id, role, ok, want.role, want.ok)
		}
	}
	// An admin entry for someone who is not on the roster is not a member.
	a.Admins = append(a.Admins, "ghost")
	if _, ok := roleOf(a, "ghost"); ok {
		t.Fatal("a name in the admin list who is not on the roster must not count as a member")
	}
}

func TestRequireRole(t *testing.T) {
	a, rules := roster(t)
	for _, tc := range []struct {
		user, action string
		want         error
	}{
		{"m1", actContribute, nil},
		{"m1", actStartProject, errNoPermission},
		{"admin", actStartProject, nil},
		{"admin", actPromote, errNoPermission},
		{"leader", actTransfer, nil},
		{"stranger", actContribute, errNotAMember},
	} {
		if _, err := requireRole(a, tc.user, tc.action, rules); !errors.Is(err, tc.want) {
			t.Errorf("requireRole(%s, %s) = %v, want %v", tc.user, tc.action, err, tc.want)
		}
	}
}

func TestJoinRoster(t *testing.T) {
	a, rules := roster(t)

	t.Run("adds a new member and bumps the revision", func(t *testing.T) {
		next, changed, err := joinRoster(a, "new", 1000, rules)
		if err != nil || !changed || !contains(next.Members, "new") || next.Revision != a.Revision+1 || contains(a.Members, "new") {
			t.Fatalf("err=%v changed=%v members=%v", err, changed, next.Members)
		}
	})
	t.Run("joining again is a no-op, not an error, so a repeated join completes", func(t *testing.T) {
		next, changed, err := joinRoster(a, "m1", 1000, rules)
		if err != nil || changed || !reflect.DeepEqual(next, a) {
			t.Fatalf("err=%v changed=%v", err, changed)
		}
	})
	t.Run("a removed player cannot rejoin until the bar expires, to the second", func(t *testing.T) {
		barredA := cloneAlliance(a)
		barredA.Barred = []barred{{UserID: "out", UntilUnix: 5000}}
		if _, _, err := joinRoster(barredA, "out", 4999, rules); !errors.Is(err, errBarred) {
			t.Fatalf("one second before the bar ends: %v", err)
		}
		next, changed, err := joinRoster(barredA, "out", 5000, rules)
		if err != nil || !changed || !contains(next.Members, "out") {
			t.Fatalf("at the second the bar ends: err=%v", err)
		}
		if len(next.Barred) != 0 {
			t.Fatalf("an expired bar must be pruned: %v", next.Barred)
		}
	})
	t.Run("a full alliance takes no one, and the last place goes to exactly one", func(t *testing.T) {
		full := cloneAlliance(a)
		full.Members = make([]string, rules.AllianceMaxMembers)
		for i := range full.Members {
			full.Members[i] = "p" + string(rune('A'+i%26)) + string(rune('a'+i/26))
		}
		if _, _, err := joinRoster(full, "late", 1000, rules); !errors.Is(err, errAllianceFull) {
			t.Fatalf("a full alliance: %v", err)
		}
		// One place left. Two players try; both start from the same record, so both compute a
		// write of the same version: only one commit can succeed, and the other re-reads a full
		// alliance. Here that means: after the first, the second is refused.
		oneLeft := cloneAlliance(full)
		oneLeft.Members = oneLeft.Members[:len(oneLeft.Members)-1]
		first, _, err := joinRoster(oneLeft, "x", 1000, rules)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := joinRoster(first, "y", 1000, rules); !errors.Is(err, errAllianceFull) {
			t.Fatalf("the second joiner must be refused: %v", err)
		}
	})
}

func TestLeaveRoster(t *testing.T) {
	a, _ := roster(t)
	t.Run("an admin leaves and loses the admin role", func(t *testing.T) {
		next, dissolved, err := leaveRoster(a, "admin")
		if err != nil || dissolved || contains(next.Members, "admin") || contains(next.Admins, "admin") || next.Revision != a.Revision+1 {
			t.Fatalf("err=%v dissolved=%v next=%+v", err, dissolved, next)
		}
	})
	t.Run("the leader cannot leave while others remain: they must transfer first", func(t *testing.T) {
		next, dissolved, err := leaveRoster(a, "leader")
		if !errors.Is(err, errLastLeader) || dissolved || !reflect.DeepEqual(next, a) {
			t.Fatalf("err=%v dissolved=%v", err, dissolved)
		}
	})
	t.Run("a leader alone dissolves the alliance", func(t *testing.T) {
		alone := newAlliance("g1", "leader")
		if _, dissolved, err := leaveRoster(alone, "leader"); err != nil || !dissolved {
			t.Fatalf("err=%v dissolved=%v", err, dissolved)
		}
	})
	t.Run("a stranger cannot leave", func(t *testing.T) {
		if _, _, err := leaveRoster(a, "stranger"); !errors.Is(err, errNotAMember) {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestKickFromRoster(t *testing.T) {
	a, rules := roster(t)
	const now = 10_000

	t.Run("the leader removes a member, who is barred for the cooldown", func(t *testing.T) {
		next, err := kickFromRoster(a, "leader", "m1", now, rules)
		if err != nil || contains(next.Members, "m1") || next.Revision != a.Revision+1 {
			t.Fatalf("err=%v members=%v", err, next.Members)
		}
		if len(next.Barred) != 1 || next.Barred[0] != (barred{UserID: "m1", UntilUnix: now + rules.AllianceRejoinCooldownSeconds}) {
			t.Fatalf("barred = %+v", next.Barred)
		}
		if _, _, err := joinRoster(next, "m1", now+1, rules); !errors.Is(err, errBarred) {
			t.Fatalf("the removed player rejoined at once: %v: removal would be undone by joining again", err)
		}
	})
	t.Run("the leader may remove an admin, an admin only a plain member", func(t *testing.T) {
		if _, err := kickFromRoster(a, "leader", "admin", now, rules); err != nil {
			t.Fatalf("leader removing admin: %v", err)
		}
		if _, err := kickFromRoster(a, "admin", "m1", now, rules); err != nil {
			t.Fatalf("admin removing member: %v", err)
		}
	})
	t.Run("nobody removes someone of equal or higher rank, or themselves", func(t *testing.T) {
		b := cloneAlliance(a)
		b.Admins = []string{"admin", "m2"}
		for _, tc := range []struct{ by, target string }{
			{"admin", "leader"}, {"admin", "m2"}, {"m1", "m2"}, {"m1", "leader"}, {"leader", "leader"}, {"admin", "admin"},
		} {
			next, err := kickFromRoster(b, tc.by, tc.target, now, rules)
			if !errors.Is(err, errCannotKick) || !reflect.DeepEqual(next, b) {
				t.Errorf("%s removing %s: err = %v", tc.by, tc.target, err)
			}
		}
	})
	t.Run("strangers on either side are rejected", func(t *testing.T) {
		if _, err := kickFromRoster(a, "stranger", "m1", now, rules); !errors.Is(err, errNotAMember) {
			t.Fatalf("a stranger removing: %v", err)
		}
		if _, err := kickFromRoster(a, "leader", "stranger", now, rules); !errors.Is(err, errNotAMember) {
			t.Fatalf("removing a stranger: %v", err)
		}
	})
	t.Run("expired bars are pruned when another is added", func(t *testing.T) {
		b := cloneAlliance(a)
		b.Barred = []barred{{UserID: "old", UntilUnix: now - 1}, {UserID: "live", UntilUnix: now + 5}}
		next, _ := kickFromRoster(b, "leader", "m1", now, rules)
		ids := map[string]bool{}
		for _, bar := range next.Barred {
			ids[bar.UserID] = true
		}
		if ids["old"] || !ids["live"] || !ids["m1"] {
			t.Fatalf("barred = %+v", next.Barred)
		}
	})
}

// The reviewer's double-promotion race: two requests to promote the same member. Now both are
// changes to one record, so however they interleave the result is one admin.
func TestPromotionIsIdempotent(t *testing.T) {
	a, _ := roster(t)
	once, changed, err := promoteAdmin(a, "m1")
	if err != nil || !changed || !contains(once.Admins, "m1") {
		t.Fatalf("first: err=%v changed=%v", err, changed)
	}
	twice, changed, err := promoteAdmin(once, "m1")
	if err != nil || changed || !reflect.DeepEqual(twice, once) {
		t.Fatalf("second promotion must change nothing: err=%v changed=%v", err, changed)
	}
	count := 0
	for _, id := range twice.Admins {
		if id == "m1" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("m1 is listed as admin %d times", count)
	}
	if _, changed, _ := promoteAdmin(a, "leader"); changed {
		t.Fatal("the leader is not made an admin")
	}
	if _, _, err := promoteAdmin(a, "stranger"); !errors.Is(err, errNotAMember) {
		t.Fatalf("promoting a stranger: %v", err)
	}
	if len(a.Admins) != 1 {
		t.Fatal("promoteAdmin modified its input")
	}
}

func TestDemoteAdmin(t *testing.T) {
	a, _ := roster(t)
	next, changed, err := demoteAdmin(a, "admin")
	if err != nil || !changed || contains(next.Admins, "admin") || !contains(next.Members, "admin") {
		t.Fatalf("err=%v changed=%v next=%+v", err, changed, next)
	}
	if _, changed, _ := demoteAdmin(a, "m1"); changed {
		t.Fatal("demoting a plain member changes nothing")
	}
	if _, _, err := demoteAdmin(a, "stranger"); !errors.Is(err, errNotAMember) {
		t.Fatalf("err=%v", err)
	}
}

func TestTransferLeader(t *testing.T) {
	a, _ := roster(t)
	next, err := transferLeader(a, "leader", "admin")
	if err != nil || next.Leader != "admin" || contains(next.Admins, "admin") || !contains(next.Admins, "leader") || next.Revision != a.Revision+1 {
		t.Fatalf("err=%v next=%+v: the new leader must not stay listed as an admin, and the old one becomes an admin", err, next)
	}
	if role, _ := roleOf(next, "leader"); role != roleAdmin {
		t.Fatalf("the old leader's role is %d, want admin", role)
	}
	for _, tc := range []struct {
		from, to string
		want     error
	}{{"admin", "m1", errNotLeader}, {"m1", "m2", errNotLeader}, {"leader", "leader", errBadRole}, {"leader", "stranger", errBadRole}} {
		same, err := transferLeader(a, tc.from, tc.to)
		if !errors.Is(err, tc.want) || !reflect.DeepEqual(same, a) {
			t.Errorf("%s -> %s: err = %v, want %v", tc.from, tc.to, err, tc.want)
		}
	}
	// And the old leader can now leave, because leadership is no longer theirs.
	if _, dissolved, err := leaveRoster(next, "leader"); err != nil || dissolved {
		t.Fatalf("the old leader leaving: err=%v dissolved=%v", err, dissolved)
	}
}

func TestViewFor(t *testing.T) {
	a, _ := roster(t)
	v, err := viewFor(a, "admin")
	if err != nil || v.MyRole != "admin" || v.Leader != "leader" || len(v.Members) != 4 || v.AllianceID != "g1" {
		t.Fatalf("view = %+v err=%v", v, err)
	}
	if _, err := viewFor(a, "stranger"); !errors.Is(err, errNotAMember) {
		t.Fatalf("a stranger must not see the roster: %v", err)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "barred") || strings.Contains(string(raw), "until") {
		t.Fatalf("the view leaks the rejoin bars: %s", raw)
	}
	v.Members[0] = "tampered"
	if a.Members[0] == "tampered" {
		t.Fatal("the view shares storage with the record")
	}
}
