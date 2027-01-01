package usecase

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type CallQueue interface {
	DueCalls(context.Context, time.Duration) ([]string, error)
	InspectCall(context.Context, string) (domain.CallWork, error)
	ClaimCall(context.Context, domain.CallWork, domain.CallDecision) (domain.CallWork, error)
	ReadDispatch(context.Context, domain.CallPermit) (domain.CallWork, error)
	RejectCall(context.Context, domain.CallPermit, string) error
	StartCall(context.Context, domain.CallPermit, string) error
	UncertainCall(context.Context, domain.CallPermit, string, bool) error
	ReserveCallLookup(context.Context, domain.CallPermit, time.Duration, time.Duration) (bool, error)
	ObserveCall(context.Context, domain.CallPermit) (domain.CallObservation, error)
	AdvanceCall(context.Context, domain.CallObservation, string, time.Duration) error
	AppendCallProgress(context.Context, domain.CallPermit, []domain.CallDelta) error
	StopCall(context.Context, domain.CallParent, string, string) error
	RecordCallCancellation(context.Context, domain.CallPermit) error
	RecordExternalCall(context.Context, domain.CallPermit, domain.ExternalCallEvent) error
	FinishCall(context.Context, domain.CallPermit, domain.CallTerminal) error
}

type CallRuntime interface {
	DecideCall(context.Context, domain.CallWork) domain.CallDecision
	PrepareCall(context.Context, domain.CallWork) (domain.AgentRunRequest, error)
	CheckpointCall(context.Context, domain.CallWork, domain.AgentEvent) error
}

// ExternalCalls registers a durable transport command and binds execution_ref
// in one transaction. No external HTTP request is made by the Call worker.
type ExternalCalls interface {
	QueueExternalCall(context.Context, domain.CallWork) error
	ObserveExternalCall(context.Context, domain.CallWork, bool) (domain.ExternalCallEvent, error)
}

type CallWorker struct {
	External     ExternalCalls
	Queue        CallQueue
	Backend      domain.CallBackend
	Runtime      CallRuntime
	Lease, Retry time.Duration
}

// RunOnce does at most one submission and one nonblocking event read.
// A missing response can be recovered only through the original key.
func (w CallWorker) RunOnce(ctx context.Context, id string) error {
	work, err := w.Queue.InspectCall(ctx, id)
	if err != nil || work.ID == "" || !work.Record.Terminal.IsZero() {
		return err
	}
	switch {
	case work.Record.Status == "queued":
		decision := w.Runtime.DecideCall(ctx, work)
		decision.Lease, decision.Retry = w.Lease, w.Retry
		claimed, err := w.Queue.ClaimCall(ctx, work, decision)
		if err != nil || claimed.Token == "" {
			return err
		}
		return w.submit(ctx, claimed)
	case work.Token == "":
		return domain.ErrCallDispatch
	case work.Record.Execution == "":
		return w.recover(ctx, work)
	default:
		return w.observe(ctx, work.CallPermit)
	}
}

func (w CallWorker) submit(ctx context.Context, work domain.CallWork) error {
	d := work.CallPermit
	if !work.SubmissionAllowed(time.Now()) {
		return w.Queue.RejectCall(ctx, d, "parent_not_active")
	}
	if work.Record.Target.Kind == "external" {
		if w.External == nil {
			return w.Queue.RejectCall(ctx, d, "external_execution_unavailable")
		}
		err := w.External.QueueExternalCall(ctx, work)
		var denial domain.CallError
		if errors.As(err, &denial) {
			return w.Queue.RejectCall(ctx, d, string(denial))
		}
		return err
	}
	req, err := w.Runtime.PrepareCall(ctx, work)
	if err != nil {
		reason := "native_preparation_unavailable"
		var denial domain.CallError
		if errors.As(err, &denial) {
			reason = string(denial)
		}
		return w.Queue.RejectCall(ctx, d, reason)
	}
	req.Key = work.AdmissionKey()
	if req.Key == "" {
		return w.Queue.RejectCall(ctx, d, "native_execution_unavailable")
	}
	// Preparation can allocate a workspace or read attachments. Recheck the
	// claim and stop intent after that I/O, before the only create operation.
	current, err := w.Queue.ReadDispatch(ctx, d)
	if err != nil {
		if errors.Is(err, domain.ErrCallInactive) {
			return w.Queue.RejectCall(ctx, d, "parent_not_active")
		}
		return err
	}
	if current.Record.Execution != "" {
		return w.observe(ctx, d)
	}
	run, err := w.Backend.Create(ctx, req)
	if err != nil || run.ID == "" {
		if err = w.Queue.UncertainCall(ctx, d, "native_submission_unknown", true); err != nil {
			return err
		}
		current, err := w.Queue.InspectCall(ctx, d.ID)
		if err != nil || current.ID == "" || !current.Record.Terminal.IsZero() {
			return err
		}
		if current.Record.Execution != "" {
			return w.observe(ctx, d)
		}
		return w.recover(ctx, current)
	}
	return w.started(ctx, d, run.ID)
}

