package survival

import (
	"strings"
	"testing"
	"time"

	"github.com/knustx/nakama-project-template/internal/duework"
	"github.com/knustx/nakama-project-template/internal/receipt"
)

// Nakama cannot write a storage key longer than 128 bytes. A key that is too long is not
// rejected when the code is written or tested with short IDs: it fails in production, with real
// UUIDs, and a due-work item that cannot be written is retried for ever. So every key the code
// derives is built here from the worst inputs the API allows (a UUID for every user and group,
// and request IDs at their 64-character maximum) and measured.
const maxStorageKey = 128

func TestEveryDerivedStorageKeyFitsTheLimit(t *testing.T) {
	const uuid = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	reqID := strings.Repeat("r", receipt.MaxRequestIDLen)
	if !receipt.ValidRequestID(reqID) {
		t.Fatal("the longest request ID must be a valid one, or this test measures nothing")
	}
	now := time.Unix(1_000_000, 0)
	longest := func(name, key string) {
		t.Helper()
		if len(key) > maxStorageKey {
			t.Errorf("%s is %d bytes, over the %d limit: %q", name, len(key), maxStorageKey, key)
		} else {
			t.Logf("%-34s %3d bytes", name, len(key))
		}
	}

	// Due work that moves an expedition: its ID is a request ID, and its revision can climb a few
	// digits over a long march with recalls.
	exp := expedition{ID: reqID, Revision: 999999, ArriveUnix: 1, HomeUnix: 2}
	for name, schedule := range map[string]func() (string, error){
		"expedition_arrive": func() (string, error) { w, err := scheduleArrive(uuid, exp, now, 1); return w.Key, err },
		"expedition_return": func() (string, error) { w, err := scheduleReturn(uuid, exp, now); return w.Key, err },
		"expedition_attack": func() (string, error) {
			e := exp
			e.Kind = expAttack
			w, err := scheduleArrive(uuid, e, now, 1)
			return w.Key, err
		},
	} {
		key, err := schedule()
		if err != nil {
			t.Fatal(err)
		}
		longest("due work "+name, key)
	}

	// A rally's members each have their party returned with the rally's ID as the expedition ID.
	rallyExp := expedition{ID: rallyIDFor(uuid, reqID), Revision: 999999}
	w, err := scheduleReturn(uuid, rallyExp, now)
	if err != nil {
		t.Fatal(err)
	}
	longest("due work return of a rally member", w.Key)
	r := rally{ID: rallyIDFor(uuid, reqID), LeaderID: uuid, TargetUserID: uuid, JoinDeadlineUnix: 5}
	rw, err := scheduleRally(uuid, r, now, 1)
	if err != nil {
		t.Fatal(err)
	}
	longest("due work rally_launch", rw.Key)
	recordW, err := rallyWrite(r, "*")
	if err != nil {
		t.Fatal(err)
	}
	longest("the rally record", recordW.Key)

	// An encounter's ID is the user and the expedition, and the timeout is keyed by it.
	enc := encounterID(uuid, reqID)
	longest("the encounter record", enc)
	tw, err := duework.Schedule(dueKindEncounter, []string{enc}, now, 1, duePayload{})
	if err != nil {
		t.Fatal(err)
	}
	longest("due work encounter_timeout", tw.Key)

	// The map's records.
	longest("a march marker", markerKey(markerMarch, uuid, reqID))
	longest("a base marker", markerKey(markerBase, uuid, ""))
	longest("a tile", tileKey(99, 99))
	longest("the alliance record", uuid)
	mw, err := scheduleMirror(uuid, &allianceRecord{Revision: 999999999}, now)
	if err != nil {
		t.Fatal(err)
	}
	longest("due work alliance_mirror", mw.Key)
	longest("a receipt", reqID)
	longest("the base", worldID)
}
