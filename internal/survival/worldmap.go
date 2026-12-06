package survival

import (
	"fmt"
	"sort"
	"time"
)

// The shared map as other players see it. Tiles and every player's base are shared state,
// but what a player may see of them is not: this file is the pure rules for that. A client
// never reads these records directly (they are read-0). It asks for a region and gets back
// only what the visibility model allows, trimmed to the fields it allows (I12).
//
// What another player never sees: unit counts, heroes, cargo, resources, a fight's seed, or
// a march's identity. A marker says that something is there and where it is going, nothing
// more. worldmap_rpc.go reads and writes the records and pushes hints.

const markerCollection = "marker"

const (
	markerBase  = "base"
	markerMarch = "march"
)

// marker is a shared sign that a base stands somewhere, or that a party is on the move. It
// is system-owned and read-0, and it is what other players' views are built from. It is a
// copy kept beside the truth (the base), so it holds only what may ever be shown.
type marker struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	OwnerID    string `json:"owner_id"`
	AllianceID string `json:"alliance_id,omitempty"`
	X          int    `json:"x"` // a base's position, or a march's destination
	Y          int    `json:"y"`
	FromX      int    `json:"from_x,omitempty"` // a march's origin
	FromY      int    `json:"from_y,omitempty"`
	ArriveUnix int64  `json:"arrive_unix,omitempty"`
	RX         int    `json:"rx"` // the region of (X, Y), for the index
	RY         int    `json:"ry"`
}

// markerKey is a marker's storage key.
func markerKey(kind, userID, expeditionID string) string {
	if expeditionID == "" {
		return kind + ":" + userID
	}
	return kind + ":" + userID + ":" + expeditionID
}

// regionOf is the region a tile is in.
func regionOf(x, y int, rules tuning) (rx, ry int) {
	size := max(rules.RegionSize, 1)
	return x / size, y / size
}

// regionCount is how many regions there are along each side of the map.
func regionCount(rules tuning) int {
	size := max(rules.RegionSize, 1)
	return (rules.MapSize + size - 1) / size
}

// validRegion reports whether (rx, ry) is a region on the map.
func validRegion(rx, ry int, rules tuning) bool {
	n := regionCount(rules)
	return rx >= 0 && ry >= 0 && rx < n && ry < n
}

// regionLabel names a region's stream. It includes the world, so worlds never collide.
func regionLabel(rx, ry int) string { return fmt.Sprintf("%s:%d:%d", worldID, rx, ry) }

// baseMarker is the marker for a player's base.
func baseMarker(userID string, b base, rules tuning) marker {
	rx, ry := regionOf(b.X, b.Y, rules)
	return marker{ID: markerKey(markerBase, userID, ""), Kind: markerBase, OwnerID: userID, AllianceID: b.AllianceID, X: b.X, Y: b.Y, RX: rx, RY: ry}
}

// marchMarker is the marker for an expedition that is out from b. It is in the region it is
// heading for. The expedition's ID is in the key but never in what a viewer is shown.
func marchMarker(userID string, b base, exp expedition, rules tuning) marker {
	rx, ry := regionOf(exp.X, exp.Y, rules)
	return marker{
		ID: markerKey(markerMarch, userID, exp.ID), Kind: markerMarch, OwnerID: userID, AllianceID: b.AllianceID,
		X: exp.X, Y: exp.Y, FromX: b.X, FromY: b.Y, ArriveUnix: exp.ArriveUnix, RX: rx, RY: ry,
	}
}

// viewer is who is looking: their identity, alliance, and where their base stands.
type viewer struct {
	UserID     string
	AllianceID string
	X, Y       int
}

// viewerOf is who a player's own base says is looking. Their alliance counts for what they may
// see only once they have belonged for AllianceTrustSeconds, so joining to look is no shortcut: a
// newcomer sees what a stranger at their position would.
func viewerOf(userID string, b base, now time.Time, rules tuning) viewer {
	v := viewer{UserID: userID, X: b.X, Y: b.Y}
	if b.AllianceID != "" && now.Unix()-b.AllianceSinceUnix >= rules.AllianceTrustSeconds {
		v.AllianceID = b.AllianceID
	}
	return v
}

func tilesApart(ax, ay, bx, by int) int { return abs(ax-bx) + abs(ay-by) }

// canSeeMarker applies the visibility model to a marker: the viewer's own and their
// alliance's are always visible, and anyone else's only when either end of it (a base, or
// a march's origin or destination) is within VisibilityRadius of the viewer's base.
func canSeeMarker(v viewer, m marker, rules tuning) bool {
	if m.OwnerID == v.UserID || (v.AllianceID != "" && m.AllianceID == v.AllianceID) {
		return true
	}
	near := tilesApart(v.X, v.Y, m.X, m.Y)
	if m.Kind == markerMarch {
		near = min(near, tilesApart(v.X, v.Y, m.FromX, m.FromY))
	}
	return near <= rules.VisibilityRadius
}

