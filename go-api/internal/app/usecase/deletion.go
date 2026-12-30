package usecase

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type UploadCleaner interface {
	CleanDeletionUploads(context.Context, domain.Deletion) (bool, error)
}

type DeletionWorker struct {
	Apps        domain.Deletions
	Uploads     UploadCleaner
	Objects     blob.Store
	ClearAccess func(ctx context.Context, tenant, app string) error
}

var errTraceBatch = errors.New("trace deletion batch full")

// Trace keys belong to one app directory and have no tenant component.
func (w DeletionWorker) traces(ctx context.Context, job domain.Deletion) (bool, error) {
	owned, err := w.Apps.OwnsTraceFiles(ctx, job)
	if err != nil || !owned {
		return err == nil, err
	}
	dir := "ops_trace/" + job.App
	deleted := 0
	err = w.Objects.Visit(ctx, dir, func(names []string) error {
		for _, name := range names {
			if name == "." || name == ".." || name == "" || name != path.Base(name) {
				return blob.ErrKey
			}
			if err := w.Objects.Remove(ctx, dir+"/"+name); err != nil {
				return err
			}
			deleted++
			if deleted == 100 {
				return errTraceBatch
			}
		}
		return nil
	})
	if errors.Is(err, errTraceBatch) {
		return false, nil
	}
	return err == nil, err
}

func (w DeletionWorker) clean(ctx context.Context, job domain.Deletion) (bool, error) {
	if n, err := w.Apps.CleanDeletionFiles(ctx, job, w.Objects.Remove); err != nil || n > 0 {
		return false, err
	}
	if done, err := w.traces(ctx, job); err != nil || !done {
		return false, err
	}
	if done, err := w.Apps.CleanDeletionData(ctx, job); err != nil || !done {
		return false, err
	}
	if done, err := w.Uploads.CleanDeletionUploads(ctx, job); err != nil || !done {
		return false, err
	}
	// Keep the durable claim until the control plane acknowledges removal.
	if w.ClearAccess != nil {
		if err := w.ClearAccess(ctx, job.Tenant, job.App); err != nil {
			return false, err
		}
	}
	return w.Apps.FinishDeletion(ctx, job)
}

func (w DeletionWorker) Run(ctx context.Context, logger *slog.Logger) error {
	var nextPurge time.Time
	for ctx.Err() == nil {
		if !time.Now().Before(nextPurge) {
			_, err := w.Apps.PurgeArchivedAgents(ctx)
			if err != nil && ctx.Err() == nil {
				logger.Warn("archived Agent cleanup failed")
			}
			nextPurge = time.Now().Add(15 * time.Second)
		}
		job, err := w.Apps.ClaimDeletion(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Error("application cleanup claim failed")
		}
		if err != nil || job.Lease == "" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		// Leave headroom in the two-minute lease to record the retry, including
		// when shutting down with an unfinished batch.
		work, cancel := context.WithTimeout(ctx, 100*time.Second)
		done, err := w.clean(work, job)
		cancel()
		if done || errors.Is(err, domain.ErrDeletionExpired) {
			continue
		}
		delay := 0
		if err != nil && ctx.Err() == nil {
			delay = min(300, 1<<min(9, job.Attempt))
			logger.Warn("application cleanup retry", "app", job.App, "tenant", job.Tenant, "attempt", job.Attempt, "delay_seconds", delay)
		}
		release, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = w.Apps.ReleaseDeletion(release, job, delay)
		stop()
		if err != nil && !errors.Is(err, domain.ErrDeletionExpired) {
			logger.Error("application cleanup release failed", "app", job.App)
		}
	}
	return ctx.Err()
}

// Network cleanup is independent of local file reclamation. A missing
// binding is already clean, including after a lost acknowledgement.
func (w DeletionWorker) RunNetworkCleanup(ctx context.Context, cloud commercial.NetworkPolicies, logger *slog.Logger) error {
	for ctx.Err() == nil {
		job, err := w.Apps.ClaimNetworkCleanup(ctx)
		if err != nil || job.Lease == "" {
			if err != nil && ctx.Err() == nil {
				logger.Error("network binding cleanup claim failed")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		work, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err = cloud.CleanupNetworkBinding(work, job.Tenant, job.App)
		cancel()
		var delay int32
		if err != nil {
			delay = int32(min(600, 15<<min(6, max(0, job.Attempt-1))))
			if job.Attempt >= 25 {
				logger.Error("network binding cleanup retries exhausted", "tenant", job.Tenant, "app", job.App)
			} else {
				logger.Warn("network binding cleanup retry", "tenant", job.Tenant, "app", job.App, "attempt", job.Attempt, "delay_seconds", delay)
			}
		}
		done, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = w.Apps.SettleNetworkCleanup(done, job, delay)
		stop()
		if err != nil && !errors.Is(err, domain.ErrDeletionExpired) {
			logger.Error("network binding cleanup settlement failed", "app", job.App)
		}
	}
	return ctx.Err()
}
