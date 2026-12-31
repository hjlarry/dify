package main

import (
	"io"
	"strings"
	"testing"
)

func TestArchiveMaintenanceOptions(t *testing.T) {
	for _, args := range []string{
		"", "--target-month 2024-01-01", "--target-month 0000-12", "--target-month 2025-13", "--target-month 2025-12 --tenant-ids=",
		"--target-month 2026-01 --after-catalog-id=", "--target-month 2026-01 --limit=0", "--target-month 2026-01 --skip-bad-archives",
		"--target-month 2026-01 --run-shard-total=4", "--target-month 2026-01 --run-shard-index=0", "--target-month 2026-01 --run-shard-index=1 --run-shard-total=1",
		"--target-month 2026-01 --run-shard-index=1 --run-shard-total=17", "--target-month 2026-01 --restore-sample-interval=-1",
	} {
		if _, err := parseArchiveMaintenance(archiveDeleteCommand, strings.Fields(args), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	for _, args := range []string{"--workers=0", "--run-shard-index=1 --run-shard-total=2", "--all-pages"} {
		if _, err := parseArchiveMaintenance(archiveRestoreCommand, strings.Fields("--target-month 2026-01 "+args), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	v, err := parseArchiveMaintenance(archiveDeleteCommand, strings.Fields("--target-month 2026-01 --run-shard-index 2 --run-shard-total 16 --all-pages --dry-run --after-catalog-id 199576DEC1AA4369A30E122A3E50E826"), io.Discard)
	if err != nil || !v.All || !v.Dry || v.Page.Shard != "02-of-16" || v.Page.Limit != 100 || v.Page.After != "199576de-c1aa-4369-a30e-122a3e50e826" {
		t.Fatal(v, err)
	}
}

func TestArchiveBackfillOptions(t *testing.T) {
	for _, args := range []string{"--year=0", "--month=0", "--month=1", "--year=10000", "--year=2026 --month=13", "--limit=0", "--tenant-prefixes=",
		"--tenant-ids=19d753cb-cf26-4286-bc12-fa8871aed5e1 --tenant-prefixes=a", "--tenant-prefixes=0,../a", "--tenant-ids=invalid", "--dry-run all"} {
		if _, err := parseArchiveBackfill(strings.Fields(args), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
}

func TestArchiveLegacyFlags(t *testing.T) {
	const run = "--run-id 19d753cb-cf26-4286-bc12-fa8871aed5e1 "
	for _, args := range []string{"--target-month=2020-01", "--run-shard-total=1", "--run-shard-index=0", "--all-pages", "--after-catalog-id=19d753cb-cf26-4286-bc12-fa8871aed5e1", "--tenant-ids="} {
		if _, err := parseArchiveMaintenance(archiveDeleteCommand, strings.Fields(run+args), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	if _, err := parseArchiveMaintenance(archiveRestoreCommand, []string{"--run-id=bad"}, io.Discard); err == nil {
		t.Fatal("accepted invalid run id")
	}
	for args, want := range map[string]bool{"--restore-sample-interval 1": true, "--skip-bad-archives": false, "--restore-sample-interval 2": false, "--dry-run --restore-sample-interval 1": false} {
		o, err := parseArchiveMaintenance(archiveDeleteCommand, strings.Fields(run+args), io.Discard)
		if err != nil || o.sample != want {
			t.Fatal(o, err)
		}
	}
}
