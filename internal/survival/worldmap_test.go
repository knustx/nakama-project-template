package survival

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

func TestRegions(t *testing.T) {
	rules := defaultTuning() // a 10x10 map in regions of 5
	for _, tc := range []struct{ x, y, rx, ry int }{{0, 0, 0, 0}, {4, 4, 0, 0}, {5, 4, 1, 0}, {4, 5, 0, 1}, {9, 9, 1, 1}} {
		if rx, ry := regionOf(tc.x, tc.y, rules); rx != tc.rx || ry != tc.ry {
			t.Errorf("regionOf(%d,%d) = (%d,%d), want (%d,%d)", tc.x, tc.y, rx, ry, tc.rx, tc.ry)
		}
	}
	if regionCount(rules) != 2 {
		t.Fatalf("regionCount = %d", regionCount(rules))
	}
	rules.RegionSize = 4 // a map that does not divide evenly: the last region is smaller
	if regionCount(rules) != 3 {
		t.Fatalf("regionCount for regions of 4 = %d, want 3", regionCount(rules))
	}
	if rx, ry := regionOf(9, 9, rules); rx != 2 || ry != 2 || !validRegion(2, 2, rules) {
		t.Fatalf("the far corner is in region (%d,%d)", rx, ry)
	}
	for _, c := range [][2]int{{-1, 0}, {0, -1}, {3, 0}, {0, 3}} {
		if validRegion(c[0], c[1], rules) {
			t.Errorf("region %v is off the map", c)
		}
	}
	if regionLabel(1, 2) == regionLabel(2, 1) || !strings.Contains(regionLabel(1, 2), worldID) {
		t.Fatalf("labels must be distinct per region and include the world: %q", regionLabel(1, 2))
	}
}

func TestMarkerBuilders(t *testing.T) {
	rules := defaultTuning()
	b, _ := freshBase(t)
	b.X, b.Y, b.AllianceID = 7, 2, "g1"

	m := baseMarker("u1", b, rules)
	if m.Kind != markerBase || m.OwnerID != "u1" || m.X != 7 || m.Y != 2 || m.RX != 1 || m.RY != 0 || m.AllianceID != "g1" || m.ID != "base:u1" {
		t.Fatalf("base marker = %+v", m)
	}

	exp := expedition{ID: "e9", X: 1, Y: 8, ArriveUnix: 12345}
	mm := marchMarker("u1", b, exp, rules)
	if mm.Kind != markerMarch || mm.X != 1 || mm.Y != 8 || mm.FromX != 7 || mm.FromY != 2 || mm.ArriveUnix != 12345 || mm.RX != 0 || mm.RY != 1 || mm.ID != "march:u1:e9" {
		t.Fatalf("march marker = %+v", mm)
	}
	if markerKey(markerMarch, "u1", "a") == markerKey(markerMarch, "u1", "b") || markerKey(markerBase, "u1", "") == markerKey(markerMarch, "u1", "") {
		t.Fatal("marker keys must be distinct")
	}

	// The index depends on these exact field names.
	raw, _ := json.Marshal(mm)
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	for _, name := range []string{"rx", "ry", "kind"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("marker JSON has no %q field, which the storage index queries", name)
		}
	}
}

