package survival

import (
	"reflect"
	"testing"
	"time"
)

func TestMirrorPlan(t *testing.T) {
	rec := func(leader string, members ...string) *allianceRecord {
		return &allianceRecord{GroupID: "g", Leader: leader, Members: members, Revision: 3}
	}
	cases := []struct {
		name  string
		rec   *allianceRecord
		seats []groupSeat
		want  []mirrorStep
	}{
		{"in line: nothing to do", rec("a", "a", "b"), []groupSeat{{"a", 0}, {"b", 2}}, nil},
		{"a member missing from the group joins", rec("a", "a", "b"), []groupSeat{{"a", 0}}, []mirrorStep{{"join", "b"}}},
		{"someone the record does not list is removed", rec("a", "a"), []groupSeat{{"a", 0}, {"x", 2}}, []mirrorStep{{"kick", "x"}}},
		{"a join request nobody approved is removed too", rec("a", "a"), []groupSeat{{"a", 0}, {"x", 3}}, []mirrorStep{{"kick", "x"}}},
		{"the new leader is raised through two states, before the old one is removed",
			rec("b", "b"), []groupSeat{{"a", 0}, {"b", 2}},
			[]mirrorStep{{"promote", "b"}, {"promote", "b"}, {"kick", "a"}}},
		{"an admin needs one promotion", rec("b", "a", "b"), []groupSeat{{"a", 0}, {"b", 1}}, []mirrorStep{{"promote", "b"}}},
		{"a leader who has not joined yet joins, then is raised, in that order",
			rec("b", "a", "b"), []groupSeat{{"a", 0}},
			[]mirrorStep{{"join", "b"}, {"promote", "b"}, {"promote", "b"}}},
		{"a dissolved alliance deletes its group", nil, []groupSeat{{"a", 0}}, []mirrorStep{{"delete", ""}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := mirrorPlan(c.rec, c.seats)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("plan = %v, want %v", got, c.want)
			}
		})
	}
}

// Running the plan twice in a row changes nothing the second time: applying a plan moves the
// group to the record, and the record has not changed. This is what lets a retried or delayed
// item do no harm.
func TestMirrorPlanIsIdempotent(t *testing.T) {
	rec := &allianceRecord{GroupID: "g", Leader: "c", Members: []string{"a", "c", "d"}}
	seats := []groupSeat{{"a", 0}, {"b", 2}, {"c", 2}}
	apply := func(seats []groupSeat, steps []mirrorStep) []groupSeat {
		for _, s := range steps {
			switch s.Action {
			case "join":
				seats = append(seats, groupSeat{s.UserID, groupMember})
			case "promote":
				for i := range seats {
					if seats[i].UserID == s.UserID && seats[i].State > 0 {
						seats[i].State--
					}
				}
			case "kick":
				var kept []groupSeat
				for _, x := range seats {
					if x.UserID != s.UserID {
						kept = append(kept, x)
					}
				}
				seats = kept
			}
		}
		return seats
	}
	seats = apply(seats, mirrorPlan(rec, seats))
	if again := mirrorPlan(rec, seats); len(again) != 0 {
		t.Fatalf("a second pass still has work: %v", again)
	}
	var leaderState = -1
	for _, s := range seats {
		if s.UserID == "c" {
			leaderState = s.State
		}
	}
	if leaderState != groupSuperadmin || len(seats) != 3 {
		t.Fatalf("the group did not reach the record: %v", seats)
	}
}

func TestMirrorKeysAreOnePerRevisionAndOneForDissolve(t *testing.T) {
	a, b := &allianceRecord{Revision: 4}, &allianceRecord{Revision: 5}
	if reflect.DeepEqual(mirrorKey("g", a), mirrorKey("g", b)) {
		t.Fatal("two revisions share a key, so the second item would be refused as a duplicate")
	}
	if reflect.DeepEqual(mirrorKey("g", a), mirrorKey("g", nil)) {
		t.Fatal("a dissolve shares a key with a revision")
	}
	w, err := scheduleMirror("ffffffff-ffff-ffff-ffff-ffffffffffff", a, time.Unix(1, 0))
	if err != nil || w.Version != "*" || w.PermissionRead != 0 || w.PermissionWrite != 0 {
		t.Fatalf("scheduleMirror = %+v, %v", w, err)
	}
}
