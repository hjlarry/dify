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
	return domain.Deletion{Tenant: r.Tenant, App: r.App, Lease: r.Lease, Attempt: int(r.Attempt)}, nil
}

func (s *Store) ReleaseDeletion(ctx context.Context, job domain.Deletion, delaySeconds int) error {
	n, err := sqlc.New(s.Pool).ReleaseAppDeletion(ctx, sqlc.ReleaseAppDeletionParams{Tenant: job.Tenant, App: job.App,
		Lease: job.Lease, DelaySeconds: int32(delaySeconds)})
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

// CleanDeletionData runs after file cleanup. Preserve run IDs until all
// nested executions are gone. A full batch yields to the next worker.
func (s *Store) CleanDeletionData(ctx context.Context, job domain.Deletion) (bool, error) {
	done := false
	err := s.withDeletion(ctx, job, func(q *sqlc.Queries) error {
		n, err := q.DeleteAppMessageBatch(ctx, job.App)
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppConversationBatch(ctx, sqlc.DeleteAppConversationBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppFormBatch(ctx, sqlc.DeleteAppFormBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppTraceBatch(ctx, sqlc.DeleteAppTraceBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppTriggerLogBatch(ctx, sqlc.DeleteAppTriggerLogBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppExecutionBatch(ctx, sqlc.DeleteAppExecutionBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppRunBatch(ctx, sqlc.DeleteAppRunBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppSelectionBatch(ctx, sqlc.DeleteAppSelectionBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.DeleteAppDefinitionBatch(ctx, sqlc.DeleteAppDefinitionBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		if err = q.DeleteAppMetadata(ctx, sqlc.DeleteAppMetadataParams{Tenant: job.Tenant, App: job.App}); err != nil {
			return err
		}
		done = true
		return nil
	})
	return done && err == nil, err
}

func (s *Store) OwnsTraceFiles(ctx context.Context, job domain.Deletion) (bool, error) {
	owns, err := sqlc.New(s.Pool).AppOwnsTraceFiles(ctx, sqlc.AppOwnsTraceFilesParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, domain.ErrDeletionExpired
	}
	return owns, err
}

// FinishDeletion drops the ownership records last. If a new upload appeared
// after the previous scan, return to the upload phase before deleting users.
func (s *Store) FinishDeletion(ctx context.Context, job domain.Deletion) (bool, error) {
	done := false
	err := s.withDeletion(ctx, job, func(q *sqlc.Queries) error {
		more, err := q.AppUploadCandidates(ctx, sqlc.AppUploadCandidatesParams{Tenant: job.Tenant, App: job.App})
		if err != nil || len(more) > 0 {
			return err
		}
		n, err := q.DeleteAppEndUserBatch(ctx, sqlc.DeleteAppEndUserBatchParams{Tenant: job.Tenant, App: job.App})
		if err != nil || n >= 500 {
			return err
		}
		n, err = q.FinishAppDeletion(ctx, sqlc.FinishAppDeletionParams{Tenant: job.Tenant, App: job.App, Lease: job.Lease})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrDeletionExpired
		}
		done = true
		return nil
	})
	return done && err == nil, err
}

func (s *Store) ClaimNetworkCleanup(ctx context.Context) (domain.Deletion, error) {
	r, err := sqlc.New(s.Pool).ClaimNetworkCleanup(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Deletion{}, nil
	}
	if err != nil {
		return domain.Deletion{}, err
	}
	return domain.Deletion{Tenant: r.Tenant, App: r.App, Lease: r.Lease, Attempt: int(r.Attempt)}, nil
}

func (s *Store) SettleNetworkCleanup(ctx context.Context, j domain.Deletion, retrySeconds int32) error {
	q := sqlc.New(s.Pool)
	var n int64
	var err error
	if retrySeconds == 0 {
		n, err = q.CompleteNetworkCleanup(ctx, sqlc.CompleteNetworkCleanupParams{Tenant: j.Tenant, App: j.App, Lease: j.Lease})
	} else {
		n, err = q.RetryNetworkCleanup(ctx, sqlc.RetryNetworkCleanupParams{Tenant: j.Tenant, App: j.App, Lease: j.Lease, DelaySeconds: retrySeconds})
	}
	if err == nil && n != 1 {
		return domain.ErrDeletionExpired
	}
	return err
}
