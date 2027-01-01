package usecase

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type JobStore interface {
	Claim(context.Context, string, time.Duration) (domain.Job, bool, error)
	Renew(context.Context, domain.Job, time.Duration) error
	Position(context.Context, domain.Job) (domain.Position, error)
	RecordBatch(context.Context, domain.Job, []domain.Change) error
	Finish(context.Context, domain.Job, domain.Completion) error
}

type Program struct {
	Moderation moderation.Rule
	Forms      *RunForms
	Plan       *engine.Plan
	Engine     engine.Engine
	Variables  *engine.Pool
	Sources    engine.ResolveGraphonSource
}

type Worker struct {
	Enterprise   *telemetry.Enterprise
	Telemetry    *telemetry.Provider
	Store        JobStore
	Admission    Admission
	Vault        provider.Vault
	Prepare      func(context.Context, domain.Job) (Program, error)
	Forms        *Forms
	Lease, Drain time.Duration
	Parallelism  int
}

func (w Worker) heartbeat(ctx context.Context, j domain.Job, ttl time.Duration, cancel context.CancelCauseFunc, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(min(ttl/3, 250*time.Millisecond))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			renew, stop := context.WithTimeout(ctx, ttl/3)
			err := w.Store.Renew(renew, j, ttl)
			stop()
			if err != nil {
				cancel(err)
				return
			}
		}
	}
}

// RunOnce claims a particular task in the API or the next available task
// in the worker. An HTTP subscriber does not own this context or the lease.
func (w Worker) RunOnce(ctx context.Context, id string) (bool, error) {
	ttl := w.Lease
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	ttl = max(ttl, 30*time.Millisecond)
	j, found, err := w.Store.Claim(ctx, id, ttl)
	if err != nil || !found {
		return found, err
	}
	work, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go w.heartbeat(work, j, ttl, cancel, done)
	defer func() { cancel(nil); <-done }()
	return true, w.execute(ctx, work, j)
}

