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