func TestCanSeeMarker(t *testing.T) {
	rules := defaultTuning()
	r := rules.VisibilityRadius
	me := viewer{UserID: "me", AllianceID: "g1", X: 5, Y: 5}
	stranger := func(x, y int) marker { return marker{Kind: markerBase, OwnerID: "them", X: x, Y: y} }

	tests := []struct {
		name string
		v    viewer
		m    marker
		want bool
	}{
		{"your own, however far", me, marker{OwnerID: "me", X: 9, Y: 9}, true},
		{"an ally's, however far", me, marker{OwnerID: "friend", AllianceID: "g1", X: 0, Y: 0}, true},
		{"a stranger exactly at the radius", me, stranger(5+r, 5), true},
		{"a stranger one tile beyond the radius", me, stranger(5+r+1, 5), false},
		{"the radius counts rows and columns together", me, stranger(5+r/2+1, 5+r/2+1), r/2+1+r/2+1 <= r},
		{"a stranger at your own tile", me, stranger(5, 5), true},
		{"another alliance's marker is a stranger's", me, marker{OwnerID: "them", AllianceID: "g2", X: 0, Y: 0}, false},
		{"two players with NO alliance are not allies", viewer{UserID: "me", X: 0, Y: 0}, marker{OwnerID: "them", X: 9, Y: 9}, false},
		{"a march seen by its destination", me, marker{Kind: markerMarch, OwnerID: "them", X: 5, Y: 5 + r, FromX: 0, FromY: 0}, true},
		{"a march seen by its origin", me, marker{Kind: markerMarch, OwnerID: "them", X: 0, Y: 0, FromX: 5 + r, FromY: 5}, true},
		{"a march whose both ends are out of sight", me, marker{Kind: markerMarch, OwnerID: "them", X: 0, Y: 0, FromX: 5 + r + 1, FromY: 5}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := canSeeMarker(tc.v, tc.m, rules); got != tc.want {
				t.Fatalf("canSeeMarker = %v, want %v", got, tc.want)
			}
		})
	}

	if !canSeeTile(me, 5+r, 5, rules) || canSeeTile(me, 5+r+1, 5, rules) || canSeeTile(me, 5, 5-r-1, rules) {
		t.Fatal("tile visibility boundary is wrong")
	}
}

