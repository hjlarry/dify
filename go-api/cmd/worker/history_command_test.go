package main

import (
	"errors"
	"flag"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCleanupWindow(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.FixedZone("test", 8*3600))
	for _, tc := range []struct {
		command, args, start, end string
		batch, grace              int
	}{
		{messageCommand, "--before-days 1 --dry-run", "", "2026-12-30T08:00:00", 1000, 21},
		{messageCommand, "--before-days 0 --from-days-ago 030 --batch-size 12 --graceful-period 0", "2026-12-01T08:00:00", "2026-12-31T08:00:00", 12, 0},
		{messageCommand, "--start-from 2026-11-30 --end-before 2026-12-01T01:02:03", "2026-11-30T00:00:00", "2026-12-01T01:02:03", 1000, 21},
		{workflowCommand, "", "", "2026-12-01T08:00:00", 200, 17},
		{workflowCommand, "--days=0 --dry-run", "", "2026-12-31T08:00:00", 200, 17},
		{workflowCommand, "--from-days-ago 4 --to-days-ago 2", "2026-12-27T08:00:00", "2026-12-29T08:00:00", 200, 17},
	} {
		parsed, err := parseCleanup(tc.command, strings.Fields(tc.args), now, 17, io.Discard)
		if err != nil || parsed.dry != strings.Contains(tc.args, "--dry-run") || parsed.batch != tc.batch || parsed.grace != tc.grace || parsed.before.Format("2006-01-02T15:04:05") != tc.end || parsed.start.IsZero() != (tc.start == "") || tc.start != "" && parsed.start.Format("2006-01-02T15:04:05") != tc.start {
			t.Fatal(tc, parsed, err)
		}
	}
	for _, command := range []string{messageCommand, workflowCommand} {
		if _, err := parseCleanup(command, []string{"--help"}, now, 21, io.Discard); !errors.Is(err, flag.ErrHelp) {
			t.Fatal(err)
		}
		for _, args := range []string{"--before-days -1", "--start-from 2026-01-01", "--before-days 3 --start-from 2001-02-03 --end-before 2010-02-03", "--start-from 2026-01-01 --end-before 2026-01-01", "--start-from 2026-02-29 --end-before 2027-01-01", "--batch-size 0", "--batch-size 9999999999", "--from-days-ago 1", "--to-days-ago 0", "--start-from=", "extra", "--before-days 1 --graceful-period -5"} {
			if _, err := parseCleanup(command, strings.Fields(args), now, 21, io.Discard); err == nil {
				t.Fatal("accepted", command, args)
			}
		}
	}
	if _, err := parseCleanup(messageCommand, nil, now, 21, io.Discard); err == nil {
		t.Fatal("unbounded message command")
	}
}
