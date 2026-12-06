package receipt_test

import (
	"fmt"

	"github.com/knustx/nakama-project-template/internal/receipt"
)

// A request ID becomes a storage key, so only a narrow set of characters is allowed.
func ExampleValidRequestID() {
	fmt.Println(receipt.ValidRequestID("build-7f3a"))
	fmt.Println(receipt.ValidRequestID("has space"))
	fmt.Println(receipt.ValidRequestID(""))
	// Output:
	// true
	// false
	// false
}

// The hash covers the operation and its arguments. A retry of the same request hashes the
// same; the same request ID with other arguments does not, and Check rejects it.
func ExampleHashArgs() {
	type openRequest struct {
		RequestID string `json:"request_id"`
		Amount    int64  `json:"amount"`
	}
	first, _ := receipt.HashArgs("open_deposit", openRequest{RequestID: "r1", Amount: 100})
	retry, _ := receipt.HashArgs("open_deposit", openRequest{RequestID: "r1", Amount: 100})
	other, _ := receipt.HashArgs("open_deposit", openRequest{RequestID: "r1", Amount: 999})
	fmt.Println(first == retry, first == other)
	// Output:
	// true false
}

// The write that records a receipt is create-only and closed to clients. It goes in the same
// commit as the command's effect.
func ExampleWrite() {
	w, _ := receipt.Write("user-id", "r1", receipt.Receipt{Op: "open_deposit", ArgsHash: "h", Outcome: []byte(`{"ok":true}`), CreatedAtUnix: 1})
	fmt.Println(w.Collection, w.Key, w.Version, w.PermissionRead, w.PermissionWrite)
	// Output:
	// receipt r1 * 0 0
}

// A request with no receipt is new: found is false and the command goes ahead.
func ExampleCheck() {
	_, found, err := receipt.Check(nil, "open_deposit", "h")
	fmt.Println(found, err)
	// Output:
	// false <nil>
}
