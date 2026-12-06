package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLastOnlineValueIsAJSONObjectWithTheTime(t *testing.T) {
	for _, unix := range []int64{0, 1, 1_767_225_600} {
		var got struct {
			LastOnline *int64 `json:"last_online_time_unix"`
		}
		if err := json.Unmarshal([]byte(lastOnlineValue(time.Unix(unix, 0))), &got); err != nil {
			t.Fatalf("not valid JSON: %v", err)
		}
		if got.LastOnline == nil || *got.LastOnline != unix {
			t.Fatalf("last_online_time_unix = %v, want %d", got.LastOnline, unix)
		}
	}
}
