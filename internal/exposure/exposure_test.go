package exposure

import (
	"context"
	"errors"
	"testing"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/rtapi"
)

var owned = map[string]bool{"reward": true, "receipt": true}

func TestRejectWrite(t *testing.T) {
	obj := func(collection string) *api.WriteStorageObject {
		return &api.WriteStorageObject{Collection: collection, Key: "k"}
	}
	tests := []struct {
		name    string
		in      *api.WriteStorageObjectsRequest
		wantErr bool
	}{
		{"client-owned collection", &api.WriteStorageObjectsRequest{Objects: []*api.WriteStorageObject{obj("settings")}}, false},
		{"server-owned collection", &api.WriteStorageObjectsRequest{Objects: []*api.WriteStorageObject{obj("reward")}}, true},
		{"one bad object rejects the batch", &api.WriteStorageObjectsRequest{Objects: []*api.WriteStorageObject{obj("settings"), obj("receipt")}}, true},
		{"empty request", &api.WriteStorageObjectsRequest{}, false},
		{"nil request", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := rejectWrite(owned, tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && !errors.Is(err, ErrServerOnly) {
				t.Fatalf("err = %v, want ErrServerOnly", err)
			}
		})
	}
}

func TestRejectWriteWithNoOwnedCollections(t *testing.T) {
	in := &api.WriteStorageObjectsRequest{Objects: []*api.WriteStorageObject{{Collection: "reward"}}}
	if err := rejectWrite(map[string]bool{}, in); err != nil {
		t.Fatalf("nothing is server-owned, so nothing may be rejected: %v", err)
	}
}

func TestRejectDelete(t *testing.T) {
	id := func(collection string) *api.DeleteStorageObjectId {
		return &api.DeleteStorageObjectId{Collection: collection, Key: "k"}
	}
	tests := []struct {
		name    string
		in      *api.DeleteStorageObjectsRequest
		wantErr bool
	}{
		{"client-owned collection", &api.DeleteStorageObjectsRequest{ObjectIds: []*api.DeleteStorageObjectId{id("settings")}}, false},
		{"server-owned collection", &api.DeleteStorageObjectsRequest{ObjectIds: []*api.DeleteStorageObjectId{id("receipt")}}, true},
		{"mixed batch", &api.DeleteStorageObjectsRequest{ObjectIds: []*api.DeleteStorageObjectId{id("settings"), id("reward")}}, true},
		{"empty request", &api.DeleteStorageObjectsRequest{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := rejectDelete(owned, tc.in); (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestDeny(t *testing.T) {
	hook := Deny[*rtapi.Envelope]("closed")
	out, err := hook(context.Background(), nil, nil, nil, &rtapi.Envelope{Cid: "1"})
	if err == nil || out != nil {
		t.Fatalf("out = %v, err = %v; want a nil envelope and an error", out, err)
	}
	if err.Error() != "closed" {
		t.Errorf("message = %q, want the configured one", err.Error())
	}
}
