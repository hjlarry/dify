// Package walltime handles local clock inputs shared by the time tool and
// Console date filters. Go's time.Date can select either side of a DST fold.
package walltime

import "time"

// Localize resolves UTC-encoded calendar fields using ZoneInfo's later fold.
// Missing times advance by the offset change, even for half-hour or day gaps.
func Localize(wall time.Time, zone *time.Location) time.Time {
	instant := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), zone)
	start, end := instant.ZoneBounds()
	for _, edge := range []time.Time{start, end} {
		if edge.IsZero() {
			continue
		}
		_, before := edge.Add(-time.Second).In(zone).Zone()
		_, after := edge.In(zone).Zone()
		first, last := edge.Unix()+int64(min(before, after)), edge.Unix()+int64(max(before, after))
		if wall.Unix() >= first && wall.Unix() < last {
			return time.Unix(wall.Unix()-int64(min(before, after)), int64(wall.Nanosecond())).In(zone)
		}
	}
	return instant
}
