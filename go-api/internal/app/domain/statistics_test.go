package domain

import (
	"testing"
	"time"
)

func TestStatisticDates(t *testing.T) {
	for _, tc := range []struct{ zone, local, utc string }{
		{"UTC", "2024-1-2 3:4", "2024-01-02 03:04"},
		{"America/New_York", "2024-11-03 01:30", "2024-11-03 06:30"},
		{"America/New_York", "2024-03-10 02:30", "2024-03-10 07:30"},
		{"Australia/Lord_Howe", "2024-10-06 02:15", "2024-10-05 15:45"},
		{"Pacific/Apia", "2011-12-30 12:00", "2011-12-30 22:00"},
	} {
		r, err := StatisticDates(tc.zone, tc.local, tc.local)
		if err != nil || r.Start.Location() != time.UTC || r.Start.Format("2006-01-02 15:04") != tc.utc || !r.Start.Equal(r.End) {
			t.Fatal(tc, r, err)
		}
	}
	for _, v := range []string{"2024-02-31 10:00", "2024-01-01", "2024-01-01 24:01", "2024-01-01 00:00:00", " "} {
		if _, err := StatisticDates("UTC", "", v); err == nil {
			t.Fatal(v)
		}
	}
}

func TestStatisticRounding(t *testing.T) {
	for raw, want := range map[string]any{"": nil, "0.0000000": "0E-7", "0.0000001": "1E-7", "0.0000010": "0.0000010", "1.1200000": "1.1200000"} {
		if got := statisticPrice(raw); got != want {
			t.Fatal(raw, got, want)
		}
	}
	for n, want := range map[int64]float64{9: 1.12, 11: 1.38, 13: 1.62} {
		if got := (StatisticDay{Count: n, Unique: 8}).View("average-session-interactions")["interactions"]; got != want {
			t.Fatal(n, got, want)
		}
	}
}
