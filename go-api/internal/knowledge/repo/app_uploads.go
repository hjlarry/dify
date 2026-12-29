package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// CleanDeletionUploads advances one batch, retaining the end users as the
// ownership proof until the caller has observed an empty scan. The pending
// keys and cursor commit with the metadata delete, before any removal.
func (s *Store) CleanDeletionUploads(ctx context.Context, job app.Deletion) (bool, error) {
	var keys []string
	var done bool
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		keys, err = q.LockAppDeletion(ctx, sqlc.LockAppDeletionParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease})
		if errors.Is(err, pgx.ErrNoRows) {
			return app.ErrDeletionExpired
		}
		if err != nil || len(keys) > 0 {
			return err
		}
		candidates, err := q.AppUploadCandidates(ctx, sqlc.AppUploadCandidatesParams{Tenant: job.Tenant, App: job.App})
		if err != nil {
			return err
		}
		if len(candidates) == 0 {
			done = true
			return nil
		}
		keys, err = s.unowned(ctx, q, job.Tenant, job.App, candidates)
		if err != nil {
			return err
		}
		if keys == nil {
			keys = []string{}
		}
		n, err := q.StageAppUploads(ctx, sqlc.StageAppUploadsParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease, Keys: keys, AfterID: candidates[len(candidates)-1]})
		if err == nil && n != 1 {
			return app.ErrDeletionExpired
		}
		return err
	})
	if err != nil || len(keys) == 0 {
		return done && err == nil, err
	}
	for _, key := range keys {
		if !domain.UploadKey(job.Tenant, key) {
			return false, domain.ErrFile
		}
		if err = s.Objects.Remove(ctx, key); err != nil {
			return false, err
		}
	}
	n, err := sqlc.New(s.Pool).AcknowledgeAppUploads(ctx, sqlc.AcknowledgeAppUploadsParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease, Keys: keys})
	if err == nil && n != 1 {
		return false, app.ErrDeletionExpired
	}
	return false, err
}
