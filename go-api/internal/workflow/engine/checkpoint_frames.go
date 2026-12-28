package engine

// All active iterations of a container share one group. Save it once, with
// the first live frame. Already settled slots have values but no runnable frame.
type savedGroup struct {
	Node      string
	Attempt   int
	Result    savedResult
	Iteration *savedIteration `json:",omitempty"`
	Loop      *savedLoop      `json:",omitempty"`
	Source    string          `json:",omitempty"`
}

type savedIteration struct {
	Items       savedOutput
	Output      Selector
	Parallelism int
	Flatten     bool
	Mode        IterationMode
	Next        int
	Values      map[int]savedOutput
	Failure     *NodeError
}

type savedLoop struct {
	Count, Completed int
	Variables        []Selector
	Condition        bool
}

func saveGroup(f *frame) (*savedGroup, error) {
	g := &savedGroup{Node: f.caller.Node.ID, Attempt: f.caller.Attempt}
	var out Result
	switch a := f.group.(type) {
	case *iterationRun:
		out = a.out
		items, err := saveOutput(a.config.Items)
		if err != nil {
			return nil, err
		}
		s := &savedIteration{Items: items, Output: a.config.Output, Parallelism: a.config.Parallelism, Flatten: a.config.Flatten, Mode: a.config.Mode, Next: a.next, Values: map[int]savedOutput{}}
		if a.failure != nil {
			s.Failure = nodeError(a.failure)
		}
		for i, v := range a.values {
			if !v.Present() {
				continue
			}
			s.Values[i], err = saveOutput(v)
			if err != nil {
				return nil, err
			}
		}
		g.Iteration = s
	case *loopRun:
		out = a.out
		l := &savedLoop{Count: a.config.Count, Completed: a.completed, Condition: a.config.Break != nil}
		for _, w := range a.config.Initial {
			l.Variables = append(l.Variables, w.Selector)
		}
		g.Loop = l
	case *subworkflowRun:
		out = a.out
		g.Source = a.request.SourceID
	default:
		return nil, ErrCheckpoint
	}
	var err error
	g.Result, err = saveResult(out)
	return g, err
}

