package engine

import (
	"errors"
	"fmt"
)

type IterationMode string

const (
	Terminate            IterationMode = "terminated"
	ContinueOnError      IterationMode = "continue-on-error"
	RemoveAbnormalOutput IterationMode = "remove-abnormal-output"
)

type Iteration struct {
	Items       Value
	Output      Selector
	Parallelism int
	Flatten     bool
	Mode        IterationMode
}

type iterationRun struct {
	config       Iteration
	plan         *Plan
	parent       *frame
	in           Invocation
	out          Result
	next, active int
	values       []Value
	failure      error
}

func (cfg Iteration) begin(r *run, f *frame, in Invocation, out Result) error {
	if cfg.Mode == "" {
		cfg.Mode = Terminate
	}
	if cfg.Mode != Terminate && cfg.Mode != ContinueOnError && cfg.Mode != RemoveAbnormalOutput {
		return r.fail(f, in, out, errors.New("unsupported iteration error mode"))
	}
	if !cfg.Items.kind.Array() || cfg.Parallelism < 1 || len(cfg.Output) < 2 {
		return r.fail(f, in, out, errors.New("invalid iteration request"))
	}
	cfg.Parallelism = min(cfg.Parallelism, r.engine.Parallelism)
	count := len(cfg.Items.data.([]any))
	it := &iterationRun{config: cfg, parent: f, in: in, out: out, values: make([]Value, count)}
	started := in.event(NodeRunIterationStarted)
	started.Result = Result{Inputs: out.Inputs, Metadata: Fields{"iteration_length": count}}
	if err := r.publish(started); err != nil {
		return err
	}
	if count == 0 {
		return it.finish(r)
	}
	plan, err := in.Node.Child()
	if err != nil {
		return r.fail(f, in, out, err)
	}
	it.plan = plan
	return it.fill(r)
}

func (it *iterationRun) allowsWrite(node bool) bool { return !node }

func (it *iterationRun) fill(r *run) error {
	first := it.next
	for it.failure == nil && it.next < len(it.values) && it.active < it.config.Parallelism {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		e := it.in.event(NodeRunIterationNext)
		e.Index = it.next
		if err := r.publish(e); err != nil {
			return err
		}
		it.next++
		it.active++
	}
	for i := first; i < it.next; i++ {
		pool := it.parent.pool.Fork(it.plan.Namespaces()...)
		if err := pool.Set(Selector{it.in.Node.ID, "index"}, i); err != nil {
			return err
		}
		if err := pool.Set(Selector{it.in.Node.ID, "item"}, it.config.Items.data.([]any)[i]); err != nil {
			return err
		}
		child := &frame{
			id: fmt.Sprintf("%s:iteration:%d", it.in.ID, i), parent: it.parent, caller: it.in, group: it,
			index: i, pool: pool, schedule: newSchedule(it.plan),
		}
		if err := r.open(child); err != nil {
			return err
		}
	}
	if it.active == 0 {
		return it.finish(r)
	}
	return nil
}

func (it *iterationRun) accept(r *run, child *frame) error {
	it.active--
	it.out.Usage.add(child.usage)
	if child.failure == nil {
		v, ok := child.pool.Get(it.config.Output)
		if !ok {
			v = Value{kind: Null}
		}
		it.values[child.index] = v
		// Only the last input's successful frame contributes response outputs.
		if child.index == len(it.values)-1 {
			it.parent.merge(child.outputs, child.outputOrder)
		}
	} else {
		switch it.config.Mode {
		case Terminate:
			if it.failure == nil {
				it.failure = child.failure
			}
		case ContinueOnError:
			it.values[child.index] = Value{kind: Null}
		case RemoveAbnormalOutput: // A missing slot is omitted when collecting.
		}
	}
	return it.fill(r)
}

func (it *iterationRun) collect() (Value, error) {
	if len(it.values) == 0 {
		return it.config.Items, nil
	}
	onlyArrays := true
	var kind Kind
	for _, v := range it.values {
		if !v.Present() || v.kind == Null {
			continue
		}
		if !v.kind.Array() {
			onlyArrays = false
			continue
		}
		if kind == "" {
			kind = v.kind
		} else if kind != v.kind {
			kind = ArrayAny
		}
	}
	flatten := it.config.Flatten && onlyArrays && kind != ""
	values := make([]any, 0, len(it.values))
	for _, v := range it.values {
		if !v.Present() {
			continue
		}
		if flatten {
			if v.kind != Null {
				values = append(values, v.data.([]any)...)
			}
		} else {
			values = append(values, v.data)
		}
	}
	if flatten {
		return Typed(kind, values)
	}
	if kind != "" {
		return Typed(ArrayAny, values)
	}
	return NewValue(values)
}

func (it *iterationRun) finish(r *run) error {
	output, err := it.collect()
	if err != nil {
		return r.fail(it.parent, it.in, it.out, err)
	}
	it.out.Outputs = Fields{"output": output}
	event := it.in.event(NodeRunIterationSucceeded)
	event.Result = Result{Inputs: it.out.Inputs, Outputs: Fields{"output": output.Raw()}, Usage: it.out.Usage}
	if it.failure != nil {
		event.Kind = NodeRunIterationFailed
		event.Error = it.failure.Error()
	}
	if err := r.publish(event); err != nil {
		return err
	}
	if it.failure != nil {
		return r.fail(it.parent, it.in, it.out, &NodeError{Message: event.Error, Uncertain: nodeError(it.failure).Uncertain})
	}
	return r.resume(it.parent, it.in, it.out)
}

func (r *run) resume(f *frame, in Invocation, out Result) error {
	e := in.event(NodeRunSucceeded)
	e.Result, e.Status = out, Succeeded
	return r.complete(f, in, e)
}
