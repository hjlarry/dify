package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type NormalizationReport struct {
	Scanned, Changed, Skipped int64
	Duplicates                []sqlc.DuplicateAccountEmailsRow
}

// BackfillAccountEmails is a keyset scan. Each page has a single atomic
// update matching the delivery address that was read. Do not change the
// account's updated_at or merge accounts sharing a normalized value.
func (s *Store) BackfillAccountEmails(ctx context.Context, batch int32, apply bool) (NormalizationReport, error) {
	var r NormalizationReport
	if batch <= 0 {
		return r, errors.New("batch size must be positive")
	}
	q := sqlc.New(s.pool)
	p := sqlc.AccountNormalizationPageParams{BatchSize: batch}
	for {
		page, err := q.AccountNormalizationPage(ctx, p)
		if err != nil {
			return r, err
		}
		r.Scanned += int64(len(page))
		var changes []sqlc.AccountNormalizationPageRow
		for _, row := range page {
			normalized := domain.NormalizedEmail(row.Email)
			if !row.Missing && normalized == row.Normalized {
				continue
			}
			row.Normalized = normalized
			changes = append(changes, row)
		}
		n := int64(len(changes))
		if apply && n > 0 {
			payload, err := json.Marshal(changes)
			if err != nil {
				return r, err
			}
			n, err = q.RepairAccountNormalization(ctx, payload)
			if err != nil {
				return r, err
			}
			r.Skipped += int64(len(changes)) - n
		}
		r.Changed += n
		if len(page) < int(batch) {
			break
		}
		p.AfterID = page[len(page)-1].ID
	}
	var err error
	r.Duplicates, err = q.DuplicateAccountEmails(ctx)
	return r, err
}
