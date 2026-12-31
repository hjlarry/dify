package usecase

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Worker struct {
	Service     *Service
	Logger      *slog.Logger
	Lease       time.Duration
	Parallelism int
}

var jobKinds = []string{"ingest", "refresh", "purge", "summary", "csv", "files", "vector_usage"}

func (w Worker) execute(ctx context.Context, j domain.Job) (err error) {
	defer func() {
		if recover() != nil {
			// Panics from third-party libraries may contain document text or credentials.
			err = errors.New("knowledge worker interrupted a job")
		}
	}()
	switch j.Kind {
	case "vector_usage":
		return w.Service.refreshVectorUsage(ctx, j)
	case "ingest":
		return w.Service.Ingest(ctx, j)
	case "refresh", "purge":
		return w.Service.Refresh(ctx, j)
	case "summary":
		return w.Service.Summarize(ctx, j)
	case "csv":
		return w.Service.ImportCSV(ctx, j)
	case "files":
		return w.Service.CleanFiles(ctx, j)
	}
	return domain.ErrLease
}

func jobFailure(j domain.Job, err error) (string, time.Duration) {
	if j.Kind == "vector_usage" {
		if j.Attempt >= 4 {
			return "Vector usage refresh retries exhausted.", 0
		}
		return "Vector usage refresh is pending.", 30 * time.Second << max(j.Attempt-1, 0)
	}
	backoff := time.Second << min(max(j.Attempt-1, 0), 8)
	if j.Kind == "purge" || j.Kind == "files" {
		// A tombstone may be the only surviving record of a file or node.
		return "Cleanup is pending.", backoff
	}
	var quota domain.VectorLimit
	switch {
	case errors.As(err, &quota):
		return quota.Error(), 0
	case errors.Is(err, domain.ErrNoChunks):
		return "No readable segments were extracted.", 0
	case errors.Is(err, domain.ErrScope), errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrResourceScope):
		return "The indexing actor no longer has access.", 0
	case errors.Is(err, domain.ErrVectorPending) && j.Attempt < 180:
		return "Workspace vector storage is being provisioned.", 5 * time.Second
	}
	if j.Attempt >= 3 {
		backoff = 0
	}
	switch {
	case errors.Is(err, domain.ErrVectorUsage):
		return domain.ErrVectorUsage.Error(), backoff
	case errors.Is(err, domain.ErrVectorReservation):
		return domain.ErrVectorReservation.Error(), backoff
	case errors.Is(err, domain.ErrVectorStore), errors.Is(err, domain.ErrVectorRoute), errors.Is(err, domain.ErrVectorPending):
		return "The vector store is unavailable.", backoff
	case errors.Is(err, domain.ErrEmbedding):
		return "The embedding model returned unusable vectors.", backoff
	case errors.Is(err, domain.ErrIndexChanged):
		return "Document or index settings changed.", backoff
	case j.Kind == "summary" || j.Details["summary_node"] != nil:
		return "Summary generation or indexing failed.", backoff
	case j.Kind == "csv":
		return "Could not import segments.", backoff
	}
	return "Knowledge indexing failed.", backoff
}

func (w Worker) heartbeat(ctx context.Context, cancel context.CancelCauseFunc, j domain.Job, ttl time.Duration, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(ttl / 3)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			renew, stop := context.WithTimeout(ctx, ttl/3)
			err := w.Service.Store.Renew(renew, j, ttl)
			stop()
			if err != nil {
				cancel(err)
				return
			}
		}
	}
}

// RunOnce returns after both the job and its lease renewal goroutine exit.
// Committing a phase transition consumes the lease. A concurrent renewal
// that sees that committed transition cannot turn success into redelivery.
func (w Worker) RunOnce(ctx context.Context) (bool, error) {
	ttl := w.Lease
	if ttl <= 0 {
		ttl = 90 * time.Second
	}
	ttl = max(ttl, 30*time.Millisecond)
	store := w.Service.Store
	j, found, err := store.Claim(ctx, jobKinds, ttl)
	if err != nil || !found {
		return found, err
	}
	work, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go w.heartbeat(work, cancel, j, ttl, done)
	err = w.execute(work, j)
	cause := context.Cause(work)
	cancel(nil)
	<-done
	if err == nil {
		return true, nil
	}
	if cause != nil {
		return true, cause
	}
	if errors.Is(err, domain.ErrLease) {
		return true, err
	}
	reason, delay := jobFailure(j, err)
	if w.Logger != nil {
		w.Logger.Warn("knowledge job failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempt, "retry_in", delay, "reason", reason)
	}
	if delay > 0 {
		return true, store.Retry(ctx, j, delay, reason)
	}
	return true, store.FailJob(ctx, j, reason)
}

func (w Worker) Run(ctx context.Context) error {
	// Verify that the additional queue migration was applied before accepting work.
	if err := w.Service.Store.ExpireReports(ctx); err != nil {
		return err
	}
	var workers sync.WaitGroup
	if w.Service.Transfers != nil {
		workers.Go(func() { w.cleanTransfers(ctx) })
	}
	for range max(1, w.Parallelism) {
		workers.Go(func() {
			for ctx.Err() == nil {
				found, err := w.RunOnce(ctx)
				if err == nil && found {
					continue
				}
				wait := 250 * time.Millisecond
				if err != nil {
					if w.Logger != nil && ctx.Err() == nil {
						w.Logger.Warn("could not claim or finalize a knowledge job")
					}
					wait = time.Second
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		})
	}
	defer workers.Wait()
	sweep := time.NewTicker(time.Minute)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sweep.C:
			if err := w.Service.Store.ExpireReports(ctx); err != nil && w.Logger != nil {
				w.Logger.Warn("could not expire knowledge import reports")
			}
		}
	}
}

func (w Worker) cleanTransfers(ctx context.Context) {
	purge := time.NewTicker(10 * time.Minute)
	sweep := time.NewTicker(24 * time.Hour)
	defer purge.Stop()
	defer sweep.Stop()
	report := func(err error) {
		if err != nil && ctx.Err() == nil && w.Logger != nil {
			w.Logger.Warn("could not clean temporary file transfers")
		}
	}
	report(w.Service.Transfers.Purge(ctx, 100))
	for {
		select {
		case <-ctx.Done():
			return
		case <-purge.C:
			report(w.Service.Transfers.Purge(ctx, 100))
		case <-sweep.C:
			report(w.Service.Transfers.Sweep(ctx))
		}
	}
}
