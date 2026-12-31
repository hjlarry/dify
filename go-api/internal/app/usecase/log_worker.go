package usecase

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// Each tenant has a FIFO queue and only its head can be claimed. Do not
// take a lease until a worker is free to begin processing the task.
func (s *Service) RunLogExports(ctx context.Context, parallel int, logger *slog.Logger) error {
	group, ctx := errgroup.WithContext(ctx)
	jobs := make(chan string)
	for range max(parallel, 1) {
		group.Go(func() error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case tenant := <-jobs:
					if err := s.processExport(ctx, tenant); err != nil && ctx.Err() == nil {
						logger.Warn("log export attempt failed", "tenant", tenant, "lease_lost", errors.Is(err, domain.ErrExportLease))
					}
				}
			}
		})
	}
	group.Go(func() error {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		var cursor uint64
		for {
			tenants, next, err := s.Apps.ExportTenants(ctx, cursor)
			if err == nil {
				for _, tenant := range tenants {
					select {
					case jobs <- tenant:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				cursor = next
				if cursor != 0 {
					continue
				}
			} else if ctx.Err() == nil {
				logger.Warn("log export queue scan failed")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		}
	})
	return group.Wait()
}

func (s *Service) processExport(ctx context.Context, tenant string) error {
	task, err := s.Apps.ClaimExport(ctx, tenant)
	if err != nil || task.ID == "" {
		return err
	}
	if err = s.executeExport(ctx, task, 30*time.Second); err != nil {
		return err
	}
	if s.exportMailAvailable() {
		_, err = s.enqueueExportMail(ctx, task, "queue")
	}
	return err
}

func (s *Service) executeExport(ctx context.Context, task domain.ExportTask, interval time.Duration) error {
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var written atomic.Int64
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-tick.C:
				progress := domain.ExportProgress{Stage: "preparing", Rows: written.Load()}
				if progress.Rows > 0 {
					progress.Stage = "writing"
				}
				if err := s.renewExport(work, task, progress); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	err := s.writeExport(work, task, &written)
	cancel(nil)
	<-stopped
	// An interrupted process leaves the attempt reclaimable. Only a live
	// owner may record a producer failure or publish the uploaded object.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if cause := context.Cause(work); errors.Is(cause, domain.ErrExportLease) {
		if err == nil {
			s.removeSupersededExport(ctx, task)
		}
		return cause
	}
	if errors.Is(err, domain.ErrExportLease) {
		return err
	}
	if err != nil {
		_, finishErr := s.Apps.FinishExport(ctx, task, false)
		return errors.Join(err, finishErr)
	}
	task.Progress = &domain.ExportProgress{Stage: "uploading", Rows: written.Load()}
	_, err = s.Apps.FinishExport(ctx, task, true)
	if errors.Is(err, domain.ErrExportLease) {
		s.removeSupersededExport(ctx, task)
	}
	return err
}

func (s *Service) renewExport(ctx context.Context, t domain.ExportTask, p domain.ExportProgress) error {
	ok, err := s.Apps.RenewExport(ctx, t, p)
	if err != nil {
		return errors.Join(domain.ErrExportLease, domain.ErrExportUnavailable)
	}
	if !ok {
		return domain.ErrExportLease
	}
	return nil
}

func (s *Service) writeExport(ctx context.Context, t domain.ExportTask, written *atomic.Int64) error {
	if s.ExportStorage == nil {
		return domain.ErrExportUnavailable
	}
	f, err := os.CreateTemp("", "dify-export-*.csv")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	if err = s.WriteLogCSV(ctx, t, f, written); err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = s.renewExport(ctx, t, domain.ExportProgress{Stage: "uploading", Rows: written.Load()}); err != nil {
		return err
	}
	return s.ExportStorage.CreateFrom(ctx, t.ObjectKey(), f)
}

// WriteLogCSV streams the same schema and rows for a qualified local
// operator target and for a queued Console task. Callers publish only
// after the entire stream has flushed successfully.
func (s *Service) WriteLogCSV(ctx context.Context, t domain.ExportTask, dst io.Writer, written *atomic.Int64) error {
	sc := domain.Scope{Tenant: t.Tenant, Account: t.Account}
	app, err := s.Apps.ExportTarget(ctx, sc, t.Kind, t.Target)
	if err != nil {
		return err
	}
	sc.App = app.App
	csv, err := domain.ExportCSV(t.Kind, t.Target, app.Mode)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(dst, 64*1024)
	if _, err = w.WriteString(csv.Header()); err != nil {
		return err
	}
	visit := func(row domain.LogRow) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := w.WriteString(csv.Line(row)); err != nil {
			return err
		}
		written.Add(1)
		return nil
	}
	switch t.Kind {
	case "workflow":
		_, err = s.Apps.WorkflowExport(ctx, sc, t.Filters, visit)
	case "conversation":
		_, err = s.Apps.ConversationExport(ctx, sc, app.Mode, t.Filters, visit)
	case "agent":
		sc.Agent = t.Target
		// Caller IDs were admitted and captured at submission. Resolve the
		// opaque source against this tenant and target without a browser session.
		selection, e := s.agentExportSelection(ctx, sc, t.Filters, false, func(ctx context.Context, sc domain.Scope) ([]domain.LogIdentity, error) {
			return s.Apps.AgentLogCallers(ctx, sc, domain.Filter{Unrestricted: true})
		})
		if e != nil {
			return e
		}
		err = s.Apps.AgentExport(ctx, sc, selection, visit)
	}
	if err != nil {
		return err
	}
	return w.Flush()
}

// A timeout can follow a successful Redis write. Only remove our own
// upload when another attempt has demonstrably superseded it.
func (s *Service) removeSupersededExport(ctx context.Context, t domain.ExportTask) {
	next, err := s.Apps.GetExport(ctx, domain.Scope{Tenant: t.Tenant, Account: t.Account}, t.Kind, t.Target, t.ID)
	if err == nil && next.Attempt > t.Attempt {
		_ = s.ExportStorage.Remove(ctx, t.ObjectKey())
	}
}
