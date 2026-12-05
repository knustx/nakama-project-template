package main

import (
	"testing"
	"time"
)

func TestDailyRewardDue(t *testing.T) {
	day := func(h, m, s int) time.Time { return time.Date(2026, 12, 5, h, m, s, 0, time.UTC) }
	midnight := day(0, 0, 0)

	tests := []struct {
		name      string
		lastClaim int64
		now       time.Time
		want      bool
	}{
		{"never claimed", 0, day(12, 0, 0), true},
		{"claimed earlier today", day(8, 0, 0).Unix(), day(12, 0, 0), false},
		{"claimed one second before midnight", midnight.Add(-time.Second).Unix(), day(0, 0, 1), true},
		{"claimed exactly at midnight", midnight.Unix(), day(23, 59, 59), false},
		{"claimed yesterday, now exactly midnight", midnight.Add(-time.Hour).Unix(), midnight, true},
		{"now in another zone is normalized to UTC", day(8, 0, 0).Unix(), day(12, 0, 0).In(time.FixedZone("UTC-10", -10*3600)), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dailyRewardDue(tt.lastClaim, tt.now); got != tt.want {
				t.Errorf("dailyRewardDue(%d, %v) = %v, want %v", tt.lastClaim, tt.now, got, tt.want)
			}
		})
	}
}