// canSeeTile reports whether a tile is within the viewer's sight.
func canSeeTile(v viewer, x, y int, rules tuning) bool {
	return tilesApart(v.X, v.Y, x, y) <= rules.VisibilityRadius
}

// markerView is a marker as another player is shown it. The fields are the whole of what
// may be shown: a test fails if one is added without thought.
type markerView struct {
	Kind       string `json:"kind"`
	OwnerID    string `json:"owner_id"`
	Mine       bool   `json:"mine,omitempty"`
	Ally       bool   `json:"ally,omitempty"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	FromX      int    `json:"from_x,omitempty"`
	FromY      int    `json:"from_y,omitempty"`
	ArriveUnix int64  `json:"arrive_unix,omitempty"`
}

// tileView is a tile as a viewer is shown it: what it holds, and what guards it. It does not
// say who has gathered from it.
type tileView struct {
	X              int    `json:"x"`
	Y              int    `json:"y"`
	Resource       string `json:"resource"`
	Stock          int64  `json:"stock"`
	GuardianType   string `json:"guardian_type,omitempty"`
	GuardianTier   int    `json:"guardian_tier,omitempty"`
	GuardianIsDown bool   `json:"guardian_down,omitempty"`
}

// regionView is a region as a viewer is shown it. AsOfUnix says when it was true, so a
// client that gets a push knows whether it is newer than what it has.
type regionView struct {
	RX       int          `json:"rx"`
	RY       int          `json:"ry"`
	AsOfUnix int64        `json:"as_of_unix"`
	Tiles    []tileView   `json:"tiles"`
	Markers  []markerView `json:"markers"`
}

// buildRegion assembles what viewer v may see of region (rx, ry) at asOf. stored holds the
// tiles that exist in storage (a tile nobody has visited is still at its starting stock),
// and markers every marker in the region, as read. Tiles come out in row order and markers
// in a fixed order, so the same inputs always give the same view.
func buildRegion(v viewer, rx, ry int, stored map[[2]int]tile, markers []marker, asOf int64, rules tuning) regionView {
	out := regionView{RX: rx, RY: ry, AsOfUnix: asOf, Tiles: []tileView{}, Markers: []markerView{}}
	size := max(rules.RegionSize, 1)

	for y := ry * size; y < (ry+1)*size && y < rules.MapSize; y++ {
		for x := rx * size; x < (rx+1)*size && x < rules.MapSize; x++ {
			if !canSeeTile(v, x, y, rules) {
				continue
			}
			t, ok := stored[[2]int{x, y}]
			if !ok {
				t = newTile(x, y, rules)
			}
			tv := tileView{X: x, Y: y, Resource: t.Resource, Stock: t.Stock}
			if g, guarded := guardianFor(x, y, rules); guarded {
				tv.GuardianType, tv.GuardianTier = g.Type, g.Tier
				tv.GuardianIsDown = t.GuardianDownUntilUnix > asOf
			}
			out.Tiles = append(out.Tiles, tv)
		}
	}

	visible := make([]marker, 0, len(markers))
	for _, m := range markers {
		if canSeeMarker(v, m, rules) {
			visible = append(visible, m)
		}
	}
	sort.SliceStable(visible, func(i, j int) bool {
		a, b := visible[i], visible[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.OwnerID != b.OwnerID {
			return a.OwnerID < b.OwnerID
		}
		if a.X != b.X || a.Y != b.Y {
			return a.X < b.X || (a.X == b.X && a.Y < b.Y)
		}
		return a.ArriveUnix < b.ArriveUnix
	})
	for _, m := range visible {
		out.Markers = append(out.Markers, markerView{
			Kind: m.Kind, OwnerID: m.OwnerID,
			Mine: m.OwnerID == v.UserID, Ally: m.OwnerID != v.UserID && v.AllianceID != "" && m.AllianceID == v.AllianceID,
			X: m.X, Y: m.Y, FromX: m.FromX, FromY: m.FromY, ArriveUnix: m.ArriveUnix,
		})
	}
	return out
}

// regionInSight reports whether any tile of region (rx, ry) is within the viewer's sight, that
// is, whether the viewer could be shown anything of it. A viewer may only watch such a region:
// a hint about a region they cannot see would still tell them when something moves there.
func regionInSight(v viewer, rx, ry int, rules tuning) bool {
	size := max(rules.RegionSize, 1)
	x0, y0 := rx*size, ry*size
	x1, y1 := min((rx+1)*size, rules.MapSize)-1, min((ry+1)*size, rules.MapSize)-1
	dx := max(0, x0-v.X, v.X-x1)
	dy := max(0, y0-v.Y, v.Y-y1)
	return dx+dy <= rules.VisibilityRadius
}

// regionQuery is the storage index query for the markers in a region. Equality on a
// number is written as a range with the same two ends, which the index syntax supports.
func regionQuery(rx, ry int) string {
	return fmt.Sprintf("+value.rx:>=%d +value.rx:<=%d +value.ry:>=%d +value.ry:<=%d", rx, rx, ry, ry)
}
