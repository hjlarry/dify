package main

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestArchiveCommand(t *testing.T) {
	now := time.Date(2026, 9, 1, 1, 2, 3, 432109876, time.UTC)
	for _, args := range []string{
		"--from-days-ago 10", "--to-days-ago 0", "--from-days-ago 0 --to-days-ago 0",
		"--start-from 2025-01-01", "--before-days 2 --start-from 2025-01-01 --end-before 2025-03-01",
		"--run-shard-total 5", "--run-shard-index 0", "--run-shard-index 3 --run-shard-total 3", "--run-shard-index 0 --run-shard-total 17",
		"--tenant-ids 42", "--tenant-ids=", "--tenant-prefixes=", "--tenant-prefixes 1,ef", "--tenant-prefixes g",
		"--workers 0", "--limit 0", "--batch-size 0", "--delete-after-archive",
	} {
		if _, err := parseArchive(archiveCommand, strings.Fields(args), now, io.Discard); err == nil {
			t.Error(args)
		}
	}
	p, err := parseArchive(archivePlanCommand, []string{"--include-archived"}, now, io.Discard)
	if err != nil || !p.Window.End.Equal(now.AddDate(0, 0, -90).Truncate(time.Microsecond)) {
		t.Fatal(p, err)
	}
	start, end, _ := strings.Cut(p.Window.Campaign(), "_")
	q, err := parseArchive(archiveCommand, []string{"--start-from", start, "--end-before", end, "--tenant-prefixes", "F,0,f", "--dry-run"}, now.Add(time.Hour), io.Discard)
	if err != nil || !q.Dry || q.Window.Campaign() != p.Window.Campaign() || strings.Join(q.Prefixes, ",") != "0,f" {
		t.Fatal(q, err)
	}
	r, err := parseArchive(archiveCommand, strings.Fields("--from-days-ago 20 --to-days-ago 10 --run-shard-index 2 --run-shard-total 3"), now, io.Discard)
	if err != nil || r.Window.End.Sub(r.Window.Start) != 240*time.Hour || r.Window.ShardName() != "02-of-03" {
		t.Fatal(r, err)
	}
}