func (w Worker) execute(parent, ctx context.Context, j domain.Job) error {
	pos, err := w.Store.Position(parent, j)
	lostOwner := errors.Is(err, domain.ErrNoRun)
	if err != nil && !lostOwner {
		return err
	}
	if lostOwner {
		pos.Created = time.Now().UTC()
	}
	ctx = telemetry.Parent(ctx, j.TraceParent)
	owner := j.Owner
	managed := w.Admission.Tracing != nil && j.HasNativeAgent()
	op := telemetry.Operation{Started: pos.Created, SkipApplication: managed, Scope: telemetry.Scope{Tenant: owner.Tenant, App: owner.App}, Mode: owner.Mode, Origin: j.Origin, Workflow: owner.Workflow, Run: owner.Run, Conversation: owner.Conversation, Message: j.Message, Trace: j.Trace}
	ctx, span := w.Telemetry.Start(ctx, "workflow.run", op)
	state := "error"
	d := &delivery{job: j, store: w.Store, vault: w.Vault}
	h := NewHistory(d, j, pos)
	h.tracer, h.operation = w.Telemetry, op
	out := engine.Outcome{Steps: j.Prior.Steps, Elapsed: time.Duration(j.Prior.Elapsed * float64(time.Second)), Exceptions: j.Prior.Exceptions}
	out.Usage.Total = int64(j.Prior.Tokens)
	defer func() {
		span.End(telemetry.Outcome{Status: state, Input: out.Usage.Prompt, Output: out.Usage.Completion, Total: out.Usage.Total})
	}()
	// Terminal writes use the process context, not the engine context that
	// can already be cancelled by a stop request or an execution timeout.
	finish := func(stopped bool) error {
		if parent.Err() != nil {
			return parent.Err()
		}
		if stopped {
			out.Error = domain.ErrStopped.Error()
			if j.Prior.Error != "" {
				out.Error = j.Prior.Error
			}
			out.Outputs = nil
		}
		end, err := h.Completion(out, stopped)
		if err != nil {
			return err
		}
		if !stopped && d.failure == nil {
			end.Changes = d.pending
		}
		if err = w.Store.Finish(parent, j, end); err == nil {
			state = end.Run.Status
			w.Forms.release(parent, j)
			if state != "paused" {
				w.Enterprise.Workflow(parent, op.Scope, owner.Run, j.Trace, false)
				if owner.Mode == "advanced-chat" && j.Message != "" {
					w.Enterprise.Message(parent, op.Scope, j.Message, j.Trace)
				}
			}
			if managed && state != "paused" {
				w.Admission.Tracing.CompleteWorkflow(parent, owner)
			}
		}
		return err
	}
	fail := func(message string) error {
		out.Status, out.Error = engine.Failed, message
		if h.output != nil {
			out.Outputs = nil
		}
		err := finish(false)
		if errors.Is(err, domain.ErrStopped) {
			return finish(true)
		}
		return err
	}
	if err = w.Admission.Confirm(parent, j); err != nil {
		if j.Attempt < 3 && !j.Stopping {
			return err
		}
		return fail("Could not confirm workflow quota.")
	}
	if lostOwner {
		return fail("The workflow is no longer available to its original caller.")
	}
	var progress []byte
	var unchecked string
	if len(j.Checkpoint) > 0 {
		state, decodeErr := unseal(ctx, w.Vault, j.Owner, j.Checkpoint)
		if decodeErr != nil {
			return fail(engine.ErrCheckpoint.Error())
		}
		progress, unchecked = state.Data, state.Unchecked
		out, err = engine.SavedUsage(j.Owner.Run, progress, true)
		if err != nil {
			return fail(engine.ErrCheckpoint.Error())
		}
	}
	if j.Stopping {
		return finish(true)
	}
	if j.Uncertain {
		return fail(domain.ErrUncertain.Error())
	}
	prog, err := w.Prepare(ctx, j)
	if errors.Is(err, moderation.ErrUnavailable) {
		return fail(moderation.ErrUnavailable.Error())
	}
	if err != nil || prog.Plan == nil {
		if ctx.Err() != nil && !errors.Is(context.Cause(ctx), domain.ErrStopped) {
			return context.Cause(ctx)
		}
		return fail("Could not prepare the stored workflow.")
	}
	h.Forms = prog.Forms
	if err = h.moderate(prog.Moderation, unchecked); err != nil {
		return fail(engine.ErrCheckpoint.Error())
	}
	d.output = h.output
	run := prog.Engine
	run.Visible, run.Progress, run.RunID = h.Visible, d.save, j.Owner.Run
	switch {
	case len(progress) > 0:
		out, err = run.Recover(ctx, prog.Plan, progress, h.Observe)
	case j.PauseID != "":
		if w.Forms == nil {
			return fail(domain.ErrPause.Error())
		}
		data, loadErr := w.Forms.Load(ctx, j, prog)
		if loadErr != nil {
			return fail(domain.ErrPause.Error())
		}
		out, err = run.Resume(ctx, prog.Plan, data, h.Observe)
	default:
		out, err = run.Run(ctx, prog.Plan, prog.Variables, h.Observe)
	}
	if errors.Is(context.Cause(ctx), domain.ErrStopped) || errors.Is(err, domain.ErrStopped) || errors.Is(d.failure, domain.ErrStopped) {
		return finish(true)
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if d.failure == nil && h.output != nil {
		if err = h.flushOutput(ctx, &out); err != nil {
			if errors.Is(err, moderation.ErrUnavailable) {
				return fail(moderation.ErrUnavailable.Error())
			}
			if errors.Is(err, domain.ErrStopped) {
				return finish(true)
			}
			return err
		}
	}
	if err = d.failure; err != nil {
		if errors.Is(err, engine.ErrCheckpoint) || errors.Is(err, provider.ErrCredentials) {
			return fail("Could not protect workflow state.")
		}
		if errors.Is(err, domain.ErrStopped) {
			return finish(true)
		}
		return err
	}
	if out.Status == "" {
		return fail(engine.ErrCheckpoint.Error())
	}
	if out.Status == engine.Paused {
		if w.Forms == nil {
			return fail(domain.ErrPause.Error())
		}
		end, err := h.Completion(out, false)
		if err != nil {
			return err
		}
		end.Changes = d.pending
		err = w.Forms.Pause(ctx, j, prog, out, end)
		if err == nil {
			state = end.Run.Status
		}
		if errors.Is(err, domain.ErrStopped) || errors.Is(context.Cause(ctx), domain.ErrStopped) {
			return finish(true)
		}
		return err
	}
	if err = finish(false); errors.Is(err, domain.ErrStopped) {
		return finish(true)
	}
	return err
}

func (w Worker) Run(ctx context.Context) error {
	// Stop claiming on shutdown, but allow already-started external calls
	// to complete and persist before releasing the process.
	active, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	var group sync.WaitGroup
	if w.Forms != nil {
		tasks := []func(context.Context) (bool, error){w.Forms.Expire, w.Forms.Store.WakeExternal}
		if w.Forms.Mail != nil {
			tasks = append(tasks, w.Forms.Deliver)
		}
		for _, task := range tasks {
			group.Go(func() {
				for ctx.Err() == nil {
					ok, err := task(active)
					if err != nil && ctx.Err() == nil {
						slog.Warn("workflow pause processing failed")
					}
					if ok && err == nil {
						continue
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
			})
		}
	}
	for range max(1, w.Parallelism) {
		group.Go(func() {
			for ctx.Err() == nil {
				ok, err := w.RunOnce(active, "")
				if err == nil && ok {
					continue
				}
				delay := 250 * time.Millisecond
				if err != nil && ctx.Err() == nil {
					slog.Warn("workflow claim or delivery failed")
					delay = time.Second
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		})
	}
	<-ctx.Done()
	timeout := w.Drain
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	timer := time.AfterFunc(timeout, cancel)
	group.Wait()
	timer.Stop()
	return ctx.Err()
}
