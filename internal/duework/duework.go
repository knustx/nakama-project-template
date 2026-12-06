// Package duework keeps durable deferred work and applies it when it is due.
//
// Due work is something that must happen at a time even when no client is
// connected: a deposit maturing, a timer expiring, a march arriving. Nakama has no
// scheduler, so the plugin keeps a durable record of each item and a worker
// goroutine that applies items once they are due.
//
// The pattern:
//
//   - The command that creates the obligation writes a Work record in the same
//     commit as the transition that needs it (Schedule). Either both exist or
//     neither does.
//   - The worker claims an item with a version-checked write, runs the handler for
//     its kind, and commits the handler's effect together with the delete of the due
//     record. Applying the effect and marking the item done are one commit, so a
//     crash at any point either left the item due (it is applied again, once) or
//     applied (the record is gone).
//   - A handler checks that the item is still relevant before it acts. A stale item
//     returns an empty effect and the worker just deletes the record.
//   - Within one pass, items are tried in (due, seq, id) order. An item that fails or
//     loses its claim is retried on a later pass, so a later item can be applied
//     first. Work that must not overtake an earlier item is one item, or its handler
//     returns an error until the earlier item has been applied.
//
// Failure accounting: an attempt counts only when a handler or a commit fails. A
// claim abandoned by a shutdown, or a version conflict with a player's own write, is
// released and retried at once without using an attempt. An item that has used all
// its attempts is parked with state "failed": it stays in storage with its payload,
// is logged at error level, and is not retried every tick. The sweep re-drives it after
// dueWorkRedriveAfter with its attempts reset, so a transient fault never strands it,
// and a permanent one is logged again at each round. A game fixes the cause (a bad
// payload, a removed kind), and may also rewrite the item by hand with state "pending"
// to retry it at once. Parked items count against the index cap until they succeed.
//
// Discovery uses two paths. The fast path is the in-memory storage index, queried
// every tick. The index is not the system of record: it fills asynchronously after
// InitModule returns (so it can be empty or partial just after startup), an update
// that fails after a commit is only logged, and the oldest entries are evicted once it
// outgrows its cap. So the worker also sweeps: on its first pass and every
// dueWorkSweepInterval it scans the whole collection with nk.StorageList, which reads
// the database, and works from that instead. An item the index missed waits at most one
// sweep interval. A very large queue makes the sweep expensive. Keep the queue small
// instead of changing the store: Nakama's guidance is to use the storage engine and not
// custom tables.
//
// When to use it. Nakama's documentation discourages background jobs and goroutines, and
// prefers applying elapsed time when the player next makes a request; it also warns that a
// job runs on every instance of a cluster. Follow that wherever the result affects only the
// player who will ask for it. Use due work only for an effect that must land while the
// affected player is offline, which the documentation does not cover. Only due items are
// touched, and the version-checked claim is what keeps two instances from applying the
// same item; that has been run on a single node only.
//
// Package deposit is the reference.
package duework

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

const (
	Collection = "due_work"
	indexName  = "due_work_idx"

	dueStatePending = "pending"
	dueStateClaimed = "claimed"
	dueStateFailed  = "failed"

	// Tuning for the worker. A game records its own choices in its game document.
	dueWorkTick        = time.Second
	dueWorkBatch       = 50
	dueWorkMaxPages    = 10
	dueWorkScanPage    = 500
	dueWorkSweepEvery  = time.Minute // How often the worker scans the database instead of trusting the index.
	dueWorkClaimTTL    = 30 * time.Second
	dueWorkItemTimeout = 20 * time.Second // Bounds one item, so a stuck database call cannot hold the worker forever.
	dueWorkMaxAttempts = 5
	// dueWorkRedriveAfter is how long a parked item waits before the sweep tries it again
	// with fresh attempts. Parking stops a failing item from retrying every second; the
	// redrive makes sure a transient fault (a database blip) never strands what the item
	// protects, such as units away on an expedition, until someone repairs it by hand.
	dueWorkRedriveAfter = 10 * time.Minute
	dueWorkMaxEntries   = 100000 // Size above the peak number of pending items. The index is in memory.
)

