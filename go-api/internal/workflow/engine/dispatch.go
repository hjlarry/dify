package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Engine struct {
	Registry    Registry
	Parallelism int
	// Zero disables a limit. A step is a dispatched attempt, including retries.
	MaxSteps int
	MaxTime  time.Duration
}

type frame struct {
	id       string
	schedule *schedule
	pool     *Pool
	outputs  Fields
}

type run struct {
	engine      Engine
	ctx         context.Context
	observerCtx context.Context
	cancel      context.CancelCauseFunc
	sink        Sink
	sequence    int64
	outcome     Outcome
	messages    chan message
	workers     sync.WaitGroup
	active      map[string]Invocation
	root        *frame
	retries     []retry
	started     time.Time
}

func (e Engine) Run(ctx context.Context, p *Plan, vars *Pool, sink Sink) (Outcome, error) {
	if p == nil {
		return Outcome{}, errors.New("missing execution plan")
	}
	if vars == nil {
		vars = NewPool(p.Namespaces()...)
	}
	if e.Parallelism <= 0 {
		e.Parallelism = 4
	}
	if e.MaxTime < 0 || e.MaxSteps < 0 {
		return Outcome{}, errors.New("invalid execution limits")
	}
	started := time.Now()
	parent := ctx
	if e.MaxTime > 0 {
		var stop context.CancelFunc
		parent, stop = context.WithTimeoutCause(ctx, e.MaxTime, errTimeLimit)
		defer stop()
	}
	runCtx, cancel := context.WithCancelCause(parent)
	r := &run{engine: e, started: started, ctx: runCtx, observerCtx: ctx, cancel: cancel, sink: sink, messages: make(chan message), active: map[string]Invocation{},
		outcome: Outcome{RunID: uuid.NewString()}, root: &frame{id: "root", schedule: newSchedule(p), pool: vars, outputs: Fields{}}}
	defer func() {
		cancel(nil)
		r.workers.Wait()
	}()
	return r.start()
}

func (r *run) publish(e Event) error {
	r.sequence++
	e.Sequence, e.RunID = r.sequence, r.outcome.RunID
	if r.sink == nil {
		return nil
	}
	ctx := r.ctx
	if e.Kind == FrameFinished || e.Terminal() {
		ctx = r.observerCtx
	}
	return r.sink(ctx, e.copy())
}

func (r *run) start() (Outcome, error) {
	f := r.root
	err := r.publish(Event{Kind: GraphRunStarted, Reason: "initial"})
	opened := false
	if err == nil {
		err = r.publish(Event{Kind: FrameStarted, FrameID: f.id, RootID: f.schedule.plan.root, Reason: "initial", Writes: f.pool.OrderedEntries()})
		opened = err == nil
	}
	if err == nil {
		err = r.drive()
	}
	aborted := r.ctx.Err() != nil
	if aborted {
		err = context.Cause(r.ctx)
		if errors.Is(err, errTimeLimit) {
			err = &AbortError{Reason: fmt.Sprintf("Maximum execution time exceeded: %.2fs > %gs", time.Since(r.started).Seconds(), r.engine.MaxTime.Seconds()), Cause: context.DeadlineExceeded}
		}
	}
	if err != nil {
		r.cancel(err)
	}
	r.workers.Wait()
	o := r.outcome
	o.Outputs = copyFields(f.outputs)
	terminal := GraphRunSucceeded
	o.Status = Succeeded
	if err != nil {
		o.Status, terminal, o.Error = Failed, GraphRunFailed, err.Error()
		if aborted {
			o.Status, terminal = Aborted, GraphRunAborted
		}
	}
	if opened {
		if cause := r.publish(Event{Kind: FrameFinished, FrameID: f.id, Status: o.Status, Error: o.Error}); cause != nil && err == nil {
			err = cause
			o.Status, terminal, o.Error = Failed, GraphRunFailed, err.Error()
		}
	}
	if err == nil && o.Exceptions > 0 {
		terminal, o.Status = GraphRunPartialSucceeded, PartialSucceeded
	}
	end := Event{Kind: terminal, Outcome: o, Status: o.Status, Error: o.Error}
	if aborted {
		end.Reason = o.Error
	}
	if cause := r.publish(end); cause != nil && err == nil {
		err = cause
	}
	return o, err
}

func (r *run) drive() error {
	f := r.root
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		var wake <-chan time.Time
		for len(r.active) < r.engine.Parallelism && !r.overSteps() {
			if len(r.retries) > 0 && time.Until(r.retries[0].due) <= 0 {
				next := r.retries[0]
				r.retries[0] = retry{}
				r.retries = r.retries[1:]
				if err := r.dispatch(next.call, next.event); err != nil {
					return err
				}
				continue
			}
			if len(f.schedule.ready) == 0 {
				break
			}
			if err := r.launch(f); err != nil {
				return err
			}
		}
		if len(r.retries) > 0 && len(r.active) < r.engine.Parallelism && !r.overSteps() {
			d := time.Until(r.retries[0].due)
			if timer == nil {
				timer = time.NewTimer(d)
			} else {
				timer.Reset(d)
			}
			wake = timer.C
		}
		if len(r.active) == 0 && len(r.retries) == 0 {
			if !f.schedule.complete() {
				return errors.New("execution stalled with unresolved nodes")
			}
			return nil
		}
		select {
		case <-r.ctx.Done():
			return context.Cause(r.ctx)
		case <-wake:
			continue
		case m := <-r.messages:
			if err := r.receive(f, m); err != nil {
				return err
			}
			// Graphon checks the strict '>' boundary at node completion.
			// Never prefetch a successor once the limit has been crossed.
			if m.ack == nil && r.overSteps() {
				r.cancel(Stop(fmt.Sprintf("Maximum execution steps exceeded: %d > %d", r.outcome.Steps, r.engine.MaxSteps)))
				return context.Cause(r.ctx)
			}
		}
	}
}

