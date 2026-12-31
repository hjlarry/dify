package retention

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type DraftObjects interface {
	Kind() string
	Remove(context.Context, string) error
}

type Drafts struct {
	Pool    *pgxpool.Pool
	Objects DraftObjects
}

type DraftCounts struct {
	App              string
	Variables, Files int64
}

func (d Drafts) Orphans(ctx context.Context) ([]DraftCounts, error) {
	rows, err := sqlc.New(d.Pool).OrphanDraftCounts(ctx)
	if err != nil {
		return nil, err
	}
	counts := make([]DraftCounts, len(rows))
	for i, row := range rows {
		counts[i] = DraftCounts(row)
	}
	return counts, nil
}

// Cleanup is keyset-paged so a failure does not starve later rows.
// Failed offloads keep the complete chain from variable to storage key.
func (d Drafts) Clean(ctx context.Context, app string, batch int32) (DraftCounts, error) {
	result := DraftCounts{App: app}
	if batch < 1 || d.Objects == nil {
		return result, errors.New("invalid orphan cleanup configuration")
	}
	q := sqlc.New(d.Pool)
	p := sqlc.OrphanDraftBatchParams{App: app, BatchSize: batch}
	var first error
	for {
		rows, err := q.OrphanDraftBatch(ctx, p)
		if err != nil {
			return result, err
		}
		if len(rows) == 0 {
			return result, first
		}
		p.AfterID = rows[len(rows)-1].ID
		// Resolve object outcomes once even for shared file IDs.
		failures := map[string]bool{}
		done := rows[:0]
		drafts := map[string]bool{}
		objects := int64(0)
		for _, row := range rows {
			if row.Upload != "" {
				if _, known := failures[row.Upload]; !known {
					err := d.remove(ctx, row)
					if ctx.Err() != nil {
						return result, ctx.Err()
					}
					failures[row.Upload] = err != nil
					if err != nil && first == nil {
						first = err
					}
					if err == nil {
						objects++
					}
				}
				if failures[row.Upload] {
					continue
				}
			}
			if row.Draft != "" {
				drafts[row.Draft] = true
			}
			done = append(done, row)
		}
		if len(done) > 0 {
			data, err := json.Marshal(done)
			if err != nil {
				return result, err
			}
			err = pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
				n, err := sqlc.New(tx).FinishOrphanDraftBatch(ctx, sqlc.FinishOrphanDraftBatchParams{App: app, Done: data})
				if err != nil {
					return err
				}
				if n.Variables != int64(len(done)) || n.Files != int64(len(drafts)) || n.Objects != objects {
					return errors.New("orphaned draft references changed during cleanup")
				}
				return nil
			})
			if err != nil {
				return result, err
			}
			result.Variables += int64(len(done))
			result.Files += objects
		}
		if len(rows) < int(batch) {
			return result, first
		}
	}
}

func (d Drafts) remove(ctx context.Context, row sqlc.OrphanDraftBatchRow) error {
	if row.Storage != d.Objects.Kind() || !domain.UploadKey(row.Tenant, row.ObjectKey) {
		return errors.New("orphan upload does not match configured storage")
	}
	if err := d.Objects.Remove(ctx, row.ObjectKey); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
