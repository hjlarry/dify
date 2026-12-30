package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type TraceExporter interface {
	Export(ctx context.Context, provider string, dest telemetry.Destination, project string, tree domain.TraceTree) domain.TraceExportResult
}

type TraceWorker struct {
	Queue                                   domain.TraceQueue
	Vault                                   provider.Vault
	Exporter                                TraceExporter
	Lease, Wait                             time.Duration
	MaxAttempts, RetentionDays, Parallelism int
	Reconcile                               bool
}

func (w TraceWorker) Run(ctx context.Context, logger *slog.Logger) error {
	if w.Queue == nil || w.Exporter == nil || w.Vault == nil || w.Lease < time.Second || w.Wait <= 0 || w.MaxAttempts <= 0 || w.RetentionDays <= 0 {
		return errors.New("invalid application trace worker configuration")
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var next time.Time
	for ctx.Err() == nil {
		full := w.Reconcile && !time.Now().Before(next)
		if full {
			next = time.Now().Add(30 * time.Second)
		}
		if err := w.Poll(ctx, full); err != nil && ctx.Err() == nil {
			// The database and the egress client can contain destination information.
			logger.Warn("application trace poll failed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return ctx.Err()
}

// Poll commits each claim independently. Neither the polling connection nor
// a row lock remains held while waiting on the remote service.
func (w TraceWorker) Poll(ctx context.Context, full bool) error {
	var recovery error
	if full {
		recovery = w.recoverTerminals(ctx)
	}
	refs, err := w.Queue.PendingTraces(ctx, w.Wait, w.Lease, full)
	if err != nil {
		return errors.Join(recovery, err)
	}
	var group errgroup.Group
	group.SetLimit(max(1, w.Parallelism))
	for _, ref := range refs {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error { return w.deliver(ctx, ref) })
	}
	err = errors.Join(recovery, group.Wait())
	if full && ctx.Err() == nil {
		err = errors.Join(err, w.Queue.PurgeTraces(ctx, time.Now().UTC().AddDate(0, 0, -w.RetentionDays)))
	}
	return err
}

func (w TraceWorker) deliver(ctx context.Context, ref domain.TraceRunRef) error {
	token := uuid.NewString()
	ok, err := w.Queue.ClaimTrace(ctx, ref, token, w.Wait, w.Lease)
	if !ok || err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(w.Lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-ticker.C:
				owned, err := w.Queue.RenewTrace(work, ref, token)
				if err == nil && !owned {
					cancel()
					return
				}
			}
		}
	}()
	result := w.export(work, ref, token)
	cancel()
	<-done
	// A shutdown after a successful POST must still persist the acknowledgment.
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	return w.Queue.FinishTrace(finish, ref, token, result, w.MaxAttempts)
}

func (w TraceWorker) export(ctx context.Context, ref domain.TraceRunRef, token string) domain.TraceExportResult {
	e, err := w.Queue.ClaimedTrace(ctx, ref, token)
	if err != nil {
		return domain.TraceExportResult{Outcome: domain.TraceRetryable}
	}
	tree, code := e.ExportTree()
	if code != "" {
		return domain.TraceExportResult{Code: code}
	}
	keys := domain.TraceSecrets(e.Provider)
	if len(keys) == 0 {
		return domain.TraceExportResult{Code: "tracing_provider_unavailable"}
	}
	values, err := w.Vault.Decrypt(ctx, ref.Tenant, string(e.Config), keys)
	if ctx.Err() != nil {
		return domain.TraceExportResult{Outcome: domain.TraceRetryable}
	}
	if err != nil {
		return domain.TraceExportResult{Code: "tracing_config_unreadable"}
	}
	dest, err := traceEndpoint(e.Provider, values)
	if err != nil {
		return domain.TraceExportResult{Code: "tracing_config_unreadable"}
	}
	// Check ownership again before the first irreversible write, after
	// potentially expensive normalization and tenant key loading.
	if owned, err := w.Queue.RenewTrace(ctx, ref, token); err != nil || !owned {
		return domain.TraceExportResult{Outcome: domain.TraceRetryable}
	}
	project := domain.TraceProjectURL(e.Provider, values)
	return w.Exporter.Export(ctx, e.Provider, dest, project, tree)
}
