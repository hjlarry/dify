package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

var errArchiveChanged = errors.New("workflow archive changed or lease expired")

// Downloads and deletions have independent consumers and share the same
// renewable month lock. No database transaction spans object-store I/O.
func (s *Service) RunArchives(ctx context.Context, logger *slog.Logger) error {
	group, ctx := errgroup.WithContext(ctx)
	for _, run := range []func(context.Context, *slog.Logger) error{s.archiveDeletions, s.archiveDownloads} {
		group.Go(func() error {
			tick := time.NewTicker(2 * time.Second)
			defer tick.Stop()
			for {
				if err := run(ctx, logger); err != nil && ctx.Err() == nil {
					logger.Warn("workflow archive queue unavailable")
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-tick.C:
				}
			}
		})
	}
	return group.Wait()
}

func (s *Service) archiveDeletions(ctx context.Context, logger *slog.Logger) error {
	months, err := s.Apps.PendingArchiveDeletions(ctx)
	if err != nil {
		return err
	}
	for _, month := range months {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ok, err := s.Apps.WithArchiveMonth(ctx, month, func(ctx context.Context, renew func() bool) error {
			rows, err := s.Apps.ClaimArchiveDeletion(ctx, month)
			if err != nil || len(rows) == 0 {
				return err
			}
			check := func() error {
				if !renew() {
					return errArchiveChanged
				}
				return nil
			}
			purgeErr := s.Archives.Purge(ctx, month, rows, check)
			if err := check(); err != nil {
				return err
			}
			if err := s.Apps.FinishArchiveDeletion(ctx, month, rows, purgeErr == nil); err != nil {
				return err
			}
			return purgeErr
		})
		if ok || err != nil {
			logger.Info("workflow archive deletion", "audit", true, "tenant_id", month.Tenant, "month", month.Period.String(), "completed", err == nil)
		}
	}
	return nil
}

func (s *Service) archiveDownloads(ctx context.Context, logger *slog.Logger) error {
	jobs, err := s.Apps.DueArchives(ctx)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		month := archive.WorkspaceMonth{Tenant: job.Tenant, Period: job.Period}
		_, err := s.Apps.WithArchiveMonth(ctx, month, func(ctx context.Context, renew func() bool) error {
			t, err := s.Apps.ClaimArchive(ctx, job)
			if err != nil || t.Status != archive.Processing {
				return err
			}
			return s.prepareArchive(ctx, t, renew)
		})
		if err != nil && ctx.Err() == nil {
			logger.Warn("workflow archive download interrupted", "tenant_id", job.Tenant, "download_id", job.ID)
		}
	}
	return nil
}

func (s *Service) prepareArchive(ctx context.Context, t archive.Task, renew func() bool) error {
	check := func() error {
		if !renew() {
			return errArchiveChanged
		}
		current, err := s.Apps.ArchiveDownloads(ctx, t.Tenant, []string{t.ID})
		if err != nil {
			return err
		}
		now := current[t.ID]
		if now.Status != archive.Processing || now.Job != t.Job || now.Execution != t.Execution {
			return errArchiveChanged
		}
		return nil
	}
	rows, err := s.Apps.ArchiveIndex(ctx, t.Tenant, t.Period)
	var size int64
	if err == nil {
		size, err = s.Archives.Prepare(ctx, t, rows, check)
		// A delete request can commit during the upload. Never publish its
		// result even though physical removal waits for this lease.
		if err == nil {
			rows, err = s.Apps.ArchiveIndex(ctx, t.Tenant, t.Period)
			if _, ok := t.Select(rows); !ok && err == nil {
				err = errArchiveChanged
			}
		}
		if err == nil {
			err = check()
		}
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if e := s.Archives.Discard(cleanup, t); e != nil {
				err = errors.Join(err, e)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err != nil {
		return errors.Join(err, s.Apps.FinishArchive(ctx, t.Fail("Failed to prepare workflow run archive.", now)))
	}
	// A timeout while saving the terminal state is ambiguous. A retry
	// receives a distinct key, and the month cleanup owns orphaned ZIPs.
	return s.Apps.FinishArchive(ctx, t.Complete(size, now))
}
