package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type Deliveries interface {
	Record(context.Context, domain.Delivery) (domain.Delivery, error)
	Reject(context.Context, domain.Delivery, string, string, bool) error
	Due(context.Context, time.Time, int) ([]domain.Delivery, error)
	Interrupted(context.Context, int) ([]domain.Delivery, error)
}

type Workflows interface {
	Submit(context.Context, workflow.Request) (run.Execution, error)
}

type Dispatcher struct {
	Store     Deliveries
	Workflows Workflows
}

func (s Dispatcher) Dispatch(ctx context.Context, d domain.Delivery) error {
	event, err := s.Store.Record(ctx, d)
	if err != nil {
		return err
	}
	return s.Deliver(ctx, event)
}

// Deliver links the log to the pinned workflow job under the admission
// lock. A cancelled process leaves the original pending row for recovery.
func (s Dispatcher) Deliver(ctx context.Context, d domain.Delivery) error {
	p := run.Principal{Tenant: d.Tenant, App: d.App, User: d.Actor, Role: strings.ReplaceAll(d.Role, "_", "-")}
	_, err := s.Workflows.Submit(ctx, workflow.Request{
		Target: run.Target{Principal: p, Workflow: d.Workflow}, Task: d.Task, TriggerLog: d.Log, TriggerReservation: d.Reservation,
		Origin: "trigger", Trigger: strings.TrimPrefix(d.Kind, "trigger-"), Entry: d.Node, Inputs: d.Inputs, Session: d.Session,
	})
	if err == nil || ctx.Err() != nil {
		return err
	}
	status, reason := "failed", "Failed to dispatch workflow."
	if errors.Is(err, commercial.ErrQuotaExceeded) {
		status, reason = "rate_limited", "Quota limit reached."
	}
	return errors.Join(err, s.Store.Reject(ctx, d, status, reason, errors.Is(err, execution.ErrTriggerQuota)))
}

type Poller struct {
	Dispatcher
	Enabled           bool
	Batch, MaxPerTick int
	Interval          time.Duration
}

// Poll uses one UTC cutoff for the entire tick. A long poll never admits
// the same plan a second time, even if another minute passes mid-batch.
func (p Poller) Poll(ctx context.Context, now time.Time) (int, error) {
	size := p.Batch
	if size < 1 {
		size = 100
	}
	size = min(size, 1<<31-1)
	if p.MaxPerTick > 0 {
		size = min(size, p.MaxPerTick)
	}
	total := 0
	var failures []error
	deliver := func(events []domain.Delivery) {
		for _, event := range events {
			if ctx.Err() != nil {
				return
			}
			if err := p.Deliver(ctx, event); err != nil {
				failures = append(failures, fmt.Errorf("trigger %s: %w", event.Log, err))
			}
			total++
		}
	}
	recovered, err := p.Store.Interrupted(ctx, size)
	if err != nil {
		return 0, err
	}
	deliver(recovered)
	for p.Enabled && ctx.Err() == nil && (p.MaxPerTick <= 0 || total < p.MaxPerTick) {
		if p.MaxPerTick > 0 {
			size = min(size, p.MaxPerTick-total)
		}
		jobs, err := p.Store.Due(ctx, now, size)
		if err != nil {
			failures = append(failures, err)
			break
		}
		deliver(jobs)
		if len(jobs) < size {
			break
		}
	}
	return total, errors.Join(append(failures, ctx.Err())...)
}

func (p Poller) Run(ctx context.Context, logger *slog.Logger) error {
	if p.Interval <= 0 {
		p.Interval = time.Minute
	}
	tick := time.NewTicker(p.Interval)
	defer tick.Stop()
	for {
		if _, err := p.Poll(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
			logger.Error("trigger dispatch failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
