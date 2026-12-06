package receipt

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/heroiclabs/nakama-common/api"
)

func TestValidRequestID(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{"a", true},
		{"req-1_A", true},
		{strings.Repeat("x", MaxRequestIDLen), true},
		{strings.Repeat("x", MaxRequestIDLen+1), false},
		{"", false},
		{"has space", false},
		{"slash/key", false},
		{"colon:key", false},
		{"new\nline", false},
		{"ünïcode", false},
	}
	for _, tc := range tests {
		if got := ValidRequestID(tc.id); got != tc.want {
			t.Errorf("ValidRequestID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestHashArgs(t *testing.T) {
	type req struct {
		RequestID string           `json:"request_id"`
		Amount    int64            `json:"amount"`
		Extra     map[string]int64 `json:"extra"`
	}
	base := req{"r1", 10, map[string]int64{"a": 1, "b": 2}}
	h1, err := HashArgs("open", base)
	if err != nil {
		t.Fatal(err)
	}
	h2, _ := HashArgs("open", req{"r1", 10, map[string]int64{"b": 2, "a": 1}})
	if h1 != h2 {
		t.Error("equal requests must hash equally regardless of map order")
	}
	if other, _ := HashArgs("open", req{"r1", 11, base.Extra}); other == h1 {
		t.Error("a different amount must change the hash")
	}
	if other, _ := HashArgs("close", base); other == h1 {
		t.Error("a different operation must change the hash")
	}
	if _, err := HashArgs("open", make(chan int)); err == nil {
		t.Error("an unmarshalable request must return an error")
	}
}

func TestReceiptWrite(t *testing.T) {
	w, err := Write("user1", "req1", Receipt{Op: "open", ArgsHash: "h", Outcome: json.RawMessage(`{"ok":true}`), CreatedAtUnix: 7})
	if err != nil {
		t.Fatal(err)
	}
	if w.Version != "*" {
		t.Errorf("version = %q, want \"*\" so a duplicate cannot overwrite", w.Version)
	}
	if w.PermissionRead != 0 || w.PermissionWrite != 0 {
		t.Errorf("permissions = %d/%d, want 0/0", w.PermissionRead, w.PermissionWrite)
	}
	if w.Collection != Collection || w.Key != "req1" || w.UserID != "user1" {
		t.Errorf("wrong identity: %+v", w)
	}
	r := Read("user1", "req1")
	if r.Collection != w.Collection || r.Key != w.Key || r.UserID != w.UserID {
		t.Error("Read must address the record Write creates")
	}
}

func TestCheckReceipt(t *testing.T) {
	stored := func(op, hash string) *api.StorageObject {
		v, _ := json.Marshal(Receipt{Op: op, ArgsHash: hash, Outcome: json.RawMessage(`{"coins":5}`)})
		return &api.StorageObject{Value: string(v)}
	}
	t.Run("new request", func(t *testing.T) {
		_, found, err := Check(nil, "open", "h")
		if found || err != nil {
			t.Fatalf("found=%v err=%v", found, err)
		}
	})
	t.Run("repeat returns the recorded outcome", func(t *testing.T) {
		out, found, err := Check(stored("open", "h"), "open", "h")
		if !found || err != nil || string(out) != `{"coins":5}` {
			t.Fatalf("out=%s found=%v err=%v", out, found, err)
		}
	})
	t.Run("different arguments", func(t *testing.T) {
		_, found, err := Check(stored("open", "h"), "open", "other")
		if !found || !errors.Is(err, ErrRequestIDReused) {
			t.Fatalf("found=%v err=%v", found, err)
		}
	})
	t.Run("different operation", func(t *testing.T) {
		_, found, err := Check(stored("open", "h"), "close", "h")
		if !found || !errors.Is(err, ErrRequestIDReused) {
			t.Fatalf("found=%v err=%v", found, err)
		}
	})
	t.Run("corrupt receipt", func(t *testing.T) {
		_, found, err := Check(&api.StorageObject{Value: "not json"}, "open", "h")
		if !found || err == nil {
			t.Fatalf("found=%v err=%v", found, err)
		}
	})
}