// Work is one durable item of deferred work.
type Work struct {
	ID               string          `json:"id"`
	Kind             string          `json:"kind"`
	DueAtUnix        int64           `json:"due_at"`
	Seq              int64           `json:"seq"` // Tie-break for equal due times. Its source is the game's recorded order.
	Payload          json.RawMessage `json:"payload"`
	State            string          `json:"state"`
	ClaimOwner       string          `json:"claim_owner"`
	ClaimExpiresUnix int64           `json:"claim_expires_at"`
	Attempts         int             `json:"attempts"`
	ParkedAtUnix     int64           `json:"parked_at,omitempty"` // when it was parked; zero if it never was
}

// Effect is what applying an item changes. The worker commits it with the delete
// of the due record in one MultiUpdate, so a handler never commits anything itself.
// After runs once the commit has succeeded: notifications and broadcasts go there.
type Effect struct {
	Writes  []*runtime.StorageWrite
	Deletes []*runtime.StorageDelete
	Wallets []*runtime.WalletUpdate
	After   func()
}

// Handler computes the effect of one due item. It reads current state, decides
// whether the item still applies, and returns the effect without committing it. An
// empty effect with a nil error means the item is stale or already applied.
type Handler func(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w Work, now time.Time) (Effect, error)

// Worker applies due work. It owns the handler for each kind. Create it with New,
// bind each kind with Handle, then call Register once, from InitModule.
type Worker struct {
	handlers map[string]Handler
}

// New returns a Worker with no handlers.
func New() *Worker {
	return &Worker{handlers: map[string]Handler{}}
}

// Handle binds a kind of due work to its handler. Call it before Register: the
// worker's first pass can already find due items, and each needs its handler.
func (d *Worker) Handle(kind string, h Handler) {
	d.handlers[kind] = h
}

// ID builds a deterministic ID from the kind and the identifying parts of
// what is scheduled, so scheduling the same thing twice names the same record.
func ID(kind string, parts ...string) string {
	return kind + ":" + strings.Join(parts, ":")
}

// claimable reports whether the worker may take w at now: it is due, and it is
// either pending or its claim has expired (a crashed or slow earlier pass).
// Parked items are never claimable.
func claimable(w Work, now time.Time) bool {
	t := now.Unix()
	if w.DueAtUnix > t {
		return false
	}
	switch w.State {
	case dueStatePending:
		return true
	case dueStateClaimed:
		return w.ClaimExpiresUnix <= t
	default:
		return false
	}
}

// claimed returns w as claimed by owner until now+ttl. It does not count an
// attempt: only a failure does (see released).
func claimed(w Work, owner string, now time.Time, ttl time.Duration) Work {
	w.State = dueStateClaimed
	w.ClaimOwner = owner
	w.ClaimExpiresUnix = now.Add(ttl).Unix()
	return w
}

// released returns w to pending after a claim that did not end in a commit. When
// countAttempt is true the failure uses one of the item's attempts. A claim lost to a
// version conflict, or abandoned by a shutdown, is not a failure of the item.
func released(w Work, countAttempt bool) Work {
	w.State = dueStatePending
	w.ClaimOwner = ""
	w.ClaimExpiresUnix = 0
	if countAttempt {
		w.Attempts++
	}
	return w
}

// exhausted reports whether w has used all its attempts and should be parked
// instead of tried again.
func exhausted(w Work, maxAttempts int) bool {
	return w.Attempts >= maxAttempts
}

// redrivable reports whether the sweep should try the parked item w again at now: it
// was parked at least dueWorkRedriveAfter ago.
func redrivable(w Work, now time.Time) bool {
	return w.State == dueStateFailed && w.ParkedAtUnix > 0 &&
		now.Unix() >= w.ParkedAtUnix+int64(dueWorkRedriveAfter/time.Second) &&
		w.DueAtUnix <= now.Unix()
}

// redriven returns the parked item w as pending again with fresh attempts.
func redriven(w Work) Work {
	w.State = dueStatePending
	w.ClaimOwner = ""
	w.ClaimExpiresUnix = 0
	w.Attempts = 0
	w.ParkedAtUnix = 0
	return w
}

