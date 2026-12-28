package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/google/uuid"
)

type Engine struct {
	Registry    Registry
	Parallelism int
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
	runCtx, cancel := context.WithCancelCause(ctx)
	r := &run{engine: e, ctx: runCtx, observerCtx: ctx, cancel: cancel, sink: sink, messages: make(chan message), active: map[string]Invocation{},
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
	return r.sink(r.observerCtx, e.copy())
}

func (r *run) start() (Outcome, error) {
	f := r.root
	err := r.publish(Event{Kind: GraphRunStarted, Reason: "initial"})
	opened := false
	if err == nil {
		err = r.publish(Event{Kind: FrameStarted, FrameID: f.id, RootID: f.schedule.plan.root, Reason: "initial"})
		opened = err == nil
	}
	if err == nil {
		err = r.drive()
	}
	aborted := r.ctx.Err() != nil
	if aborted {
		err = context.Cause(r.ctx)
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
	for {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		for len(f.schedule.ready) > 0 && len(r.active) < r.engine.Parallelism {
			if err := r.launch(f); err != nil {
				return err
			}
		}
		if len(r.active) == 0 {
			if !f.schedule.complete() {
				return errors.New("execution stalled with unresolved nodes")
			}
			return nil
		}
		select {
		case <-r.ctx.Done():
			return context.Cause(r.ctx)
		case m := <-r.messages:
			if err := r.receive(f, m); err != nil {
				return err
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
	r.outcome.Steps++
	if err := r.publish(call.event(NodeRunStarted)); err != nil {
		return err
	}
	fn := r.engine.Registry[Key{n.Type, n.Version}]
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
		return r.fail(in, m.result, m.err)
	}
	return r.succeed(f, in, m.result)
}

func (r *run) fail(in Invocation, out Result, err error) error {
	r.outcome.Exceptions++
	failure := nodeError(err)
	event := in.event(NodeRunFailed)
	event.ErrorType, event.Error, event.Result, event.Status = failure.Type, failure.Message, out, Failed
	if e := r.publish(event); e != nil {
		return e
	}
	return err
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

func (r *run) succeed(f *frame, in Invocation, out Result) error {
	if in.Node.Execution == Branch && out.Handle == "" {
		return r.fail(in, out, fmt.Errorf("Branch node %s completed without selecting a branch", in.Node.ID))
	}
	outputs, err := outputWrites(in.Node.ID, out)
	if err != nil {
		return r.fail(in, out, err)
	}
	batch := append(slices.Clone(out.Writes), outputs...)
	changes, err := f.pool.Apply(batch...)
	if err != nil {
		return r.fail(in, out, err)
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
	e := in.event(NodeRunSucceeded)
	e.Result, e.Status = out, Succeeded
	return r.publish(e)
}