func TestBuildRegion(t *testing.T) {
	rules := defaultTuning()
	me := viewer{UserID: "me", AllianceID: "g1", X: 2, Y: 2}

	t.Run("shows only the tiles in the region that are within sight, and clips at the map edge", func(t *testing.T) {
		got := buildRegion(me, 0, 0, nil, nil, 100, rules)
		for _, tv := range got.Tiles {
			if tv.X < 0 || tv.X >= 5 || tv.Y < 0 || tv.Y >= 5 || tilesApart(2, 2, tv.X, tv.Y) > rules.VisibilityRadius {
				t.Fatalf("tile %+v is outside the region or out of sight", tv)
			}
		}
		if len(got.Tiles) != 25 {
			t.Fatalf("a viewer in the middle of region (0,0) sees %d of its 25 tiles", len(got.Tiles))
		}
		far := buildRegion(viewer{UserID: "me", X: 0, Y: 0}, 1, 1, nil, nil, 100, rules)
		for _, tv := range far.Tiles {
			if tilesApart(0, 0, tv.X, tv.Y) > rules.VisibilityRadius {
				t.Fatalf("tile %+v is beyond sight", tv)
			}
		}
		edge := buildRegion(viewer{UserID: "me", X: 9, Y: 9}, 1, 1, nil, nil, 100, rules)
		if len(edge.Tiles) == 0 || len(edge.Tiles) > 25 {
			t.Fatalf("edge region has %d tiles", len(edge.Tiles))
		}
	})

	t.Run("a region of an uneven map is clipped to the map", func(t *testing.T) {
		r := rules
		r.RegionSize = 4
		r.VisibilityRadius = 100
		got := buildRegion(viewer{UserID: "me", X: 9, Y: 9}, 2, 2, nil, nil, 100, r)
		if len(got.Tiles) != 4 { // tiles 8..9 by 8..9
			t.Fatalf("the last region of a 10-wide map in fours has %d tiles, want 4", len(got.Tiles))
		}
	})

	t.Run("a stored tile shows its stock, an unvisited one its starting stock", func(t *testing.T) {
		stored := map[[2]int]tile{{1, 1}: {X: 1, Y: 1, Resource: resourceWood, Stock: 4242}}
		got := buildRegion(me, 0, 0, stored, nil, 100, rules)
		for _, tv := range got.Tiles {
			switch {
			case tv.X == 1 && tv.Y == 1 && (tv.Stock != 4242 || tv.Resource != resourceWood):
				t.Fatalf("stored tile = %+v", tv)
			case (tv.X != 1 || tv.Y != 1) && tv.Stock != rules.TileStock:
				t.Fatalf("unvisited tile %+v is not at its starting stock", tv)
			}
		}
	})

	t.Run("a guardian is shown by type and tier, and is down until its time is up", func(t *testing.T) {
		stored := map[[2]int]tile{{2, 2}: {X: 2, Y: 2, Resource: resourceFood, Stock: 1, GuardianDownUntilUnix: 150}}
		enemy, _ := guardianFor(2, 2, rules)
		down := buildRegion(me, 0, 0, stored, nil, 149, rules)
		up := buildRegion(me, 0, 0, stored, nil, 150, rules)
		find := func(r regionView) tileView {
			for _, tv := range r.Tiles {
				if tv.X == 2 && tv.Y == 2 {
					return tv
				}
			}
			t.Fatal("tile (2,2) missing")
			return tileView{}
		}
		if g := find(down); g.GuardianType != enemy.Type || g.GuardianTier != enemy.Tier || !g.GuardianIsDown {
			t.Fatalf("one second before it returns: %+v", g)
		}
		if g := find(up); g.GuardianIsDown {
			t.Fatalf("at the second it returns the guardian is up: %+v", g)
		}
		if g := find(buildRegion(me, 0, 0, nil, nil, 0, rules)); g.GuardianType != enemy.Type {
			t.Fatalf("an unvisited guarded tile still shows its guardian: %+v", g)
		}
		for _, tv := range buildRegion(me, 0, 0, nil, nil, 0, rules).Tiles {
			if _, guarded := guardianFor(tv.X, tv.Y, rules); !guarded && (tv.GuardianType != "" || tv.GuardianTier != 0) {
				t.Fatalf("an unguarded tile shows a guardian: %+v", tv)
			}
		}
	})

	t.Run("markers are filtered by visibility and flagged mine or ally", func(t *testing.T) {
		markers := []marker{
			{Kind: markerBase, OwnerID: "me", X: 2, Y: 2},
			{Kind: markerBase, OwnerID: "ally", AllianceID: "g1", X: 9, Y: 9},
			{Kind: markerBase, OwnerID: "near", X: 4, Y: 4},
			{Kind: markerBase, OwnerID: "far", X: 9, Y: 9},
			{Kind: markerMarch, OwnerID: "near", X: 3, Y: 3, FromX: 4, FromY: 4, ArriveUnix: 500},
		}
		got := buildRegion(me, 0, 0, nil, markers, 100, rules)
		owners := map[string]markerView{}
		for _, m := range got.Markers {
			owners[m.OwnerID+"/"+m.Kind] = m
		}
		if len(got.Markers) != 4 {
			t.Fatalf("saw %d markers, want 4 (mine, ally, near, near's march)", len(got.Markers))
		}
		if _, ok := owners["far/base"]; ok {
			t.Fatal("a stranger beyond sight must not be shown")
		}
		if !owners["me/base"].Mine || owners["me/base"].Ally || !owners["ally/base"].Ally || owners["ally/base"].Mine || owners["near/base"].Mine || owners["near/base"].Ally {
			t.Fatalf("flags wrong: %+v", owners)
		}
		if owners["near/march"].ArriveUnix != 500 || owners["near/march"].FromX != 4 {
			t.Fatalf("march view = %+v", owners["near/march"])
		}
	})

	t.Run("without an alliance, nobody is flagged an ally, not even other players with none", func(t *testing.T) {
		loner := viewer{UserID: "me", X: 2, Y: 2}
		got := buildRegion(loner, 0, 0, nil, []marker{
			{Kind: markerBase, OwnerID: "me", X: 2, Y: 2},
			{Kind: markerBase, OwnerID: "stranger", X: 3, Y: 3},
		}, 100, rules)
		if len(got.Markers) != 2 {
			t.Fatalf("saw %d markers", len(got.Markers))
		}
		for _, m := range got.Markers {
			if m.Ally {
				t.Fatalf("%+v: two players who both have no alliance are not allies", m)
			}
		}
	})

	t.Run("the order never depends on the order the markers were read in", func(t *testing.T) {
		markers := []marker{
			{Kind: markerBase, OwnerID: "b", X: 3, Y: 3}, {Kind: markerBase, OwnerID: "a", X: 4, Y: 4},
			{Kind: markerMarch, OwnerID: "a", X: 3, Y: 3, ArriveUnix: 9}, {Kind: markerBase, OwnerID: "a", X: 3, Y: 4},
		}
		want := buildRegion(me, 0, 0, nil, markers, 100, rules)
		reversed := make([]marker, len(markers))
		for i, m := range markers {
			reversed[len(markers)-1-i] = m
		}
		if got := buildRegion(me, 0, 0, nil, reversed, 100, rules); !reflect.DeepEqual(got, want) {
			t.Fatalf("a different input order gave a different view:\n%+v\n%+v", got, want)
		}
	})

	t.Run("an empty region is empty lists, not null", func(t *testing.T) {
		raw, _ := json.Marshal(buildRegion(viewer{UserID: "me", X: 0, Y: 0}, 1, 1, nil, nil, 1, func() tuning { r := rules; r.VisibilityRadius = 0; return r }()))
		if !strings.Contains(string(raw), `"tiles":[]`) || !strings.Contains(string(raw), `"markers":[]`) {
			t.Fatalf("json = %s", raw)
		}
	})
}

