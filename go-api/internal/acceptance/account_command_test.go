package acceptance_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAccountBackfillCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,status) VALUES('A','a.b+one@googlemail.com','active'),('B','ab@gmail.com','banned')`)
	const command = "backfill-account-normalized-email"
	for _, tc := range []struct {
		apply           bool
		changed, groups string
	}{{false, "2", "0"}, {true, "2", "1"}, {true, "0", "1"}} {
		args := []string{command, "--batch-size", "1"}
		if tc.apply {
			args = append(args, "--apply")
		}
		out := d.run("worker", args...)
		if !strings.Contains(out, `"changed":`+tc.changed) || !strings.Contains(out, `"duplicate_groups":`+tc.groups) || tc.apply && !strings.Contains(out, `"status":"banned"`) {
			t.Fatal(out)
		}
	}
}
