package survival

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/receipt"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// RPC layer for the survival core. Every command is a pure rule (the rule files) plus an
// adapter (commands.go) plus a registration (survival.go): commandRPC supplies the identity
// check, request ID validation, receipt, advance, one atomic commit, bounded retry, and the
// wait for an unapplied due step. Package deposit is the same flow with a wallet added.

var errBaseMissing = runtime.NewError("base not found", 5) // NOT_FOUND

const baseMaxWrites = 3 // Conflict retry limit: a decision the genre document lists.

// caller is who is running a command and how an adapter reaches Nakama. An adapter uses
// it to read other records the command depends on (a target's base, an alliance), and to
// register work to run once the commit has succeeded.
type caller struct {
	ctx    context.Context
	nk     runtime.NakamaModule
	logger runtime.Logger
	userID string
	after  *[]func()
}

// afterCommit registers f to run once the command's commit has succeeded: notifications
// and pushes go here, never before (the core document's rule on side effects).
func (c caller) afterCommit(f func()) { *c.after = append(*c.after, f) }

// also is what a command commits alongside the caller's own base and receipt, in the
// same batch: due work it schedules, other records it changes (each version-checked by
// the adapter that read it), and records it removes.
type also struct {
	Writes  []*runtime.StorageWrite
	Deletes []*runtime.StorageDelete
}

// rule is a command rule in the shape commandRPC needs. It receives the caller and the
// caller's base, already advanced to now, and returns the new base, the response, and
// whatever else must commit with it. It builds those from the pure rule's output: the
// pure rules themselves never see Nakama types.
type rule[Req any] func(c caller, b base, req Req, now time.Time, rules tuning) (base, any, also, error)

// commandRPC builds the RPC handler for one command. op names the operation in the
// receipt, requestIDOf returns the client's request ID from the request, and rule is the
// command.
func commandRPC[Req any](op string, requestIDOf func(Req) string, rule rule[Req]) func(context.Context, runtime.Logger, *sql.DB, runtime.NakamaModule, string) (string, error) {
	return func(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, ok := rpcutil.UserID(ctx)
		if !ok {
			return "", rpcutil.ErrNoUserID
		}
		var req Req
		if err := rpcutil.DecodeStrict(payload, &req); err != nil {
			return "", runtime.NewError("invalid request", 3)
		}
		requestID := requestIDOf(req)
		if !receipt.ValidRequestID(requestID) {
			return "", receipt.ErrRequestIDInvalid
		}

		var outcome json.RawMessage
		err := retrySettling(ctx, func() error {
			return rpcutil.RetryOnConflict(baseMaxWrites, func() error {
				now, rules := time.Now().UTC(), defaultTuning()
				var after []func()
				c := caller{ctx: ctx, nk: nk, logger: logger, userID: userID, after: &after}
				out, err := runCommand(c, op, requestID, req, now, rules, func(b base) (base, any, also, error) {
					return rule(c, b, req, now, rules)
				})
				if err != nil {
					return err
				}
				outcome = out
				for _, f := range after {
					f()
				}
				return nil
			})
		})
		if err != nil {
			if rtErr, ok := rpcutil.ClientError(err); ok {
				return "", rtErr
			}
			if errors.Is(err, runtime.ErrStorageRejectedVersion) {
				return "", rpcutil.ErrConflictRetry
			}
			logger.Error("%s failed: %v", op, err)
			return "", rpcutil.ErrInternal
		}
		return string(outcome), nil
	}
}