func (w CallWorker) started(ctx context.Context, d domain.CallPermit, run string) error {
	if err := w.Queue.StartCall(ctx, d, run); err != nil {
		return err
	}
	return w.observe(ctx, d)
}

func (w CallWorker) recover(ctx context.Context, work domain.CallWork) error {
	d := work.CallPermit
	reserved, err := w.Queue.ReserveCallLookup(ctx, d, w.Lease, w.Retry)
	if err != nil || !reserved {
		return err
	}
	if work.Record.Target.Kind == "external" {
		// Registration and binding are atomic. After the lease expires an
		// unbound attempt cannot have sent a message. RejectCall locks and
		// rechecks execution_ref before it releases the context.
		err = w.Queue.RejectCall(ctx, d, "external_dispatch_expired")
		if errors.Is(err, domain.ErrDispatchStarted) {
			return nil
		}
		return err
	}
	stopping := !work.Record.StopRequested.IsZero()
	if !stopping && !time.Now().Before(work.Record.Deadline) {
		if err = w.Queue.StopCall(ctx, d.Parent, d.ID, "deadline_exceeded"); err != nil {
			return err
		}
		stopping = true
	}
	run, err := w.Backend.FindAdmission(ctx, work.AdmissionKey())
	if err == nil && run != "" {
		return w.started(ctx, d, run)
	}
	if work.Record.Status == "dispatching" || stopping && work.Record.Status == "outcome_unknown" {
		return w.Queue.UncertainCall(ctx, d, "native_submission_unknown", true)
	}
	return ctx.Err()
}

func (w CallWorker) observeExternal(ctx context.Context, work domain.CallWork, o domain.CallObservation, due, afterGrace bool) (bool, error) {
	d := work.CallPermit
	if w.External == nil || work.Record.Execution != d.ID {
		return false, w.Queue.UncertainCall(ctx, d, "external_execution_unavailable", false)
	}
	stop := due && !o.StopSent
	event, err := w.External.ObserveExternalCall(ctx, work, stop)
	if err != nil {
		if afterGrace {
			return false, w.Queue.UncertainCall(ctx, d, "external_outcome_unavailable", false)
		}
		return false, err
	}
	if stop {
		if err = w.Queue.RecordCallCancellation(ctx, d); err != nil {
			return false, err
		}
	}
	switch {
	case event.Terminal != nil:
		err = w.Queue.FinishCall(ctx, d, *event.Terminal)
		return err == nil, err
	case event.Unknown != "":
		return false, w.Queue.UncertainCall(ctx, d, event.Unknown, false)
	case afterGrace:
		return false, w.Queue.UncertainCall(ctx, d, "external_terminal_unconfirmed", false)
	case !due && event.State != "" && (event.State != work.Record.LastState || len(event.Posts) > 0):
		return false, w.Queue.RecordExternalCall(ctx, d, event)
	default:
		return false, nil
	}
}

