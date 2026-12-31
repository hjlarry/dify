package archive

import (
	"errors"
	"testing"
	"time"
)

func TestArchiveWindow(t *testing.T) {
	const tenant = "57ff1348-beeb-e96a-1778-058513bb785a"
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	w := Window{Start: at("2025-01-01T00:00:00Z"), End: at("2026-01-01T00:00:00.009300Z"), Shards: 9}
	first := Run{tenant, "e504ef61-d73e-6d8b-ffe3-1c6a958235f0", at("2025-06-11T00:00:00.000002Z")}
	last := Run{tenant, "883e3942-1b85-f815-b0a2-b615768cd769", at("2025-06-15T00:00:00.000001Z")}
	next := Run{tenant, "00000000-0000-0000-0000-000000000000", at("2025-07-01T01:00:00+01:00")}
	rows := []Run{last, next, first}
	groups, err := w.Batches(rows)
	if err != nil || len(groups) != 2 || groups[0].Ref != (Ref{"00-of-09", "a8019ee5b9a67776"}) || groups[0].Runs[0] != first || groups[1].Month != 7 ||
		rows[0] != last || w.Campaign() != "2025-01-01T00:00:00Z_2026-01-01T00:00:00.009300Z" {
		t.Fatal(groups, err)
	}
	first.Created = last.Created
	groups, err = w.Batches([]Run{first, last})
	if err != nil || len(groups) != 1 || groups[0].Runs[0] != last {
		t.Fatal("timestamp tie", groups, err)
	}
	for _, row := range []Run{first, {tenant, next.ID, w.End}, {tenant, next.ID, w.Start.Add(-time.Microsecond)}, {"other", next.ID, w.Start}, {tenant, "prefix", w.Start}, {tenant, "00000000-0000-0000-0000-000000000001", w.Start}} {
		if _, err := w.Batches([]Run{first, row}); !errors.Is(err, ErrScope) {
			t.Fatal(row, err)
		}
	}
}
