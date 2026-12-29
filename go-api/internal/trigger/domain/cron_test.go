package domain

import (
	"errors"
	"testing"
	"time"
)

// UTC instants from libs.schedule_utils.calculate_next_run_at with the
// reference croniter and zoneinfo, including both sides of the DST folds.
func TestScheduleInstants(t *testing.T) {
	for _, v := range []struct{ expr, zone, base, want string }{
		{"@hourly", "Asia/Kathmandu", "2026-01-02T03:15:00Z", "2026-01-02T04:15:00Z"},
		{"0 9 * JAN,MAR-MAY MON-FRI", "UTC", "2026-01-03T09:00:00Z", "2026-01-05T09:00:00Z"},
		{"0 9 * * FRI-SUN", "UTC", "2026-01-03T09:00:00Z", "2026-01-04T09:00:00Z"},
		{"0 9 ? * 5-7/2", "UTC", "2026-01-03T09:00:00Z", "2026-01-04T09:00:00Z"},
		{"*/15 23-2 * * *", "UTC", "2026-01-03T23:45:09Z", "2026-01-04T00:00:00Z"},
		{"0 0 L * *", "Asia/Shanghai", "2028-02-02T04:00:00Z", "2028-02-28T16:00:00Z"},
		{"0 9 1,15,L * *", "UTC", "2026-01-15T09:00:00Z", "2026-01-31T09:00:00Z"},
		{"30 9 29 2 *", "UTC", "2096-03-01T00:00:00Z", "2104-02-29T09:30:00Z"},
		{"0 0 1 * MON", "America/New_York", "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z"},
		{"@hourly", "Australia/Lord_Howe", "2026-10-03T15:29:00Z", "2026-10-03T16:00:00Z"},
		{"15 2 * * *", "Australia/Lord_Howe", "2026-10-03T15:29:00Z", "2026-10-03T15:30:00Z"},
		{"15 * * * *", "America/New_York", "2026-03-08T06:59:00Z", "2026-03-08T07:15:00Z"},
		{"30 2 * * *", "America/New_York", "2026-03-08T06:01:00Z", "2026-03-08T07:00:00Z"},
		{"30 1 * * *", "America/New_York", "2026-11-01T05:00:00Z", "2026-11-01T05:30:00Z"},
		{"30 1 * * *", "America/New_York", "2026-11-01T05:30:00Z", "2026-11-01T06:30:00Z"},
		{"0 0 * * 6#5", "America/New_York", "2026-10-31T18:35:00Z", "2027-01-30T05:00:00Z"},
		{"0 9 * * L5", "UTC", "2026-01-03T09:00:00Z", "2026-01-30T09:00:00Z"},
		{"0 0 15W * *", "America/New_York", "2026-10-31T18:35:00Z", "2026-11-16T05:00:00Z"},
	} {
		b, err := time.Parse(time.RFC3339, v.base)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Next(v.expr, v.zone, b)
		if err != nil || got.Format(time.RFC3339) != v.want {
			t.Errorf("%s %s %s: %v %v want %s", v.expr, v.zone, b, got, err, v.want)
		}
	}
	for _, expr := range []string{"", "@reboot", "@every 1h", "0 1 * * * *", "0 0 30 FEB *", "* * */0 * *", "*/-5 * * * *", "0 9 * * 8", "0 0 0 * *", "? 1 * * 1", "0 0 * * SAT#0", "0 0 * * MON,FRI#2", "0 9 1W,L * *", "60 0 * * *"} {
		if _, err := Next(expr, "UTC", time.Now()); !errors.Is(err, ErrSchedule) {
			t.Errorf("accepted %q", expr)
		}
	}
	for _, zone := range []string{"", "../bad", "Local", "bad/zone"} {
		if _, err := Next("* * * * *", zone, time.Now()); !errors.Is(err, ErrSchedule) {
			t.Errorf("accepted zone %q", zone)
		}
	}
}

func TestVisualSchedules(t *testing.T) {
	for data, want := range map[string]Schedule{
		`{"mode":"cron","cron_expression":"@hourly","timezone":"Asia/Tokyo"}`: {"@hourly", "Asia/Tokyo"},
		`{"frequency":"hourly"}`:                                                                              {"0 * * * *", "UTC"},
		`{"frequency":"hourly","visual_config":{"on_minute":59}}`:                                             {"59 * * * *", "UTC"},
		`{"frequency":"daily","visual_config":{"time":"12:00 am"}}`:                                           {"0 0 * * *", "UTC"},
		`{"frequency":"weekly","visual_config":{"time":"12:30 PM","weekdays":["wed","sun","fri"]}}`:           {"30 12 * * 0,3,5", "UTC"},
		`{"frequency":"monthly","visual_config":{"time":"2:05 PM","monthly_days":["last",31,2,2,15,"last"]}}`: {"5 14 2,15,31,L * *", "UTC"},
	} {
		if got, err := ScheduleData([]byte(data)); err != nil || got != want {
			t.Error(data, got, err)
		}
	}
	for _, data := range []string{
		`{}`, `{"mode":"cron"}`, `{"frequency":"daily","visual_config":{"time":null}}`,
		`{"frequency":"hourly","visual_config":{"on_minute":60}}`, `{"frequency":"hourly","visual_config":{"on_minute":null}}`,
		`{"frequency":"daily","visual_config":{"time":"00:00 AM"}}`, `{"frequency":"weekly","visual_config":{"weekdays":[]}}`,
		`{"frequency":"monthly","visual_config":{"monthly_days":[32]}}`, `{"frequency":"weekly","visual_config":{"weekdays":["mo"]}}`,
	} {
		if _, err := ScheduleData([]byte(data)); !errors.Is(err, ErrSchedule) {
			t.Error(data, err)
		}
	}
}