// runCommand is one attempt: read the base and the receipt, return the recorded outcome
// for a repeat, wait if a due step has not been applied yet, otherwise advance the base to
// now, run the rule, and commit the new base, the receipt, and whatever the rule added,
// together. A version conflict means something changed what the decision depended on, so
// the caller runs it again from the reads.
func runCommand(c caller, op, requestID string, req any, now time.Time, rules tuning, apply func(base) (base, any, also, error)) (json.RawMessage, error) {
	argsHash, err := receipt.HashArgs(op, req)
	if err != nil {
		return nil, err
	}
	objects, err := c.nk.StorageRead(c.ctx, []*runtime.StorageRead{
		{Collection: Collection, Key: worldID, UserID: c.userID},
		receipt.Read(c.userID, requestID),
	})
	if err != nil {
		return nil, fmt.Errorf("read base: %w", err)
	}

	if recorded, found, err := receipt.Check(rpcutil.FindObject(objects, receipt.Collection, requestID), op, argsHash); err != nil || found {
		return recorded, err
	}

	baseObj := rpcutil.FindObject(objects, Collection, worldID)
	if baseObj == nil {
		return nil, errBaseMissing
	}
	var current base
	if err := json.Unmarshal([]byte(baseObj.GetValue()), &current); err != nil {
		return nil, fmt.Errorf("decode base: %w", err)
	}
	if current, err = dropOrphanedIncoming(c.ctx, c.nk, current, now); err != nil {
		return nil, err
	}
	if _, overdue := overdueStep(current, now); overdue {
		return nil, errSettling
	}

	next, outcome, extra, err := apply(advance(current, now, rules))
	if err != nil {
		return nil, err // A rule rejection meant for the client. Nothing is committed.
	}
	next.Revision = current.Revision + 1

	outcomeJSON, err := json.Marshal(outcome)
	if err != nil {
		return nil, fmt.Errorf("marshal outcome: %w", err)
	}
	baseW, err := baseWrite(c.userID, next, baseObj.GetVersion())
	if err != nil {
		return nil, err
	}
	receiptW, err := receipt.Write(c.userID, requestID, receipt.Receipt{Op: op, ArgsHash: argsHash, Outcome: outcomeJSON, CreatedAtUnix: now.Unix()})
	if err != nil {
		return nil, err
	}

	// One batch: the base, the receipt, and whatever the command added. All or nothing (I4).
	writes := append([]*runtime.StorageWrite{baseW, receiptW}, extra.Writes...)
	if len(extra.Deletes) > 0 {
		if _, _, err = c.nk.MultiUpdate(c.ctx, nil, writes, extra.Deletes, nil, false); err != nil && !errors.Is(err, runtime.ErrStorageRejectedVersion) {
			// A version-checked delete that no longer matches comes back as a plain error that
			// cannot be told from a database failure. It almost always means a competing change,
			// so treat it as a conflict: the command re-reads and sees the new state, and a
			// genuine fault just fails again after the bounded retries, and is logged there.
			c.logger.Warn("Commit with deletes failed, treating it as a conflict: %v", err)
			err = fmt.Errorf("commit with deletes: %w", runtime.ErrStorageRejectedVersion)
		}
	} else {
		_, err = c.nk.StorageWrite(c.ctx, writes)
	}
	if err != nil {
		return nil, err
	}
	return outcomeJSON, nil
}

// rpcGetBase returns the caller's own base advanced to now, creating it on first
// call. The advance is not written back (persist-on-read is off): two reads at the
// same moment agree, and a read never contends with a command. Creation is a
// create-only write, so concurrent first calls produce one base.
func rpcGetBase(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := rpcutil.UserID(ctx)
	if !ok {
		return "", rpcutil.ErrNoUserID
	}
	if len(payload) > 0 {
		return "", rpcutil.ErrNoInputAllowed
	}

	now := time.Now().UTC()
	rules := defaultTuning()
	var out base
	if err := rpcutil.RetryOnConflict(baseMaxWrites, func() error {
		var err error
		out, err = getOrCreateBase(ctx, nk, userID, now, rules)
		return err
	}); err != nil {
		if errors.Is(err, runtime.ErrStorageRejectedVersion) {
			return "", rpcutil.ErrConflictRetry
		}
		logger.Error("get_base failed: %v", err)
		return "", rpcutil.ErrInternal
	}

	encoded, err := json.Marshal(clientView(out))
	if err != nil {
		logger.Error("Marshal error: %v", err)
		return "", rpcutil.ErrMarshal
	}
	return string(encoded), nil
}

// readView is the base as a read shows it: advanced to now, unless a due step is still
// unapplied, in which case only to that step's due time, marked as settling (I7).
func readView(b base, now time.Time, rules tuning) base {
	if due, overdue := overdueStep(b, now); overdue {
		view := advance(b, time.Unix(due, 0), rules)
		view.Settling = true
		return view
	}
	return advance(b, now, rules)
}

// getOrCreateBase reads the player's base and advances it to now, or creates the
// first base. A concurrent creation loses the "*" race and the caller retries into
// the read path.
func getOrCreateBase(ctx context.Context, nk runtime.NakamaModule, userID string, now time.Time, rules tuning) (base, error) {
	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{Collection: Collection, Key: worldID, UserID: userID}})
	if err != nil {
		return base{}, fmt.Errorf("read base: %w", err)
	}
	if obj := rpcutil.FindObject(objects, Collection, worldID); obj != nil {
		var current base
		if err := json.Unmarshal([]byte(obj.GetValue()), &current); err != nil {
			return base{}, fmt.Errorf("decode base: %w", err)
		}
		if current, err = dropOrphanedIncoming(ctx, nk, current, now); err != nil {
			return base{}, err
		}
		return readView(current, now, rules), nil
	}

	created := newBase(now, rules)
	created.X, created.Y = placeBase(userID, rules)
	if created.BoardSeed, err = newSeed(); err != nil {
		return base{}, err
	}
	value, err := json.Marshal(created)
	if err != nil {
		return base{}, fmt.Errorf("marshal base: %w", err)
	}
	marker, err := markerWrite(baseMarker(userID, created, rules))
	if err != nil {
		return base{}, err
	}
	if _, err := nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      Collection,
		Key:             worldID,
		UserID:          userID,
		Value:           string(value),
		Version:         "*", // Create only if absent.
		PermissionRead:  0,   // As baseWrite: the record holds the board's seed, so it is read through get_base only.
		PermissionWrite: 0,
	}, marker}); err != nil {
		return base{}, err
	}
	return created, nil
}
