package survival

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// The Nakama side of the shared map: reading a region, keeping the markers it is built from,
// and the stream that tells watchers a region has changed. The rules for what a viewer may
// see are in worldmap.go.
//
// A push (I12) is only a hint. A stream message reaches every watcher of the region alike,
// so it carries nothing that depends on who is watching: the region and the time. A client
// that gets one asks for the region again and is shown what it may see. A client that
// misses one, or reconnects, does the same: nothing is lost, because the truth is the
// storage and not the stream.

const (
	rpcIDGetRegion     = "get_region"
	rpcIDWatchRegion   = "watch_region"
	rpcIDUnwatchRegion = "unwatch_region"

	markerIndex = "marker_idx"

	// regionStreamMode is the mode of the region streams: 100 and above are for a game's own.
	regionStreamMode uint8 = 100

	// systemUserID is the nil UUID Nakama stores as the owner of system-owned objects. A
	// listing with an empty user ID returns every owner's objects, so a scan of system-owned
	// records passes this instead.
	systemUserID = "00000000-0000-0000-0000-000000000000"

	// indexWarmup is how long after a start the marker index may still be loading. Nakama fills
	// an index asynchronously and offers no way to ask whether it is done, so for this long a
	// region is read by scanning the collection, which is complete, and after it from the index.
	indexWarmup = 2 * time.Minute

	markerListPage  = 1000
	markerListPages = 10
	markerScanPage  = 500
	markerScanPages = 20
)

var errBadRegion = runtime.NewError("no such region", 3) // INVALID_ARGUMENT

type regionRequest struct {
	RX int `json:"rx"`
	RY int `json:"ry"`
}

// markerWrite is the write of a marker. A marker is derived data, a copy of what is true in a
// base or an expedition, so it is written unconditionally: the last write wins and nothing
// else depends on its version.
func markerWrite(m marker) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("marshal marker: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      markerCollection,
		Key:             m.ID,
		UserID:          "",
		Value:           string(value),
		Version:         "",
		PermissionRead:  0,
		PermissionWrite: 0,
	}, nil
}

// ownerMarkerWrites returns the writes that refresh every marker a player has on the map: their
// base's, and a march's for each expedition that is shown (a rally member's units are never in
// view). A marker copies the owner's alliance, so whenever that changes the markers are
// rewritten in the same commit, and a player who leaves is not still shown as an ally.
func ownerMarkerWrites(userID string, b base, rules tuning) ([]*runtime.StorageWrite, error) {
	writes := make([]*runtime.StorageWrite, 0, 1+len(b.Expeditions))
	w, err := markerWrite(baseMarker(userID, b, rules))
	if err != nil {
		return nil, err
	}
	writes = append(writes, w)
	for _, e := range b.Expeditions {
		if e.Kind == expRally {
			continue
		}
		mw, err := markerWrite(marchMarker(userID, b, e, rules))
		if err != nil {
			return nil, err
		}
		writes = append(writes, mw)
	}
	return writes, nil
}

// markerDelete removes a marker. Deleting one that is already gone is a no-op.
func markerDelete(kind, userID, expeditionID string) *runtime.StorageDelete {
	return &runtime.StorageDelete{Collection: markerCollection, Key: markerKey(kind, userID, expeditionID)}
}

// registerMarkerIndex creates the index that region reads query.
func registerMarkerIndex(initializer runtime.Initializer) error {
	return initializer.RegisterStorageIndex(markerIndex, markerCollection, "", []string{"rx", "ry", "kind"}, nil, 200000, false)
}

// publishRegion tells everyone watching the region around (x, y) that it changed. A failure
// is only logged: the change is already committed, and a watcher that misses the hint sees it
// the next time it asks.
func publishRegion(logger runtime.Logger, nk runtime.NakamaModule, x, y int, rules tuning) {
	rx, ry := regionOf(x, y, rules)
	hint, err := json.Marshal(map[string]any{"rx": rx, "ry": ry, "as_of_unix": time.Now().Unix()})
	if err != nil {
		return
	}
	if err := nk.StreamSend(regionStreamMode, "", "", regionLabel(rx, ry), string(hint), nil, true); err != nil {
		logger.Warn("Region hint for (%d,%d) failed: %v", rx, ry, err)
	}
}

// serverStart is when this process started, which the warm-up window is measured from.
var serverStart = time.Now()

