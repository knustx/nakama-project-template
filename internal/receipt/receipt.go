// Package receipt makes a spending or granting command safe to retry.
package receipt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
)

// A receipt makes a spending or granting command safe to retry. The client sends
// a request ID with the command. The receipt is written in the same commit as the
// command's effect, under that ID, with version "*" (create only if absent). A
// repeat of the request then finds the receipt and returns the recorded outcome
// without applying anything twice, and a concurrent duplicate loses the "*" race
// and, on retry, finds the winner's receipt.
//
// Receipts accumulate: nothing here deletes them. The retention window and the
// cleanup method are the game's decisions (see the genre document's Decisions). A
// receipt may only be removed once no client can still resend the request.
//
// Package deposit is the reference command.

const (
	Collection      = "receipt"
	MaxRequestIDLen = 64
)

var ErrRequestIDInvalid = runtime.NewError("request_id must be 1-64 characters of letters, digits, '-' or '_'", 3) // INVALID_ARGUMENT
var ErrRequestIDReused = runtime.NewError("request_id was already used for a different request", 3)                // INVALID_ARGUMENT

// Receipt is the stored record. Outcome is the response the client got the
// first time.
type Receipt struct {
	Op            string          `json:"op"`
	ArgsHash      string          `json:"args_hash"`
	Outcome       json.RawMessage `json:"outcome"`
	CreatedAtUnix int64           `json:"created_at_unix"`
}

// ValidRequestID reports whether id is safe to use as a storage key and bounded
// in length. The charset is deliberately narrow.
func ValidRequestID(id string) bool {
	if id == "" || len(id) > MaxRequestIDLen {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// HashArgs returns a stable hash of an operation name and its request. A struct
// marshals its fields in declaration order and a map marshals its keys sorted, so
// equal requests hash equally. Reusing a request ID with different arguments
// changes the hash and is rejected.
func HashArgs(op string, req any) (string, error) {
	canonical, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("hash args: %w", err)
	}
	sum := sha256.Sum256(append([]byte(op+"\x00"), canonical...))
	return hex.EncodeToString(sum[:]), nil
}

// Read returns the StorageRead for a player's receipt. Include it in the
// same StorageRead call as the records the command depends on.
func Read(userID, requestID string) *runtime.StorageRead {
	return &runtime.StorageRead{Collection: Collection, Key: requestID, UserID: userID}
}

// Write returns the write that records r. The version "*" makes a second
// write of the same request ID fail, and the permissions keep clients from
// reading or editing receipts through the storage API.
func Write(userID, requestID string, r Receipt) (*runtime.StorageWrite, error) {
	value, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("marshal receipt: %w", err)
	}
	return &runtime.StorageWrite{
		Collection:      Collection,
		Key:             requestID,
		UserID:          userID,
		Value:           string(value),
		Version:         "*",
		PermissionRead:  0,
		PermissionWrite: 0,
	}, nil
}

// Check interprets the receipt object read for a request. It returns
// found false when the request is new. When found is true and err is nil, outcome
// is the response to return and nothing may be applied. A receipt written for a
// different operation or different arguments gives ErrRequestIDReused.
func Check(obj *api.StorageObject, op, argsHash string) (outcome json.RawMessage, found bool, err error) {
	if obj == nil {
		return nil, false, nil
	}
	var r Receipt
	if err := json.Unmarshal([]byte(obj.GetValue()), &r); err != nil {
		return nil, true, fmt.Errorf("decode receipt: %w", err)
	}
	if r.Op != op || r.ArgsHash != argsHash {
		return nil, true, ErrRequestIDReused
	}
	return r.Outcome, true, nil
}
