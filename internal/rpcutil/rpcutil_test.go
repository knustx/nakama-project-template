package rpcutil

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
)

func TestDecodeStrict(t *testing.T) {
	type req struct {
		Amount int64 `json:"amount"`
	}
	tests := []struct {
		name    string
		payload string
		wantErr bool
		want    int64
	}{
		{"valid", `{"amount": 5}`, false, 5},
		{"empty object", `{}`, false, 0},
		{"unknown field", `{"amount": 5, "extra": 1}`, true, 0},
		{"wrong type", `{"amount": "5"}`, true, 0},
		{"trailing value", `{"amount": 5} {"amount": 6}`, true, 0},
		{"trailing garbage", `{"amount": 5} x`, true, 0},
		{"empty payload", ``, true, 0},
		{"trailing whitespace", "{\"amount\": 5}\n", false, 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got req
			err := DecodeStrict(tc.payload, &got)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && got.Amount != tc.want {
				t.Fatalf("amount = %d, want %d", got.Amount, tc.want)
			}
		})
	}
}

func TestFindObject(t *testing.T) {
	objs := []*api.StorageObject{
		{Collection: "a", Key: "1", Value: "a1"},
		{Collection: "a", Key: "2", Value: "a2"},
		{Collection: "b", Key: "1", Value: "b1"},
	}
	if got := FindObject(objs, "b", "1"); got == nil || got.GetValue() != "b1" {
		t.Fatalf("FindObject(b,1) = %v", got)
	}
	if got := FindObject(objs, "b", "2"); got != nil {
		t.Fatalf("FindObject(b,2) = %v, want nil", got)
	}
	if got := FindObject(nil, "a", "1"); got != nil {
		t.Fatalf("FindObject on nil = %v, want nil", got)
	}
}

func TestRetryOnConflict(t *testing.T) {
	conflict := fmt.Errorf("commit: %w", runtime.ErrStorageRejectedVersion) // wrapped, as the core document warns
	other := errors.New("boom")
	tests := []struct {
		name      string
		max       int
		results   []error
		wantCalls int
		wantErr   error
	}{
		{"succeeds first time", 3, []error{nil}, 1, nil},
		{"conflict then success", 3, []error{conflict, nil}, 2, nil},
		{"conflicts until the bound", 3, []error{conflict, conflict, conflict, nil}, 3, conflict},
		{"other error stops at once", 3, []error{other, nil}, 1, other},
		{"bound below one still runs once", 0, []error{conflict, nil}, 1, conflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := RetryOnConflict(tc.max, func() error {
				r := tc.results[calls]
				calls++
				return r
			})
			if calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls, tc.wantCalls)
			}
			if !errors.Is(err, tc.wantErr) && err != tc.wantErr {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestClientError(t *testing.T) {
	rule := runtime.NewError("not enough coins", 9)
	if got, ok := ClientError(fmt.Errorf("wrapped: %w", rule)); !ok || got != rule {
		t.Fatalf("wrapped runtime error not found: %v %v", got, ok)
	}
	if _, ok := ClientError(errors.New("db down")); ok {
		t.Fatal("a plain error must not be treated as a client error")
	}
}

// ctxWithUser builds a context the way Nakama does: the user ID sits under the plain
// string key runtime.RUNTIME_CTX_USER_ID, so the test has to use that key too.
func ctxWithUser(v any) context.Context {
	return context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, v) //nolint:staticcheck // Nakama defines this key as a plain string.
}

func TestUserID(t *testing.T) {
	if id, ok := UserID(ctxWithUser("u1")); !ok || id != "u1" {
		t.Fatalf("id = %q, ok = %v", id, ok)
	}
	if _, ok := UserID(context.Background()); ok {
		t.Fatal("a context with no user (a server-to-server call) must not yield an ID")
	}
	if _, ok := UserID(ctxWithUser("")); ok {
		t.Fatal("an empty ID is not a caller")
	}
	if _, ok := UserID(ctxWithUser(7)); ok {
		t.Fatal("a non-string value is not a caller")
	}
}
