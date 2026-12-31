package repo

import (
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func TestNormalizeAccounts(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,normalized_email,updated_at) VALUES
 ('1','A.b+tag@googlemail.com',NULL,'2023-01-01'),('2','ab@gmail.com','ab@gmail.com','2023-01-01'),
 ('3','A@ME.com','A@ME.com','2023-01-01'),('4','a@icloud.com','a@icloud.com','2023-01-01')`)
	dry, err := s.BackfillAccountEmails(ctx, 2, false)
	if err != nil || dry.Scanned != 4 || dry.Changed != 2 || dry.Skipped != 0 || len(dry.Duplicates) != 0 {
		t.Fatal(dry, err)
	}
	actual, err := s.BackfillAccountEmails(ctx, 1, true)
	if err != nil || actual.Scanned != 4 || actual.Changed != 2 || len(actual.Duplicates) != 4 || actual.Duplicates[0].Normalized != "a@icloud.com" {
		t.Fatal(actual, err)
	}
	if r, err := s.BackfillAccountEmails(ctx, 5, true); err != nil || r.Changed != 0 || len(r.Duplicates) != 4 {
		t.Fatal(r, err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM accounts WHERE updated_at='2023-01-01'").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	q := sqlc.New(db)
	page, err := q.AccountNormalizationPage(ctx, sqlc.AccountNormalizationPageParams{BatchSize: 1})
	if err != nil || len(page) != 1 {
		t.Fatal(page, err)
	}
	pgtest.Exec(t, db, "UPDATE accounts SET email='different@example.com',normalized_email='different@example.com' WHERE id=$1", page[0].ID)
	changes, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := q.RepairAccountNormalization(ctx, changes); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
