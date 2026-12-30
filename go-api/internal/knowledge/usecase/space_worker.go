package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type SpaceBroker interface {
	Claim(context.Context, string) (domain.SpaceJob, bool, error)
	Renew(context.Context, domain.SpaceJob) error
	Settle(context.Context, domain.SpaceJob, time.Duration) error
}
type SpaceExecutor interface {
	Execute(context.Context, string, *domain.SpaceDelivery) (domain.SpaceOutcome, error)
}

type SpaceWorker struct {
	Jobs      SpaceBroker
	Logger    *slog.Logger
	Timeout   time.Duration
	Heartbeat time.Duration
}

func spaceRetry(j domain.SpaceJob, result domain.SpaceOutcome, err error, now time.Time) time.Duration {
	if err == nil && result.Valid(j.Delivery != nil) {
		if j.Delivery == nil || result.Outcome != "retry" {
			return 0
		}
		return min(24*time.Hour, max(time.Second, time.UnixMilli(*result.RunAfter).Sub(now)))
	}
	if j.Delivery == nil && j.Retries >= 5 {
		return 0
	}
	delay := min(300*time.Second, 5*time.Second<<min(j.Retries, 6))
	if j.Expires > 0 && now.Add(delay).UnixMilli() >= j.Expires {
		return 0
	}
	return delay
}

// Wait for any in-flight renewal before acknowledging. If ownership is lost,
// terminate the executor and leave redelivery to the broker.
func (w SpaceWorker) execute(ctx context.Context, job domain.SpaceJob, engine SpaceExecutor) error {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan struct{})
	renewed := make(chan error, 1)
	go func() {
		tick := time.NewTicker(w.Heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-finished:
				renewed <- nil
				return
			case <-run.Done():
				renewed <- run.Err()
				return
			case <-tick.C:
				check, stop := context.WithTimeout(run, w.Heartbeat)
				err := w.Jobs.Renew(check, job)
				stop()
				if err != nil {
					cancel()
					renewed <- err
					return
				}
			}
		}
	}()
	var locator *domain.SpaceDelivery
	if job.Delivery != nil {
		// Delivery attempts belong to the broker. A publisher cannot skip attempts.
		current := *job.Delivery
		current.Attempts = job.Retries + 1
		locator = &current
	}
	bounded, stop := context.WithTimeout(run, w.Timeout)
	result, err := engine.Execute(bounded, job.Operation, locator)
	stop()
	close(finished)
	if leaseErr := <-renewed; leaseErr != nil {
		return leaseErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	retry := spaceRetry(job, result, err, time.Now())
	if err != nil || result.Outcome == "failed" || !result.Valid(locator != nil) {
		w.Logger.WarnContext(ctx, "KnowledgeFS executor did not complete work", "operation", job.Operation, "delivery", job.ID, "retry", retry)
	}
	return w.Jobs.Settle(ctx, job, retry)
}

func (w SpaceWorker) Run(ctx context.Context, queue string, engine SpaceExecutor) error {
	if w.Heartbeat <= 0 || w.Timeout <= 0 || w.Jobs == nil || engine == nil || queue == "" {
		return errors.New("invalid KnowledgeFS worker configuration")
	}
	if w.Logger == nil {
		w.Logger = slog.Default()
	}
	for ctx.Err() == nil {
		job, ok, err := w.Jobs.Claim(ctx, queue)
		if err == nil && ok {
			err = w.execute(ctx, job, engine)
			if err == nil {
				continue
			}
		}
		delay := 250 * time.Millisecond
		if err != nil && ctx.Err() == nil {
			w.Logger.WarnContext(ctx, "KnowledgeFS broker operation failed", "queue", queue)
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return ctx.Err()
}