func (r *run) launch(f *frame) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	id := f.schedule.pop()
	n := f.schedule.plan.nodes[id]
	call := Invocation{RunID: r.outcome.RunID, FrameID: f.id, ID: uuid.NewString(), Node: n, Attempt: 1, Variables: view{f.pool}}
	return r.dispatch(call, call.event(NodeRunStarted))
}

func (r *run) dispatch(call Invocation, event Event) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := r.publish(event); err != nil {
		return err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	r.outcome.Steps++
	fn := r.engine.Registry[Key{call.Node.Type, call.Node.Version}]
	r.active[call.ID] = call
	r.workers.Go(func() { execute(r.ctx, call, fn, r.messages) })
	return nil
}

func (r *run) receive(f *frame, m message) error {
	in, ok := r.active[m.call.ID]
	if !ok || in.Attempt != m.call.Attempt {
		return errors.New("unexpected node completion")
	}
	if m.ack != nil {
		e := in.event(NodeRunStreamChunk)
		e.Chunk = m.chunk
		err := r.publish(e)
		m.ack <- err
		return err
	}
	delete(r.active, in.ID)
	if err := r.ctx.Err(); err != nil {
		return context.Cause(r.ctx)
	}
	if m.err != nil {
		return r.fail(f, in, m.result, m.err)
	}
	event := in.event(NodeRunSucceeded)
	event.Result, event.Status = m.result, Succeeded
	return r.complete(f, in, event)
}

func outputWrites(id string, result Result) ([]Write, error) {
	order := result.Order
	if len(order) == 0 {
		order = slices.Sorted(maps.Keys(result.Outputs))
	}
	if len(order) != len(result.Outputs) {
		return nil, errors.New("incomplete output order")
	}
	writes := make([]Write, 0, len(order))
	seen := map[string]bool{}
	for _, k := range order {
		raw, exists := result.Outputs[k]
		if !exists || seen[k] {
			return nil, errors.New("invalid output order")
		}
		seen[k] = true
		value, err := NewValue(raw)
		if err != nil {
			return nil, fmt.Errorf("output %s: %w", k, err)
		}
		writes = append(writes, Write{Selector: Selector{id, k}, Value: value})
	}
	return writes, nil
}

func (r *run) complete(f *frame, in Invocation, event Event) error {
	out := event.Result
	if event.Kind == NodeRunException && in.Node.failure.strategy == defaultValue && in.Node.Execution == Branch {
		in.Node.Execution = Executable
	}
	if in.Node.Execution == Branch && out.Handle == "" {
		return r.fail(f, in, out, fmt.Errorf("Branch node %s completed without selecting a branch", in.Node.ID))
	}
	outputs, err := outputWrites(in.Node.ID, out)
	if err != nil {
		return r.fail(f, in, out, err)
	}
	batch := append(slices.Clone(out.Writes), outputs...)
	changes, err := f.pool.Apply(batch...)
	if err != nil {
		return r.fail(f, in, out, err)
	}
	r.outcome.Usage.add(out.Usage)
	for _, change := range changes[:len(out.Writes)] {
		w := change.Write()
		if err := r.publish(Event{Kind: FrameVariablesUpdated, FrameID: f.id, Writes: []Write{w}}); err != nil {
			return err
		}
		e := in.event(NodeRunVariableUpdated)
		e.Writes = []Write{w}
		if err := r.publish(e); err != nil {
			return err
		}
	}
	if len(outputs) > 0 {
		for i, c := range changes[len(out.Writes):] {
			outputs[i] = c.Write()
		}
		e := in.event(FrameVariablesUpdated)
		e.Writes = outputs
		if err := r.publish(e); err != nil {
			return err
		}
	}
	if err := f.schedule.advance(in.Node, out.Handle, func(kind EventKind, edge Edge) error {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		return r.publish(Event{Kind: kind, FrameID: f.id, Edge: edge})
	}); err != nil {
		return err
	}
	if in.Node.Execution == Response {
		for k, v := range out.Outputs {
			if k == "answer" {
				if previous, ok := f.outputs[k].(string); ok && previous != "" {
					v = previous + fmt.Sprint(v)
				}
			}
			f.outputs[k] = duplicate(v)
		}
	}
	f.schedule.nodes[in.Node.ID].stage = finished
	return r.publish(event)
}