// dueBefore is the order the worker tries items in: due time, then seq, then ID.
func dueBefore(a, b Work) bool {
	if a.DueAtUnix != b.DueAtUnix {
		return a.DueAtUnix < b.DueAtUnix
	}
	if a.Seq != b.Seq {
		return a.Seq < b.Seq
	}
	return a.ID < b.ID
}

// sortDue orders items by dueBefore, in place.
func sortDue(items []Work) {
	sort.SliceStable(items, func(i, j int) bool { return dueBefore(items[i], items[j]) })
}

// dueWorkQuery returns the storage index query that finds items due at or before
// now. The pure claimable filter runs on the result as well, so a loose query is
// safe and a tight one is an optimisation.
func dueWorkQuery(now time.Time) string {
	return fmt.Sprintf("+value.due_at:<=%d -value.state:%s", now.Unix(), dueStateFailed)
}

// Schedule returns the write that schedules an item. Put it in the same commit as
// the transition that creates the obligation. The version "*" means scheduling the
// same ID twice does not overwrite the first.
func Schedule(kind string, idParts []string, dueAt time.Time, seq int64, payload any) (*runtime.StorageWrite, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal due work payload: %w", err)
	}
	w := Work{
		ID:        ID(kind, idParts...),
		Kind:      kind,
		DueAtUnix: dueAt.Unix(),
		Seq:       seq,
		Payload:   raw,
		State:     dueStatePending,
	}
	return dueWorkWrite(w, "*")
}

// dueWorkWrite returns a system-owned write of w guarded by version.
func dueWorkWrite(w Work, version string) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(w)
	if err != nil {
		return nil, fmt.Errorf("marshal due work: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      Collection,
		Key:             w.ID,
		UserID:          "", // System-owned.
		Value:           string(value),
		Version:         version,
		PermissionRead:  0,
		PermissionWrite: 0,
	}, nil
}

// registerIndex creates the storage index the worker queries.
func registerIndex(initializer runtime.Initializer) error {
	return initializer.RegisterStorageIndex(
		indexName,
		Collection,
		"",
		[]string{"state", "due_at", "seq"},
		[]string{"due_at", "seq"},
		dueWorkMaxEntries,
		false,
	)
}

// dueCandidate is an item as read, with the version it was read at.
type dueCandidate struct {
	work    Work
	version string
}