func (w CallWorker) observe(ctx context.Context, d domain.CallPermit) (err error) {
	o, err := w.Queue.ObserveCall(ctx, d)
	if err != nil || o.Observer == "" {
		return err
	}
	next, delay := o.Cursor, w.Retry
	finished := false
	defer func() {
		if finished {
			return
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if e := w.Queue.AdvanceCall(finish, o, next, delay); err == nil {
			err = e
		}
	}()
	work, err := w.Queue.ReadDispatch(ctx, d)
	if err != nil {
		return err
	}
	finished = !work.Record.Terminal.IsZero()
	if finished {
		return nil
	}
	r := work.Record
	now := time.Now()
	boundary := r.Deadline
	if !r.StopRequested.IsZero() && r.StopRequested.Before(boundary) {
		boundary = r.StopRequested
	}
	due := !now.Before(boundary)
	if due && r.StopRequested.IsZero() {
		if err = w.Queue.StopCall(ctx, d.Parent, d.ID, "deadline_exceeded"); err != nil {
			return err
		}
	}
	afterGrace := !now.Before(boundary.Add(time.Minute))
	if r.Target.Kind == "external" {
		finished, err = w.observeExternal(ctx, work, o, due, afterGrace)
		return err
	}
	cancelDue := func() error {
		if due && !o.StopSent && w.Backend.Cancel(ctx, r.Execution, "parent_stop_requested") == nil {
			return w.Queue.RecordCallCancellation(ctx, d)
		}
		return nil
	}
	uncertain := func(reason string) error {
		if err := cancelDue(); err != nil {
			return err
		}
		return w.Queue.UncertainCall(ctx, d, reason, false)
	}
	page, err := w.Backend.CallEvents(ctx, r.Execution, o.Cursor)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, domain.ErrAgentRunMismatch) {
		return uncertain("native_execution_mismatch")
	}
	if err != nil {
		if errors.Is(err, domain.ErrAgentMissing) || afterGrace {
			return uncertain("native_outcome_unavailable")
		}
		delay = time.Second
		return cancelDue()
	}
	for _, event := range page.Events {
		if event.Run != r.Execution {
			return uncertain("native_execution_mismatch")
		}
	}
	var progress []domain.CallDelta
	for _, event := range page.Events {
		if event.Terminal() {
			if err = w.Queue.AppendCallProgress(ctx, d, progress); err != nil {
				return err
			}
			if err = w.Runtime.CheckpointCall(ctx, work, event); err != nil {
				if afterGrace {
					return w.Queue.UncertainCall(ctx, d, "native_checkpoint_unavailable", false)
				}
				delay = time.Second
				return nil
			}
			terminal, err := domain.NativeCallTerminal(event, r.Format)
			if err != nil {
				return err
			}
			err = w.Queue.FinishCall(ctx, d, terminal)
			finished = err == nil
			return err
		}
		if event.Type == "pydantic_ai_event" && event.Delta != "" && event.ID != "" {
			progress = append(progress, domain.CallDelta{ID: event.ID, Text: event.Delta})
		}
	}
	if err = w.Queue.AppendCallProgress(ctx, d, progress); err != nil {
		return err
	}
	if len(page.Events) == 0 && afterGrace {
		return uncertain("native_terminal_unconfirmed")
	}
	if page.Next != "" {
		next = page.Next
	}
	delay = time.Second
	return cancelDue()
}

// Run keeps a bounded set of active calls. A slow allocation must not delay
// observation of other runs when worker slots remain. Database leases fence
// other worker processes; the local set only avoids redundant polls here.
func (w CallWorker) Run(ctx context.Context, parallelism int, logger *slog.Logger) error {
	if w.Runtime == nil || w.Queue == nil || w.Backend == nil || w.Lease <= 0 || w.Retry <= 0 {
		return domain.ErrAgentUnavailable
	}
	if logger == nil {
		logger = slog.Default()
	}
	capacity := max(1, parallelism)
	active := map[string]bool{}
	done := make(chan string, capacity)
	var jobs sync.WaitGroup
	defer jobs.Wait()
	tick := time.NewTimer(0)
	defer tick.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case id := <-done:
			delete(active, id)
		case <-tick.C:
			tick.Reset(250 * time.Millisecond)
			if len(active) >= capacity {
				continue
			}
			ids, err := w.Queue.DueCalls(ctx, w.Lease)
			if err != nil {
				if ctx.Err() == nil {
					logger.Warn("Agent call queue unavailable")
					tick.Reset(time.Second)
				}
				continue
			}
			for _, id := range ids {
				if len(active) >= capacity || ctx.Err() != nil {
					break
				}
				if active[id] {
					continue
				}
				active[id] = true
				jobs.Go(func() {
					defer func() { done <- id }()
					if err := w.RunOnce(ctx, id); err != nil && ctx.Err() == nil {
						logger.Warn("Agent call processing failed", "call", id)
					}
				})
			}
		}
	}
	return ctx.Err()
}