// This is the privacy contract. These are the only fields another player is ever shown.
// Adding a field to markerView or tileView fails this test, so it cannot happen without
// someone deciding that it is safe to show.
func TestWhatOtherPlayersAreShown(t *testing.T) {
	jsonFields := func(v any) []string {
		var names []string
		ty := reflect.TypeOf(v)
		for i := 0; i < ty.NumField(); i++ {
			names = append(names, strings.Split(ty.Field(i).Tag.Get("json"), ",")[0])
		}
		sort.Strings(names)
		return names
	}
	for _, tc := range []struct {
		name string
		got  []string
		want []string
	}{
		{"marker", jsonFields(markerView{}), []string{"arrive_unix", "ally", "from_x", "from_y", "kind", "mine", "owner_id", "x", "y"}},
		{"tile", jsonFields(tileView{}), []string{"guardian_down", "guardian_tier", "guardian_type", "resource", "stock", "x", "y"}},
		{"region", jsonFields(regionView{}), []string{"as_of_unix", "markers", "rx", "ry", "tiles"}},
	} {
		sort.Strings(tc.want)
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s view fields = %v, want exactly %v", tc.name, tc.got, tc.want)
		}
	}

	// And none of what a view is built from leaks into it: a full marker for a march carries
	// an owner, an alliance, and an index region, and the view must not echo the others.
	m := marker{ID: "march:u:secret-exp", Kind: markerMarch, OwnerID: "them", AllianceID: "g9", X: 3, Y: 3, ArriveUnix: 5, RX: 0, RY: 0}
	raw, _ := json.Marshal(buildRegion(viewer{UserID: "me", X: 3, Y: 3}, 0, 0, nil, []marker{m}, 1, defaultTuning()))
	for _, secret := range []string{"secret-exp", "g9", "alliance", `"id"`} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the view leaks %q: %s", secret, raw)
		}
	}
}

func TestRegionQuery(t *testing.T) {
	q := regionQuery(2, 7)
	for _, want := range []string{"value.rx:>=2", "value.rx:<=2", "value.ry:>=7", "value.ry:<=7"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q lacks %q", q, want)
		}
	}
	if strings.Contains(q, "(") {
		t.Error("the index query syntax has no grouping, so the query must be flat")
	}
}

