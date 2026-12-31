package main

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestFreeLogFlags(t *testing.T) {
	const id = "55b66b98-05a1-429b-a57a-a13d90aa96d1"
	now := time.Date(2026, 5, 31, 1, 2, 3, 0, time.UTC)
	for _, args := range []string{"", "--tenant_ids=", "--tenant_ids bogus", "--all-tenants --batch=0", "--all-tenants --days=-1", "--all-tenants --tenant_ids " + id, "--days 9999999 --all-tenants"} {
		if _, err := parseFreeLogs(strings.Fields(args), now, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	o, err := parseFreeLogs([]string{"--tenant_ids", id, "--tenant-ids", id, "--dry-run"}, now, io.Discard)
	if err != nil || !o.dry || len(o.tenants) != 1 || o.tenants[0] != id || o.batch != 100 || !o.before.Equal(now.AddDate(0, 0, -30)) {
		t.Fatal(o, err)
	}
}
