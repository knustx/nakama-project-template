// Package rpcutil holds what every RPC handler in the plugin needs: the standard
// client errors, the caller's identity, strict payload decoding, picking records out
// of a StorageRead, and the bounded retry on a storage version conflict.
package rpcutil

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
)

// The errors a handler returns for conditions that are not about the rule it
// implements. The message reaches the client, so internal detail stays in the log.
var (
	ErrInternal       = runtime.NewError("internal server error", 13) // INTERNAL
	ErrMarshal        = runtime.NewError("cannot marshal type", 13)   // INTERNAL
	ErrNoInputAllowed = runtime.NewError("no input allowed", 3)       // INVALID_ARGUMENT
	ErrNoUserID       = runtime.NewError("no user ID in context", 3)  // INVALID_ARGUMENT
)

// UserID returns the authenticated caller from the runtime context. It is false for
// a server-to-server call, which carries no user, and for an empty ID.
func UserID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	return id, ok && id != ""
}

// ErrConflictRetry is what a command returns when its bounded conflict retries ran
// out. ABORTED (10) tells the client to resend, which is safe for any command that
// uses a receipt.
var ErrConflictRetry = runtime.NewError("conflicting update, please retry", 10) // ABORTED

// DecodeStrict decodes one JSON value from payload into v. It rejects unknown
// fields and trailing data, so a client typo fails loudly instead of being
// ignored.
func DecodeStrict(payload string, v any) error {
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

// FindObject returns the object with the given collection and key from the
// result of a StorageRead, or nil when it is absent. StorageRead returns only
// the objects that exist, in no promised order, so match by identity.
func FindObject(objects []*api.StorageObject, collection, key string) *api.StorageObject {
	for _, obj := range objects {
		if obj.GetCollection() == collection && obj.GetKey() == key {
			return obj
		}
	}
	return nil
}

// RetryOnConflict runs attempt until it succeeds, fails with something other
// than a storage version conflict, or has run maxAttempts times. attempt must
// re-read everything it depends on: a retry never re-applies a stale decision.
// The final conflict is returned unchanged so the caller can log it.
func RetryOnConflict(maxAttempts int, attempt func() error) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var err error
	for i := 1; i <= maxAttempts; i++ {
		err = attempt()
		if err == nil || !errors.Is(err, runtime.ErrStorageRejectedVersion) {
			return err
		}
	}
	return err
}

// ClientError returns the *runtime.Error inside err when it is one meant for
// the client, such as a rule rejection, and false for everything else.
func ClientError(err error) (*runtime.Error, bool) {
	var rtErr *runtime.Error
	if errors.As(err, &rtErr) {
		return rtErr, true
	}
	return nil, false
}
