package rpcutil_test

import (
	"fmt"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

// A payload is decoded into a struct. A field the struct does not have is an error, so a
// client typo fails loudly instead of being ignored.
func ExampleDecodeStrict() {
	type trainRequest struct {
		RequestID string `json:"request_id"`
		Quantity  int64  `json:"quantity"`
	}

	var ok trainRequest
	fmt.Println(rpcutil.DecodeStrict(`{"request_id":"r1","quantity":3}`, &ok), ok.Quantity)

	var typo trainRequest
	fmt.Println(rpcutil.DecodeStrict(`{"request_id":"r1","quantty":3}`, &typo) != nil)
	// Output:
	// <nil> 3
	// true
}

// The attempt re-reads everything it depends on each time. It runs again only on a storage
// version conflict, and at most maxAttempts times.
func ExampleRetryOnConflict() {
	attempts := 0
	err := rpcutil.RetryOnConflict(3, func() error {
		attempts++
		if attempts < 3 {
			return runtime.ErrStorageRejectedVersion // someone else wrote first: read again
		}
		return nil
	})
	fmt.Println(attempts, err)
	// Output:
	// 3 <nil>
}

// A rule rejection is a *runtime.Error and goes to the client as it is. Anything else is
// logged and replaced with ErrInternal.
func ExampleClientError() {
	rejection := runtime.NewError("not enough wood", 9)
	if rtErr, ok := rpcutil.ClientError(fmt.Errorf("start build: %w", rejection)); ok {
		fmt.Println(rtErr.Message, rtErr.Code)
	}
	_, ok := rpcutil.ClientError(fmt.Errorf("database unavailable"))
	fmt.Println(ok)
	// Output:
	// not enough wood 9
	// false
}
