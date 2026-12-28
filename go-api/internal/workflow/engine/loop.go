package engine

import (
	"encoding/json"
	"errors"
	"fmt"
)

type LoopPredicate func(Reader) (bool, error)

// Break is a read-only predicate over the current frame. The host decodes
// the condition syntax. Loop state and child scheduling remain in the run.
type Loop struct {
	Count   int
	Initial []Write
	Break   LoopPredicate
}

type loopRun struct {
	config    Loop
	plan      *Plan
	parent    *frame
	in        Invocation
	out       Result
	completed int
}

// A selected output carries the source variable's metadata in the trace.
// Unlike a loop binding it must be written under the consuming node's key.
type selectedOutput struct{ variableOutput }

func SelectedOutput(r Reader, path Selector, value Value) any {
	w, ok := r.Variable(path)
	if !ok {
		return value
	}
	w.Value = value
	return selectedOutput{variableOutput{write: w}}
}

// Loop node results retain the original variable identity. The value in
// the pool, unlike the internal trace envelope, is an ordinary typed value.
type variableOutput struct{ write Write }

func (v variableOutput) MarshalJSON() ([]byte, error) {
	w := v.write
	raw := w.Value.Raw()
	if w.Value.Sensitive() {
		raw = w.Value.Log()
	}
	return json.Marshal(Fields{"selector": w.Selector, "id": w.ID, "name": w.Name, "description": w.Description, "value_type": w.Value.Kind(), "value": raw})
}

func (cfg Loop) begin(r *run, f *frame, in Invocation, out Result) error {
	if cfg.Count < 1 {
		return r.fail(f, in, out, errors.New("loop count must be positive"))
	}
	for _, w := range cfg.Initial {
		if len(w.Selector) != 2 || w.Selector[0] != in.Node.ID {
			return r.fail(f, in, out, ErrSelector)
		}
	}
	changes, err := f.pool.Apply(cfg.Initial...)
	if err != nil {
		return r.fail(f, in, out, err)
	}
	if err := r.assign(f, in, changes, false); err != nil {
		return err
	}
	e := in.event(NodeRunLoopStarted)
	e.Result = Result{Inputs: out.Inputs, Metadata: Fields{"loop_length": cfg.Count}}
	if err := r.publish(e); err != nil {
		return err
	}
	l := &loopRun{config: cfg, parent: f, in: in, out: out}
	return l.next(r)
}

func (l *loopRun) allowsWrite(bool) bool { return true }

func (l *loopRun) next(r *run) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if l.completed > 0 {
		e := l.in.event(NodeRunLoopNext)
		e.Index = l.completed
		if err := r.publish(e); err != nil {
			return err
		}
	}
	if l.config.Break != nil {
		// A break test may reference an inner node that hasn't executed yet.
		// Defer unresolved tests until after the first complete round.
		if stop, err := l.config.Break(view{l.parent.pool}); err == nil && stop {
			return l.finish(r, true, nil)
		}
	}
	if l.plan == nil {
		p, err := l.in.Node.Child()
		if err != nil {
			return r.fail(l.parent, l.in, l.out, err)
		}
		l.plan = p
	}
	ids := l.plan.Namespaces()
	vars := l.parent.pool.Fork(ids...)
	for _, id := range ids {
		vars.Remove(Selector{id})
	}
	return r.open(&frame{
		id: fmt.Sprintf("%s:loop:%d", l.in.ID, l.completed), index: l.completed,
		parent: l.parent, caller: l.in, group: l, pool: vars, schedule: newSchedule(l.plan),
	})
}

func (l *loopRun) accept(r *run, child *frame) error {
	l.completed++
	l.out.Usage.add(child.usage)
	if child.failure != nil {
		return l.finish(r, false, child.failure)
	}
	l.parent.merge(child.outputs, child.outputOrder)
	stop := child.breakLoop
	if !stop && l.config.Break != nil {
		var err error
		stop, err = l.config.Break(view{child.pool})
		if err != nil {
			return l.finish(r, false, err)
		}
	}
	if stop || l.completed >= l.config.Count {
		return l.finish(r, stop, nil)
	}
	return l.next(r)
}

func (l *loopRun) finish(r *run, stopped bool, cause error) error {
	reason := "loop_completed"
	if stopped {
		reason = "loop_break"
	}
	l.out.Metadata = Fields{"completed_reason": reason}
	l.out.Outputs = Fields{}
	raw := Fields{}
	if l.completed > 0 {
		// A sibling may have committed another assignment. Read the authoritative
		// parent bindings, not stale values from the child frame's snapshot.
		for _, initial := range l.config.Initial {
			w, ok := l.parent.pool.Variable(initial.Selector)
			if !ok {
				return r.fail(l.parent, l.in, l.out, ErrMissing)
			}
			k := initial.Selector[1]
			if _, seen := raw[k]; !seen {
				l.out.Order = append(l.out.Order, k)
			}
			l.out.Outputs[k] = variableOutput{write: w}
			raw[k] = w.Value.Raw()
		}
		rounds, _ := NewValue(l.completed)
		if _, seen := raw["loop_round"]; !seen {
			l.out.Order = append(l.out.Order, "loop_round")
		}
		l.out.Outputs["loop_round"], raw["loop_round"] = rounds, l.completed
	}
	e := l.in.event(NodeRunLoopSucceeded)
	e.Result = Result{Inputs: l.out.Inputs, Outputs: raw, Usage: l.out.Usage, Metadata: l.out.Metadata}
	if cause != nil {
		e.Kind, e.Error = NodeRunLoopFailed, cause.Error()
	}
	if err := r.publish(e); err != nil {
		return err
	}
	if cause != nil {
		return r.fail(l.parent, l.in, l.out, &NodeError{Message: cause.Error(), Uncertain: nodeError(cause).Uncertain})
	}
	return r.resume(l.parent, l.in, l.out)
}

// RuntimeValue exposes the value of an output to the host serializer while
// keeping the original variable identity private to the execution trace.
func (v variableOutput) RuntimeValue() Value { return v.write.Value }