func TestRegionInSight(t *testing.T) {
	rules := defaultTuning() // a 10x10 map in regions of 5, sight 6
	rules.VisibilityRadius = 6
	v := func(x, y int) viewer { return viewer{UserID: "me", X: x, Y: y} }
	tests := []struct {
		name   string
		v      viewer
		rx, ry int
		want   bool
	}{
		{"the region you stand in", v(2, 2), 0, 0, true},
		{"a neighbour whose nearest tile is 5 away", v(0, 0), 0, 1, true},
		{"the nearest tile exactly at the radius", v(0, 0), 1, 0, true}, // (5,0) is 5 away: inside
		{"a diagonal region whose nearest tile is 10 away", v(0, 0), 1, 1, false},
		{"one tile beyond the radius", v(0, 4), 1, 1, true}, // (5,5) is 6 away
		{"two tiles beyond", v(0, 3), 1, 1, false},          // (5,5) is 7 away
		{"the far corner from the far corner", v(9, 9), 1, 1, true},
		{"the far corner from the origin", v(9, 9), 0, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := regionInSight(tc.v, tc.rx, tc.ry, rules); got != tc.want {
				t.Fatalf("regionInSight = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("it agrees with the tiles a viewer can actually see", func(t *testing.T) {
		for x := 0; x < rules.MapSize; x++ {
			for y := 0; y < rules.MapSize; y++ {
				viewerHere := v(x, y)
				for rx := 0; rx < regionCount(rules); rx++ {
					for ry := 0; ry < regionCount(rules); ry++ {
						anyTile := len(buildRegion(viewerHere, rx, ry, nil, nil, 0, rules).Tiles) > 0
						if got := regionInSight(viewerHere, rx, ry, rules); got != anyTile {
							t.Fatalf("viewer (%d,%d) region (%d,%d): regionInSight=%v but %d tiles are visible", x, y, rx, ry, got, len(buildRegion(viewerHere, rx, ry, nil, nil, 0, rules).Tiles))
						}
					}
				}
			}
		}
	})

	t.Run("an uneven map's last region is measured to its real edge", func(t *testing.T) {
		r := rules
		r.RegionSize, r.VisibilityRadius = 4, 1
		// The last region covers tiles 8..9: a viewer at (7,9) is one tile from it.
		if !regionInSight(v(7, 9), 2, 2, r) || regionInSight(v(6, 9), 2, 2, r) {
			t.Fatal("the last region of an uneven map must be measured from its first real tile")
		}
	})
}

func TestUseScanOnlyDuringWarmup(t *testing.T) {
	started := time.Unix(1_000_000, 0)
	if !useScan(started, started) || !useScan(started.Add(indexWarmup-time.Second), started) {
		t.Fatal("the index may still be loading: scan")
	}
	if useScan(started.Add(indexWarmup), started) || useScan(started.Add(time.Hour), started) {
		t.Fatal("after the warm-up the index is used, so empty regions cannot force scans")
	}
}

func TestOwnerMarkerWrites(t *testing.T) {
	rules := defaultTuning()
	b, _ := freshBase(t)
	b.X, b.Y, b.AllianceID = 3, 4, "g1"
	b.Expeditions = []expedition{
		{ID: "gather", Kind: expGather, X: 1, Y: 1, Phase: phaseMarching},
		{ID: "hit", Kind: expAttack, X: 8, Y: 8, Phase: phaseReturning},
		{ID: "rally", Kind: expRally, X: 6, Y: 6, Phase: phaseMustering},
		{ID: "legacy", X: 2, Y: 2, Phase: phaseMarching}, // saved before kinds existed
	}
	writes, err := ownerMarkerWrites("u1", b, rules)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]marker{}
	for _, w := range writes {
		var m marker
		if err := json.Unmarshal([]byte(w.Value), &m); err != nil {
			t.Fatal(err)
		}
		if w.Collection != markerCollection || w.UserID != "" || w.PermissionRead != 0 || w.PermissionWrite != 0 {
			t.Fatalf("a marker must be a system-owned, read-0 record: %+v", w)
		}
		keys[w.Key] = m
	}
	for _, want := range []string{"base:u1", "march:u1:gather", "march:u1:hit", "march:u1:legacy"} {
		m, ok := keys[want]
		if !ok {
			t.Errorf("no write for %q", want)
		} else if m.AllianceID != "g1" {
			t.Errorf("%q carries alliance %q: markers must be refreshed with the owner's current one", want, m.AllianceID)
		}
	}
	if _, ok := keys["march:u1:rally"]; ok {
		t.Error("a rally member's units are never in view and must have no marker")
	}
	if len(writes) != 4 {
		t.Errorf("%d writes, want 4", len(writes))
	}

	b.AllianceID = ""
	for _, w := range func() []*runtime.StorageWrite { w, _ := ownerMarkerWrites("u1", b, rules); return w }() {
		var m marker
		_ = json.Unmarshal([]byte(w.Value), &m)
		if m.AllianceID != "" {
			t.Errorf("%q still shows an alliance after leaving", w.Key)
		}
	}
}

// A player sees their allies' positions only after belonging for AllianceTrustSeconds. Without
// that, joining an open alliance would be a scouting tool: join, read every ally's base and
// marches, leave.
func TestAlliesAreShownOnlyAfterTheTrustPeriod(t *testing.T) {
	rules := defaultTuning()
	rules.AllianceTrustSeconds = 1000
	b, _ := freshBase(t)
	b.X, b.Y = 0, 0
	b.AllianceID, b.AllianceSinceUnix = "g1", 5000
	far := marker{OwnerID: "ally", AllianceID: "g1", Kind: markerBase, X: 40, Y: 40}

	cases := []struct {
		name    string
		now     int64
		visible bool
	}{
		{"just joined", 5000, false},
		{"one second before the period ends", 5999, false},
		{"exactly when it ends", 6000, true},
		{"long after", 90000, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := viewerOf("me", b, time.Unix(c.now, 0), rules)
			if got := canSeeMarker(v, far, rules); got != c.visible {
				t.Fatalf("an ally far away is visible = %v, want %v", got, c.visible)
			}
			if !c.visible && v.AllianceID != "" {
				t.Fatal("a newcomer's alliance must not count for what they may see")
			}
		})
	}

	t.Run("nobody in an alliance has an alliance", func(t *testing.T) {
		loner, _ := freshBase(t)
		if v := viewerOf("me", loner, time.Unix(9e9, 0), rules); v.AllianceID != "" {
			t.Fatal("a player with no alliance must not be given one")
		}
	})
	t.Run("a base from before the date was recorded counts as long-standing", func(t *testing.T) {
		old := b
		old.AllianceSinceUnix = 0
		if v := viewerOf("me", old, time.Unix(100_000, 0), rules); v.AllianceID != "g1" {
			t.Fatal("a member with no recorded join date must not be locked out")
		}
	})
	t.Run("zero shows allies at once", func(t *testing.T) {
		r := rules
		r.AllianceTrustSeconds = 0
		if v := viewerOf("me", b, time.Unix(5000, 0), r); v.AllianceID != "g1" {
			t.Fatal("with no trust period an ally is shown straight away")
		}
	})
	t.Run("leaving clears the date, so rejoining starts the wait again", func(t *testing.T) {
		left := leaveAlliance(b)
		if left.AllianceID != "" || left.AllianceSinceUnix != 0 {
			t.Fatalf("leave left %q since %d", left.AllianceID, left.AllianceSinceUnix)
		}
	})
}

func TestJoinedBaseDatesTheMembershipOnce(t *testing.T) {
	b, _ := freshBase(t)
	first := joinedBase(b, "g1", time.Unix(7000, 0))
	if first.AllianceID != "g1" || first.AllianceSinceUnix != 7000 {
		t.Fatalf("joined = %q since %d", first.AllianceID, first.AllianceSinceUnix)
	}
	if again := joinedBase(first, "g1", time.Unix(9000, 0)); again.AllianceSinceUnix != 7000 {
		t.Fatalf("a repeat join moved the date to %d", again.AllianceSinceUnix)
	}
	if other := joinedBase(first, "g2", time.Unix(9000, 0)); other.AllianceSinceUnix != 9000 {
		t.Fatalf("a different alliance must be dated afresh, got %d", other.AllianceSinceUnix)
	}
	if b.AllianceID != "" {
		t.Fatal("joinedBase changed its input")
	}
}
