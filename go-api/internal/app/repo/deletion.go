package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func deleteAndEnqueue(ctx context.Context, q *sqlc.Queries, tenant, app string) error {
	n, err := q.DeleteApp(ctx, sqlc.DeleteAppParams{Tenant: tenant, App: app})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrMissing
	}
	return q.StageAppDeletion(ctx, sqlc.StageAppDeletionParams{Tenant: tenant, App: app})
}

func (s *Store) ClaimDeletion(ctx context.Context) (domain.Deletion, error) {
	r, err := sqlc.New(s.Pool).ClaimAppDeletion(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Deletion{}, nil
	}
	if err != nil {
		return domain.Deletion{}, err
	}
	return domain.Deletion{Tenant: r.Tenant, App: r.App, Lease: r.Lease, Attempt: int(r.Attempt), UploadsAfter: r.UploadsAfter}, nil
}

func (s *Store) ReleaseDeletion(ctx context.Context, job domain.Deletion, delaySeconds int) error {
	n, err := sqlc.New(s.Pool).ReleaseAppDeletion(ctx, sqlc.ReleaseAppDeletionParams{Tenant: job.Tenant, App: job.App,
		Lease: job.Lease, AfterID: job.UploadsAfter, DelaySeconds: int32(delaySeconds)})
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrDeletionExpired
	}
	return nil
}

func (s *Store) withDeletion(ctx context.Context, job domain.Deletion, fn func(*sqlc.Queries) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.LockAppDeletion(ctx, sqlc.LockAppDeletionParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease})
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrDeletionExpired
		}
		if err != nil {
			return err
		}
		return fn(q)
	})
}

// CleanDeletionFiles removes a bounded batch. I/O runs without a connection
// checked out. Keep a failing object's source rows for redelivery, including
// after the process dies between an idempotent removal and metadata commit.
func (s *Store) CleanDeletionFiles(ctx context.Context, job domain.Deletion, remove func(context.Context, string) error) (int, error) {
	rows, err := sqlc.New(s.Pool).AppDeletionObjects(ctx, sqlc.AppDeletionObjectsParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease})
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	done := sqlc.ForgetAppDeletionObjectsParams{Tenant: job.Tenant, App: job.App}
	var failed error
	count := 0
	for _, r := range rows {
		if r.ObjectKey != "" {
			if err := remove(ctx, r.ObjectKey); err != nil {
				if ctx.Err() != nil {
					return 0, ctx.Err()
				}
				if failed == nil {
					failed = err
				}
				continue
			}
		}
		switch r.Kind {
		case "pause":
			done.Pauses = append(done.Pauses, r.ObjectID)
		case "tool":
			done.Tools = append(done.Tools, r.ObjectID)
		case "offload":
			done.Offloads = append(done.Offloads, r.ObjectID)
		case "draft":
			done.Drafts = append(done.Drafts, r.ObjectID)
		default:
			return 0, errors.New("unexpected app cleanup object")
		}
		if r.UploadID != "" {
			done.Uploads = append(done.Uploads, r.UploadID)
		}
		count++
	}
	if count > 0 {
		if err := s.withDeletion(ctx, job, func(q *sqlc.Queries) error { return q.ForgetAppDeletionObjects(ctx, done) }); err != nil {
			return 0, err
		}
	}
	return count, failed
}