// listDueWork returns the items due at now that the worker may take, in dueBefore
// order. It pages past items that are listed but not claimable (a claim still held
// by another pass), so a backlog of held claims cannot fill the batch and starve the
// rest. The query, limit, and order stay the same across pages, as the cursor requires.
func listDueWork(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, now time.Time) ([]dueCandidate, error) {
	var items []dueCandidate
	cursor := ""
	for page := 0; page < dueWorkMaxPages && len(items) < dueWorkBatch; page++ {
		// Order names carry the "value." prefix; the sortable fields are registered without it.
		list, next, err := nk.StorageIndexList(ctx, "", indexName, dueWorkQuery(now), dueWorkBatch, []string{"value.due_at", "value.seq"}, cursor)
		if err != nil {
			if page == 0 {
				return nil, fmt.Errorf("list due work: %w", err)
			}
			logger.Warn("List due work page %d failed, using what was found: %v", page, err)
			break
		}
		for _, obj := range list.GetObjects() {
			var w Work
			if err := json.Unmarshal([]byte(obj.GetValue()), &w); err != nil {
				logger.Error("Skipping unreadable due work %q: %v", obj.GetKey(), err)
				continue
			}
			if claimable(w, now) {
				items = append(items, dueCandidate{w, obj.GetVersion()})
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	sort.SliceStable(items, func(i, j int) bool { return dueBefore(items[i].work, items[j].work) })
	return items, nil
}

// systemUserID is the nil UUID Nakama stores as the owner of system-owned objects.
// nk.StorageList with an empty user ID lists every owner's objects, so scanning only
// system-owned due work passes this value.
const systemUserID = "00000000-0000-0000-0000-000000000000"

// sweepDue reports whether it is time for a database scan: never swept yet (the zero
// time), or a full interval has passed since the last one.
func sweepDue(now, lastSweep time.Time, every time.Duration) bool {
	return lastSweep.IsZero() || !now.Before(lastSweep.Add(every))
}

// scanDueWork returns the items the worker may take, in dueBefore order, by reading
// the whole due-work collection from the database. It is complete where the storage
// index may not be, and costs a pass over every item, so the worker runs it on a
// timer and not every tick. The listing order is by key, not due time, so every page
// is read before sorting.
func scanDueWork(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, now time.Time) ([]dueCandidate, error) {
	var items []dueCandidate
	cursor := ""
	for {
		objects, next, err := nk.StorageList(ctx, "", systemUserID, Collection, dueWorkScanPage, cursor)
		if err != nil {
			return nil, fmt.Errorf("scan due work: %w", err)
		}
		for _, obj := range objects {
			var w Work
			if err := json.Unmarshal([]byte(obj.GetValue()), &w); err != nil {
				logger.Error("Skipping unreadable due work %q: %v", obj.GetKey(), err)
				continue
			}
			if redrivable(w, now) {
				logger.Warn("Re-driving parked due work %q (kind %q) after its cool-off", w.ID, w.Kind)
				w = redriven(w)
			}
			if claimable(w, now) {
				items = append(items, dueCandidate{w, obj.GetVersion()})
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	sort.SliceStable(items, func(i, j int) bool { return dueBefore(items[i].work, items[j].work) })
	return items, nil
}

// dueWorkerPass applies the items that are due at now and returns how many it
// applied. With sweep true it finds them by scanning the database, otherwise through
// the storage index. ctx is used for every storage call and is not the worker's stop
// signal: stopped is checked between items, so an item that has been claimed is carried
// through to its commit. It is safe to run concurrently with itself: claims are
// version-checked, so a loser skips the item.
func (d *Worker) pass(ctx context.Context, stopped func() bool, logger runtime.Logger, nk runtime.NakamaModule, owner string, now time.Time, sweep bool) (int, error) {
	var items []dueCandidate
	var err error
	if sweep {
		items, err = scanDueWork(ctx, logger, nk, now)
	} else {
		items, err = listDueWork(ctx, logger, nk, now)
	}
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, it := range items {
		if stopped() {
			break
		}
		itemCtx, cancel := context.WithTimeout(ctx, dueWorkItemTimeout)
		if d.apply(itemCtx, logger, nk, owner, now, it) {
			applied++
		}
		cancel()
	}
	return applied, nil
}

// apply claims one item, runs its handler, and commits the effect with the
// delete of the record. It reports whether the item was applied. Every failure path
// releases the claim at once, counting an attempt only when the handler or the commit
// failed, so a healthy item is retried on the next pass instead of after the claim
// expires.
func (d *Worker) apply(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, owner string, now time.Time, it dueCandidate) bool {
	w := it.work
	log := logger.WithField("due_work", w.ID)

	if exhausted(w, dueWorkMaxAttempts) {
		parkDueItem(ctx, log, nk, w, it.version, now)
		return false
	}

	held := claimed(w, owner, now, dueWorkClaimTTL)
	claim, err := dueWorkWrite(held, it.version)
	if err != nil {
		log.Error("Cannot build claim: %v", err)
		return false
	}
	acks, err := nk.StorageWrite(ctx, []*runtime.StorageWrite{claim})
	if err != nil || len(acks) == 0 {
		return false // Another pass holds it, or the record changed. Skip.
	}
	claimVersion := acks[0].GetVersion()

	release := func(countAttempt bool) {
		write, err := dueWorkWrite(released(held, countAttempt), claimVersion)
		if err == nil {
			_, err = nk.StorageWrite(ctx, []*runtime.StorageWrite{write})
		}
		if err != nil {
			// Best effort: the claim expires on its own and the item is retried then.
			log.Debug("Could not release claim: %v", err)
		}
	}

	handler, ok := d.handlers[w.Kind]
	if !ok {
		log.Error("No handler registered for kind %q", w.Kind)
		release(true)
		return false
	}
	effect, err := handler(ctx, log, nk, held, now)
	if err != nil {
		log.Warn("Due work handler failed: %v", err)
		release(true)
		return false
	}

	deletes := append([]*runtime.StorageDelete{}, effect.Deletes...)
	deletes = append(deletes, &runtime.StorageDelete{Collection: Collection, Key: w.ID, Version: claimVersion})
	if _, _, err := nk.MultiUpdate(ctx, nil, effect.Writes, deletes, effect.Wallets, true); err != nil {
		if errors.Is(err, runtime.ErrStorageRejectedVersion) {
			// Something the handler read changed, usually the player's own write. Not the
			// item's fault: retry from the reads on the next pass.
			log.Debug("Due work commit conflicted, retrying next pass: %v", err)
			release(false)
		} else {
			log.Warn("Due work commit failed: %v", err)
			release(true)
		}
		return false
	}
	if effect.After != nil {
		effect.After()
	}
	return true
}

// parkDueItem marks an item that has used all its attempts as failed, so it is no
// longer retried, and logs it at error level with its payload so it can be re-driven.
func parkDueItem(ctx context.Context, log runtime.Logger, nk runtime.NakamaModule, w Work, version string, now time.Time) {
	w.State = dueStateFailed
	w.ParkedAtUnix = now.Unix()
	write, err := dueWorkWrite(w, version)
	if err == nil {
		_, err = nk.StorageWrite(ctx, []*runtime.StorageWrite{write})
	}
	if err != nil {
		log.Error("Due work used all %d attempts but could not be parked (kind %q, payload %s): %v", w.Attempts, w.Kind, w.Payload, err)
		return
	}
	log.Error("Parked due work after %d failed attempts; re-drive it by hand (kind %q, payload %s)", w.Attempts, w.Kind, w.Payload)
}

// run runs passes every tick until ctx is cancelled. The first pass runs
// at once. An item already claimed when ctx is cancelled is finished, not aborted:
// the pass runs on a context that cancelling ctx does not cancel.
func (d *Worker) run(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, tick time.Duration) {
	owner := newWorkerID()
	opCtx := context.WithoutCancel(ctx)
	stopped := func() bool { return ctx.Err() != nil }
	var lastSweep time.Time // Zero: the first pass sweeps, because the index fills only after InitModule returns.
	pass := func() {
		defer func() {
			// A panic in a goroutine would take the whole server down.
			if r := recover(); r != nil {
				logger.Error("Due work pass panicked: %v", r)
			}
		}()
		now := time.Now().UTC()
		sweep := sweepDue(now, lastSweep, dueWorkSweepEvery)
		if _, err := d.pass(opCtx, stopped, logger, nk, owner, now, sweep); err != nil {
			logger.Error("Due work pass failed: %v", err)
			return // Try the same kind of pass again next tick: lastSweep is unchanged.
		}
		if sweep {
			lastSweep = now
		}
	}

	pass()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pass()
		}
	}
}

// start starts the worker goroutine and returns a stop function that
// signals it to stop and waits for the item in progress, until shutdownCtx ends.
func (d *Worker) start(logger runtime.Logger, nk runtime.NakamaModule) (stop func(shutdownCtx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.run(ctx, logger, nk, dueWorkTick)
	}()
	return func(shutdownCtx context.Context) {
		cancel()
		select {
		case <-done:
		case <-shutdownCtx.Done():
		}
	}
}

// Register creates the storage index, starts the worker, and registers its shutdown
// hook. Call it last in InitModule, after every kind has a handler. The hook only runs
// when shutdown_grace_sec is not 0 in the server config. Nakama keeps a single
// shutdown function: a later RegisterShutdown call replaces this one, so a game with
// other shutdown work calls them from one combined hook.
func (d *Worker) Register(logger runtime.Logger, nk runtime.NakamaModule, initializer runtime.Initializer) error {
	if err := registerIndex(initializer); err != nil {
		return err
	}
	stop := d.start(logger, nk)
	if err := initializer.RegisterShutdown(func(ctx context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule) {
		stop(ctx)
	}); err != nil {
		stop(context.Background())
		return err
	}
	return nil
}

func newWorkerID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "worker"
	}
	return hex.EncodeToString(b)
}
