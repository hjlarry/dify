package engine

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// A container executor returns an await request, releasing its worker
// before its children run. Only the dispatcher opens and settles frames.
type FrameRequest interface {
	begin(*run, *frame, Invocation, Result) error
}
type childGroup interface {
	accept(*run, *frame) error
	allowsWrite(node bool) bool
}

func (r *run) open(f *frame) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.frames[f.id] != nil {
		return errors.New("duplicate execution frame")
	}
	if f.registry == nil {
		f.registry = f.parent.registry
	}
	f.outputs = Fields{}
	f.opened = r.sequence + 1
	f.depth = f.parent.depth
	if f.source != "" {
		f.depth++
		f.hidden = true
	} else {
		f.source = f.parent.source
		f.hidden = f.parent.hidden
	}
	r.frames[f.id] = f
	if err := r.publish(Event{Kind: FrameStarted, FrameID: f.id, RootID: f.schedule.plan.root, Reason: "initial", Writes: f.pool.OrderedEntries()}); err != nil {
		return err
	}
	r.enqueue(f)
	return nil
}

func (r *run) advance(f *frame, n Node, handle string) error {
	return f.schedule.advance(n, handle, func(kind EventKind, e Edge) error {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		return r.publish(Event{Kind: kind, FrameID: f.id, Edge: e})
	})
}

func (r *run) settle(f *frame) error {
	if f.failure != nil {
		f.schedule.ready = nil
		if f.enqueued {
			r.ready = slices.DeleteFunc(r.ready, func(v *frame) bool { return v == f })
			f.enqueued = false
		}
	}
	r.enqueue(f)
	if f.parent == nil || f.pending != 0 || f.enqueued {
		return nil
	}
	if f.failure == nil && !f.schedule.complete() {
		return errors.New("child frame stalled with unresolved nodes")
	}
	event := Event{Kind: FrameFinished, FrameID: f.id, Status: Succeeded}
	if f.failure != nil {
		event.Status, event.Error = Failed, f.failure.Error()
	}
	if err := r.publish(event); err != nil {
		return err
	}
	delete(r.frames, f.id)
	f.parent.usage.add(f.usage)
	return f.group.accept(r, f)
}

func (r *run) finishOpenChildren(status Status, reason string) {
	var open []*frame
	for _, f := range r.frames {
		if f.parent != nil {
			open = append(open, f)
		}
	}
	slices.SortFunc(open, func(a, b *frame) int { return int(b.opened - a.opened) })
	for _, f := range open {
		_ = r.publish(Event{Kind: FrameFinished, FrameID: f.id, Status: status, Error: reason})
		delete(r.frames, f.id)
	}
}

func (r *run) assign(f *frame, in Invocation, changes []Change, propagate bool) error {
	for _, change := range changes {
		w := change.Write()
		current := f
		for {
			if err := r.publish(Event{Kind: FrameVariablesUpdated, FrameID: current.id, Writes: []Write{w}}); err != nil {
				return err
			}
			if !propagate || current.parent == nil || !current.group.allowsWrite(false) {
				break
			}
			if !current.parent.pool.Propagate(current.pool, change, current.group.allowsWrite(true)) {
				break
			}
			current = current.parent
		}
		event := in.event(NodeRunVariableUpdated)
		event.Writes = []Write{w}
		if err := r.publish(event); err != nil {
			return err
		}
	}
	return nil
}

func (f *frame) merge(outputs Fields, order []string) {
	if len(order) == 0 {
		order = slices.Sorted(maps.Keys(outputs))
	}
	for _, k := range order {
		v := outputs[k]
		if _, seen := f.outputs[k]; !seen {
			f.outputOrder = append(f.outputOrder, k)
		}
		if k == "answer" {
			if previous, ok := f.outputs[k].(string); ok && previous != "" {
				v = previous + fmt.Sprint(v)
			}
		}
		f.outputs[k] = duplicate(v)
	}
}