// useScan reports whether a region should be read by scanning the collection and not from the
// index: during the warm-up window after a start, when the index may be partial.
func useScan(now, started time.Time) bool { return now.Sub(started) < indexWarmup }

// listMarkers returns the markers in a region. After the warm-up window it asks the storage
// index. During it, the index may be partial with no way to tell, so the collection is scanned
// instead, which is complete. An index that fails is also answered by a scan. A region with no
// markers is a normal state and is not a reason to scan, or any client could force scans by
// asking for empty regions.
func listMarkers(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, rx, ry int) ([]marker, error) {
	if useScan(time.Now(), serverStart) {
		out, err := scanMarkers(ctx, nk, rx, ry)
		if !errors.Is(err, errScanTruncated) {
			return out, err
		}
		// More markers than a scan reads, right after a start: the index may still be loading,
		// but a failed read is worse than a possibly short one, so use it and say so.
		logger.Warn("Marker scan is over its limit during warm-up, using the index: %v", err)
	}
	var out []marker
	cursor := ""
	for page := 0; page < markerListPages; page++ {
		list, next, err := nk.StorageIndexList(ctx, "", markerIndex, regionQuery(rx, ry), markerListPage, nil, cursor)
		if err != nil {
			logger.Warn("Marker index query failed, scanning instead: %v", err)
			return scanMarkers(ctx, nk, rx, ry)
		}
		for _, obj := range list.GetObjects() {
			var m marker
			if json.Unmarshal([]byte(obj.GetValue()), &m) == nil {
				out = append(out, m)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	return out, nil
}

// scanMarkers reads the marker collection from the database and keeps the markers in the
// region. It is slower than the index and is only the fallback.
func scanMarkers(ctx context.Context, nk runtime.NakamaModule, rx, ry int) ([]marker, error) {
	var out []marker
	cursor := ""
	for page := 0; page < markerScanPages; page++ {
		objects, next, err := nk.StorageList(ctx, "", systemUserID, markerCollection, markerScanPage, cursor)
		if err != nil {
			return nil, fmt.Errorf("scan markers: %w", err)
		}
		for _, obj := range objects {
			var m marker
			if json.Unmarshal([]byte(obj.GetValue()), &m) == nil && m.RX == rx && m.RY == ry {
				out = append(out, m)
			}
		}
		if next == "" {
			return out, nil
		}
		cursor = next
	}
	// More markers than the scan will read. A silently short view would be wrong, so say so.
	return nil, fmt.Errorf("%w: more than %d markers", errScanTruncated, markerScanPages*markerScanPage)
}

// errScanTruncated says a scan stopped at its page limit, so what it found is not everything.
var errScanTruncated = errors.New("scan markers: truncated")

// readRegionTiles reads the stored tiles of a region. A tile nobody has visited has no record.
func readRegionTiles(ctx context.Context, nk runtime.NakamaModule, rx, ry int, rules tuning) (map[[2]int]tile, error) {
	size := max(rules.RegionSize, 1)
	var reads []*runtime.StorageRead
	for y := ry * size; y < (ry+1)*size && y < rules.MapSize; y++ {
		for x := rx * size; x < (rx+1)*size && x < rules.MapSize; x++ {
			reads = append(reads, &runtime.StorageRead{Collection: tileCollection, Key: tileKey(x, y), UserID: ""})
		}
	}
	objects, err := nk.StorageRead(ctx, reads)
	if err != nil {
		return nil, fmt.Errorf("read tiles: %w", err)
	}
	tiles := make(map[[2]int]tile, len(objects))
	for _, obj := range objects {
		var t tile
		if json.Unmarshal([]byte(obj.GetValue()), &t) == nil {
			tiles[[2]int{t.X, t.Y}] = t
		}
	}
	return tiles, nil
}

// regionFromPayload decodes and checks a region request.
func regionFromPayload(payload string, rules tuning) (regionRequest, error) {
	var req regionRequest
	if err := rpcutil.DecodeStrict(payload, &req); err != nil {
		return req, runtime.NewError("invalid request", 3)
	}
	if !validRegion(req.RX, req.RY, rules) {
		return req, errBadRegion
	}
	return req, nil
}

// rpcGetRegion returns what the caller may see of a region.
func rpcGetRegion(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	rules := defaultTuning()
	req, err := regionFromPayload(payload, rules)
	if err != nil {
		return "", err
	}

	baseObj, b, err := readBase(ctx, nk, userID)
	if err != nil {
		logger.Error("get_region failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	if baseObj == nil {
		return "", errBaseMissing
	}
	tiles, err := readRegionTiles(ctx, nk, req.RX, req.RY, rules)
	if err != nil {
		logger.Error("get_region failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	markers, err := listMarkers(ctx, logger, nk, req.RX, req.RY)
	if err != nil {
		logger.Error("get_region failed: %v", err)
		return "", rpcutil.ErrInternal
	}

	view := buildRegion(viewerOf(userID, b, time.Now(), rules), req.RX, req.RY, tiles, markers, time.Now().Unix(), rules)
	out, err := json.Marshal(view)
	if err != nil {
		return "", rpcutil.ErrMarshal
	}
	return string(out), nil
}

var errRegionOutOfSight = runtime.NewError("that region is out of your sight", 7) // PERMISSION_DENIED

var errNeedSocket = runtime.NewError("watch_region must be called over the realtime socket", 9) // FAILED_PRECONDITION

// sessionID returns the realtime session the call came over. An HTTP call has none, and a
// stream can only be joined by a session.
func sessionID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(runtime.RUNTIME_CTX_SESSION_ID).(string)
	return id, ok && id != ""
}

// rpcWatchRegion subscribes the caller's socket to a region's change hints. It is joined
// hidden, so other watchers neither see nor are told who is watching. A client cannot join
// a stream itself, which is why this is an RPC, and a disconnect removes the subscription:
// a reconnecting client calls this again and then asks for the region.
func rpcWatchRegion(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	session, ok := sessionID(ctx)
	if !ok {
		return "", errNeedSocket
	}
	rules := defaultTuning()
	req, err := regionFromPayload(payload, rules)
	if err != nil {
		return "", err
	}
	// Only a region the caller could be shown something of: a hint about any other would tell
	// them when things move in a part of the map they cannot see.
	baseObj, b, err := readBase(ctx, nk, userID)
	if err != nil {
		logger.Error("watch_region failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	if baseObj == nil {
		return "", errBaseMissing
	}
	if !regionInSight(viewerOf(userID, b, time.Now(), rules), req.RX, req.RY, rules) {
		return "", errRegionOutOfSight
	}
	if _, err := nk.StreamUserJoin(regionStreamMode, "", "", regionLabel(req.RX, req.RY), userID, session, true, false, ""); err != nil {
		logger.Error("watch_region failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	return "{}", nil
}

// rpcUnwatchRegion ends the caller's subscription to a region.
func rpcUnwatchRegion(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	session, ok := sessionID(ctx)
	if !ok {
		return "", errNeedSocket
	}
	req, err := regionFromPayload(payload, defaultTuning())
	if err != nil {
		return "", err
	}
	if err := nk.StreamUserLeave(regionStreamMode, "", "", regionLabel(req.RX, req.RY), userID, session); err != nil {
		logger.Error("unwatch_region failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	return "{}", nil
}

const (
	rpcIDGetEvents = "get_events"

	// eventsHorizon is how far ahead get_events shows the calendar.
	eventsHorizon = 48 * 3600
)

// rpcGetEvents shows the world's calendar: the events that are on now and those that begin in
// the next two days. It is the same for everyone, so it needs no identity beyond being signed in.
func rpcGetEvents(ctx context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, payload string) (string, error) {
	if _, ok := rpcutil.UserID(ctx); !ok {
		return "", rpcutil.ErrNoUserID
	}
	if len(payload) > 0 {
		return "", rpcutil.ErrNoInputAllowed
	}
	now := time.Now().Unix()
	out, err := json.Marshal(map[string]any{"now": now, "events": eventTimeline(now, eventsHorizon, defaultTuning())})
	if err != nil {
		return "", rpcutil.ErrMarshal
	}
	return string(out), nil
}

func registerWorldMap(initializer runtime.Initializer) error {
	if err := initializer.RegisterRpc(rpcIDGetEvents, rpcGetEvents); err != nil {
		return err
	}
	if err := registerMarkerIndex(initializer); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDGetRegion, rpcGetRegion); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIDWatchRegion, rpcWatchRegion); err != nil {
		return err
	}
	return initializer.RegisterRpc(rpcIDUnwatchRegion, rpcUnwatchRegion)
}
