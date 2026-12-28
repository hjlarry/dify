package engine

import (
	"slices"
	"time"
)

// Recompute edge counters from the pinned plan, never from serialized
// pending counts. A completed effect may not appear in any ready queue.
func restoreSchedule(p *Plan, saved savedFrame) (*schedule, error) {
	if p.fingerprint() != saved.Plan || saved.Steps < 0 || !validUsage(saved.Usage) {
		return nil, ErrCheckpoint
	}
	s := newSchedule(p)
	if len(s.edges) != len(saved.Edges) {
		return nil, ErrCheckpoint
	}
	for _, edge := range p.edges {
		if _, exists := s.edges[edge.ID]; !exists {
			continue
		}
		state := saved.Edges[edge.ID]
		if state == Unknown {
			continue
		}
		if _, err := s.decide(edge, state); err != nil {
			return nil, ErrCheckpoint
		}
	}
	for _, id := range saved.Completed {
		n := s.nodes[id]
		if n == nil || n.stage != queued {
			return nil, ErrCheckpoint
		}
		n.stage = finished
	}
	for _, edge := range p.edges {
		state, ok := s.edges[edge.ID]
		if !ok {
			continue
		}
		from := s.nodes[edge.Source].stage
		if (state == Unknown) != (from != finished && from != bypassed) || from == bypassed && state != Skipped {
			return nil, ErrCheckpoint
		}
	}
	s.ready = nil
	return s, nil
}

func (r *run) restore(p *Plan, c *checkpoint) error {
	if len(c.Frames) == 0 || c.Frames[0].ID != "root" {
		return ErrCheckpoint
	}
	r.resumed, r.sequence = true, c.Sequence
	r.outcome = Outcome{RunID: c.RunID, TotalSteps: c.TotalSteps, Steps: c.Frames[0].Steps, Exceptions: c.Exceptions, Usage: c.Usage}
	if r.outcome.TotalSteps < r.outcome.Steps {
		return ErrCheckpoint
	}
	groups := map[string]*frame{}
	slots := map[childGroup]map[int]bool{}
	unaccounted := c.TotalSteps
	for i, sf := range c.Frames {
		f, plan := r.root, p
		if i > 0 {
			var err error
			f, plan, err = r.restoreFrame(sf, groups)
			if err != nil {
				return err
			}
			r.frames[f.id] = f
			if slots[f.group] == nil {
				slots[f.group] = map[int]bool{}
			}
			if slots[f.group][f.index] {
				return ErrCheckpoint
			}
			slots[f.group][f.index] = true
		}
		if sf.Steps > unaccounted {
			return ErrCheckpoint
		}
		unaccounted -= sf.Steps
		s, err := restoreSchedule(plan, sf)
		if err != nil {
			return err
		}
		pool, err := RestorePool(sf.Variables)
		if err != nil {
			return ErrCheckpoint
		}
		outputs, err := sf.Outputs.fields()
		if err != nil || outputs == nil {
			return ErrCheckpoint
		}
		if r.engine.FileURL != nil {
			for _, b := range pool.values {
				b.value.data, err = r.refresh(b.value.data)
				if err != nil {
					return err
				}
			}
			if _, err = r.refresh(outputs); err != nil {
				return err
			}
		}
		f.pool, f.schedule, f.outputs, f.outputOrder = pool, s, outputs, sf.Order
		f.steps, f.usage, f.resuming = sf.Steps, sf.Usage, map[string]Invocation{}
	}
	for group, active := range slots {
		it, ok := group.(*iterationRun)
		if !ok || it.failure != nil || it.config.Mode == RemoveAbnormalOutput {
			continue
		}
		for i := 0; i < it.next; i++ {
			if !active[i] && !it.values[i].Present() {
				return ErrCheckpoint
			}
		}
	}
	sessions := map[string]bool{}
	for _, q := range c.Pauses {
		f := r.frames[q.Frame]
		if f == nil || q.ID == "" || q.Session == "" || sessions[q.Session] {
			return ErrCheckpoint
		}
		n := f.schedule.plan.nodes[q.Node]
		if n.Type != "human-input" || f.schedule.nodes[q.Node] == nil || f.schedule.nodes[q.Node].stage != queued || f.resuming[q.Node].ID != "" {
			return ErrCheckpoint
		}
		sessions[q.Session] = true
		f.resuming[q.Node] = Invocation{ID: q.ID, SessionID: q.Session, RunID: c.RunID, FrameID: f.id, Node: n, Attempt: 1, Depth: f.depth, Variables: view{f.pool}}
		f.schedule.ready = append(f.schedule.ready, q.Node)
		r.enqueue(f)
	}
	now := time.Now()
	for _, t := range c.Retries {
		f := r.frames[t.Frame]
		if f == nil || t.ID == "" || t.Attempt < 2 || t.Delay < 0 || f.schedule.nodes[t.Node] == nil || f.schedule.nodes[t.Node].stage != queued {
			return ErrCheckpoint
		}
		n := f.schedule.plan.nodes[t.Node]
		if t.Attempt-1 > n.failure.retries || t.Delay > n.failure.delay {
			return ErrCheckpoint
		}
		f.pending++
		f.schedule.nodes[t.Node].stage = running
		call := Invocation{ID: t.ID, RunID: c.RunID, FrameID: f.id, Node: n, Attempt: t.Attempt - 1, Depth: f.depth, Variables: view{f.pool}}
		event := call.event(NodeRunRetry)
		result, err := t.Result.result()
		if err != nil {
			return err
		}
		if err = r.refreshResult(result); err != nil {
			return err
		}
		event.RetryIndex, event.Result, event.Error, event.ErrorType, event.Status = call.Attempt, result, t.Error, t.ErrorType, Failed
		call.Attempt++
		r.retries = append(r.retries, retry{call: call, event: event, due: now.Add(t.Delay)})
	}
	if !slices.IsSortedFunc(r.retries, func(a, b retry) int { return a.due.Compare(b.due) }) {
		return ErrCheckpoint
	}
	for _, sf := range c.Frames {
		f := r.frames[sf.ID]
		s := f.schedule
		for id, execution := range sf.DeferredIDs {
			if !slices.Contains(sf.Ready, id) || execution == "" || f.resuming[id].ID != "" {
				return ErrCheckpoint
			}
			f.resuming[id] = Invocation{ID: execution, RunID: c.RunID, FrameID: f.id, Node: s.plan.nodes[id], Attempt: 1, Depth: f.depth, Variables: view{f.pool}}
		}
		s.ready = append(s.ready, sf.Ready...)
		queuedNodes := map[string]bool{}
		for _, id := range s.ready {
			if queuedNodes[id] || s.nodes[id] == nil || s.nodes[id].stage != queued {
				return ErrCheckpoint
			}
			queuedNodes[id] = true
		}
		for id, n := range s.nodes {
			if n.stage == queued && !queuedNodes[id] {
				return ErrCheckpoint
			}
		}
	}
	seen := map[string]bool{}
	for _, id := range c.Ready {
		f := r.frames[id]
		if seen[id] || f == nil || len(f.schedule.ready) == 0 {
			return ErrCheckpoint
		}
		seen[id] = true
		r.enqueue(f)
	}
	for _, f := range r.frames {
		if len(f.schedule.ready) > 0 && !f.enqueued {
			return ErrCheckpoint
		}
	}
	return nil
}
