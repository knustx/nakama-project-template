// Package exposure closes the doors Nakama's client API leaves open by default.
//
// An authenticated client can write and delete its own storage objects, and open a
// match over the realtime socket, with no plugin code involved. Register closes those
// for the collections a game names, and Deny closes any other built-in operation. Both
// are before-hooks, which fire only for client requests: the server's own nk calls are
// unaffected.
package exposure

import (
	"context"
	"database/sql"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/rtapi"
	"github.com/heroiclabs/nakama-common/runtime"
)

// ErrServerOnly is what a client gets for touching a server-owned collection.
var ErrServerOnly = runtime.NewError("this collection is server-only", 7) // PERMISSION_DENIED

// Register installs the template's client exposure policy:
//
//   - Clients cannot write or delete objects in the serverOwned collections. Every
//     collection written with PermissionWrite 0 belongs in this list: the permission
//     stops owner writes, and this hook rejects the attempt with a clear error.
//   - Clients cannot create a match over the socket. Matches are created by the server
//     through the find_match RPC, which calls nk.MatchCreate.
//
// Everything else the client API offers stays open. Narrow the policy here, and don't
// disable whole APIs the client still needs. A game adds Deny registrations for the
// built-in operations its exposure policy closes.
func Register(initializer runtime.Initializer, serverOwned ...string) error {
	owned := make(map[string]bool, len(serverOwned))
	for _, c := range serverOwned {
		owned[c] = true
	}

	if err := initializer.RegisterBeforeWriteStorageObjects(func(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.WriteStorageObjectsRequest) (*api.WriteStorageObjectsRequest, error) {
		if err := rejectWrite(owned, in); err != nil {
			return nil, err
		}
		return in, nil
	}); err != nil {
		return err
	}

	if err := initializer.RegisterBeforeDeleteStorageObjects(func(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.DeleteStorageObjectsRequest) (*api.DeleteStorageObjectsRequest, error) {
		if err := rejectDelete(owned, in); err != nil {
			return nil, err
		}
		return in, nil
	}); err != nil {
		return err
	}

	return initializer.RegisterBeforeRt("MatchCreate", Deny[*rtapi.Envelope]("matches are created by the server through the find_match RPC"))
}

// rejectWrite returns ErrServerOnly if any object in the request is in an owned
// collection. It is the rule behind the before-write hook.
func rejectWrite(owned map[string]bool, in *api.WriteStorageObjectsRequest) error {
	for _, obj := range in.GetObjects() {
		if owned[obj.GetCollection()] {
			return ErrServerOnly
		}
	}
	return nil
}

// rejectDelete returns ErrServerOnly if any object in the request is in an owned
// collection.
func rejectDelete(owned map[string]bool, in *api.DeleteStorageObjectsRequest) error {
	for _, id := range in.GetObjectIds() {
		if owned[id.GetCollection()] {
			return ErrServerOnly
		}
	}
	return nil
}

// Deny returns a before-hook that rejects every request of the type T it is
// registered for. Use it to close a whole built-in operation, for example
// Deny[*rtapi.Envelope] for a realtime message or Deny[*api.JoinGroupRequest] for a
// group API. From a realtime hook, an error rejects the message and keeps the session.
func Deny[T any](message string) func(context.Context, runtime.Logger, *sql.DB, runtime.NakamaModule, T) (T, error) {
	return func(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ T) (T, error) {
		var zero T
		return zero, runtime.NewError(message, 7) // PERMISSION_DENIED
	}
}