func (r *run) restoreFrame(s savedFrame, groups map[string]*frame) (*frame, *Plan, error) {
	parent := r.frames[s.Parent]
	if parent == nil || s.Caller == "" || s.ID == "" || r.frames[s.ID] != nil || s.Index < 0 || s.Opened <= parent.opened || s.Opened > r.sequence {
		return nil, nil, ErrCheckpoint
	}
	f := &frame{id: s.ID, parent: parent, index: s.Index, opened: s.Opened, breakLoop: s.Break, registry: parent.registry, source: parent.source, depth: parent.depth, hidden: parent.hidden}
	var p *Plan
	if prev := groups[s.Caller]; prev != nil {
		if s.Group != nil || prev.parent != parent {
			return nil, nil, ErrCheckpoint
		}
		if _, ok := prev.group.(*iterationRun); !ok {
			return nil, nil, ErrCheckpoint
		}
		f.caller, f.group, p = prev.caller, prev.group, prev.schedule.plan
	} else {
		g := s.Group
		if g == nil || g.Attempt < 1 {
			return nil, nil, ErrCheckpoint
		}
		n := parent.schedule.plan.nodes[g.Node]
		state := parent.schedule.nodes[g.Node]
		if state == nil || state.stage != queued || g.Attempt-1 > n.failure.retries {
			return nil, nil, ErrCheckpoint
		}
		state.stage = running
		parent.pending++
		in := Invocation{path: parent.path(), Node: n, RunID: r.outcome.RunID, ID: s.Caller, FrameID: parent.id, Attempt: g.Attempt, Depth: parent.depth, Variables: view{parent.pool}}
		out, err := g.Result.result()
		if err != nil {
			return nil, nil, err
		}
		if err = r.refreshResult(out); err != nil {
			return nil, nil, err
		}
		f.caller = in
		switch {
		case g.Source != "" && g.Loop == nil && g.Iteration == nil && n.Type == "tool":
			if r.engine.ResumeWorkflow == nil {
				return nil, nil, ErrCheckpoint
			}
			request, err := r.engine.ResumeWorkflow(r.ctx, in, g.Source)
			if err != nil {
				return nil, nil, err
			}
			if request.SourceID != g.Source || request.Plan == nil || request.Project == nil || request.Registry == nil || in.Depth >= request.MaxDepth {
				return nil, nil, ErrCheckpoint
			}
			f.group = &subworkflowRun{request: request, caller: in, out: out}
			p, f.registry, f.source, f.hidden, f.depth = request.Plan, request.Registry, g.Source, true, parent.depth+1
		case g.Source == "" && g.Loop != nil && g.Iteration == nil && n.Type == "loop":
			p, err = n.Child()
			if err != nil {
				return nil, nil, ErrCheckpoint
			}
			a := g.Loop
			if a.Count <= a.Completed || a.Completed != s.Index {
				return nil, nil, ErrCheckpoint
			}
			cfg := Loop{Count: a.Count}
			for _, path := range a.Variables {
				if len(path) != 2 || path[0] != n.ID {
					return nil, nil, ErrCheckpoint
				}
				w, ok := parent.pool.Variable(path)
				if !ok {
					return nil, nil, ErrCheckpoint
				}
				cfg.Initial = append(cfg.Initial, w)
			}
			if a.Condition {
				if r.engine.ResumeLoop == nil {
					return nil, nil, ErrCheckpoint
				}
				cfg.Break, err = r.engine.ResumeLoop(n)
				if err != nil || cfg.Break == nil {
					return nil, nil, ErrCheckpoint
				}
			}
			f.group = &loopRun{config: cfg, plan: p, parent: parent, in: in, out: out, completed: a.Completed}
		case g.Source == "" && g.Iteration != nil && g.Loop == nil && n.Type == "iteration":
			p, err = n.Child()
			if err != nil {
				return nil, nil, ErrCheckpoint
			}
			f.group, err = g.Iteration.restore(p, parent, in, out)
			if err != nil {
				return nil, nil, err
			}
		default:
			return nil, nil, ErrCheckpoint
		}
		if it, ok := f.group.(*iterationRun); ok && r.engine.FileURL != nil {
			it.config.Items.data, err = r.refresh(it.config.Items.data)
			if err != nil {
				return nil, nil, err
			}
			for i := range it.values {
				it.values[i].data, err = r.refresh(it.values[i].data)
				if err != nil {
					return nil, nil, err
				}
			}
		}
		groups[in.ID] = f
	}
	if it, ok := f.group.(*iterationRun); ok {
		if s.Index >= it.next || it.values[s.Index].Present() || it.active >= it.config.Parallelism {
			return nil, nil, ErrCheckpoint
		}
		it.active++
	}
	return f, p, nil
}

func (s *savedIteration) restore(p *Plan, parent *frame, in Invocation, out Result) (*iterationRun, error) {
	items, err := decodeValue(s.Items.Kind, s.Items.Data, s.Items.Files)
	if err != nil || !items.Kind().Array() || len(s.Output) < 2 || s.Parallelism < 1 || s.Mode != Terminate && s.Mode != ContinueOnError && s.Mode != RemoveAbnormalOutput {
		return nil, ErrCheckpoint
	}
	count := len(items.data.([]any))
	if s.Next < 1 || s.Next > count {
		return nil, ErrCheckpoint
	}
	cfg := Iteration{Items: items, Output: s.Output, Parallelism: s.Parallelism, Flatten: s.Flatten, Mode: s.Mode}
	it := &iterationRun{config: cfg, plan: p, parent: parent, in: in, out: out, next: s.Next, values: make([]Value, count)}
	if s.Failure != nil {
		it.failure = s.Failure
	}
	for i, v := range s.Values {
		if i < 0 || i >= s.Next || v.Kind == "" {
			return nil, ErrCheckpoint
		}
		it.values[i], err = decodeValue(v.Kind, v.Data, v.Files)
		if err != nil {
			return nil, ErrCheckpoint
		}
	}
	return it, nil
}
