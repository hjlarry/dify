package engine

import (
	"encoding/json"
	"maps"
	"slices"
)

// ResolveGraphonSource must authorize the recorded edge from the calling
// workflow and return the original published plan in the current tenant.
type ResolveGraphonSource func(caller Node, source WorkflowReference) (*Plan, error)
type WorkflowReference struct {
	App      string `json:"source_app_id"`
	Workflow string `json:"source_workflow_id"`
	Revision string `json:"source_workflow_version"`
	Depth    int    `json:"call_depth"`
}

type pythonContainer struct {
	Kind          string
	Invocation    string `json:"invocation_id"`
	Frame         string `json:"frame_id"`
	Node          string `json:"node_id"`
	Root          string `json:"root_node_id"`
	Inputs        json.RawMessage
	Outputs       json.RawMessage
	Completed     int `json:"completed_count"`
	Usage         Usage
	LoopCount     int                 `json:"loop_count"`
	Variables     map[string]Selector `json:"loop_variable_selectors"`
	Items         []json.RawMessage
	Output        Selector      `json:"output_selector"`
	Mode          IterationMode `json:"error_handle_mode"`
	Flatten       bool          `json:"flatten_output"`
	Parallelism   int           `json:"parallel_nums"`
	Scheduled     int           `json:"scheduled_count"`
	ResumePending bool          `json:"resume_pending"`
	Payload       string
}
type pythonChild struct {
	Kind   string
	ID     string `json:"frame_id"`
	Caller string `json:"parent_invocation_id"`
	Root   string `json:"root_node_id"`
	Index  int
	Break  bool `json:"reached_break"`
	Errors []string
	State  pythonFrame `json:"runtime_data"`
}

func (a pythonContainer) group(n Node, attempt, depth int, resolve ResolveGraphonSource) (*savedGroup, *Plan, error) {
	g := &savedGroup{Node: a.Node, Attempt: attempt, Result: savedResult{Usage: a.Usage, Handle: "source"}}
	if a.Completed < 0 || a.ResumePending || !validUsage(a.Usage) {
		return nil, nil, ErrCheckpoint
	}
	if a.Kind == "custom" {
		var payload struct {
			WorkflowReference
			Version   string
			LogInputs json.RawMessage `json:"inputs_for_log"`
		}
		if n.Type != "tool" || resolve == nil || json.Unmarshal([]byte(a.Payload), &payload) != nil || payload.Version != "1" ||
			payload.App == "" || payload.Workflow == "" || payload.Revision == "" || payload.Depth != depth+1 {
			return nil, nil, ErrCheckpoint
		}
		inputs, _, err := importOutputs(payload.LogInputs)
		if err != nil {
			return nil, nil, err
		}
		g.Result.Inputs = inputs
		p, err := resolve(n, payload.WorkflowReference)
		if err != nil || p == nil {
			return nil, nil, ErrCheckpoint
		}
		g.Source = payload.Workflow
		return g, p, nil
	}
	p, err := n.Child()
	if err != nil || p.root != a.Root || n.Type != a.Kind {
		return nil, nil, ErrCheckpoint
	}
	switch a.Kind {
	case "loop":
		inputs, _, err := importOutputs(a.Inputs)
		if err != nil || a.Completed >= a.LoopCount {
			return nil, nil, ErrCheckpoint
		}
		g.Result.Inputs = inputs
		var cfg struct {
			Break     []json.RawMessage        `json:"break_conditions"`
			Variables []struct{ Label string } `json:"loop_variables"`
			Count     int                      `json:"loop_count"`
		}
		if n.Decode(&cfg) != nil || cfg.Count != a.LoopCount || len(cfg.Variables) != len(a.Variables) {
			return nil, nil, ErrCheckpoint
		}
		g.Loop = &savedLoop{Count: a.LoopCount, Completed: a.Completed, Condition: len(cfg.Break) > 0}
		for _, v := range cfg.Variables {
			path := a.Variables[v.Label]
			if !slices.Equal(path, Selector{n.ID, v.Label}) {
				return nil, nil, ErrCheckpoint
			}
			g.Loop.Variables = append(g.Loop.Variables, path)
		}
	case "iteration":
		var slots map[int]json.RawMessage
		if a.Scheduled > len(a.Items) || a.Scheduled <= a.Completed || json.Unmarshal(a.Outputs, &slots) != nil {
			return nil, nil, ErrCheckpoint
		}
		items := make([]any, len(a.Items))
		for i, raw := range a.Items {
			seg, err := importOutput(raw)
			if err != nil {
				return nil, nil, err
			}
			v, err := decodeValue(seg.Kind, seg.Data, seg.Files)
			if err != nil {
				return nil, nil, err
			}
			items[i] = v.Raw()
		}
		list, err := saveOutput(items)
		if err != nil {
			return nil, nil, err
		}
		g.Result.Inputs = savedFields{"iterator_selector": list}
		it := &savedIteration{Items: list, Output: a.Output, Parallelism: a.Parallelism, Flatten: a.Flatten, Mode: a.Mode, Next: a.Scheduled, Values: map[int]savedOutput{}}
		for i, raw := range slots {
			if i < 0 || i >= a.Scheduled {
				return nil, nil, ErrCheckpoint
			}
			it.Values[i], err = importOutput(raw)
			if err != nil {
				return nil, nil, err
			}
		}
		g.Iteration = it
	default:
		return nil, nil, ErrCheckpoint
	}
	return g, p, nil
}

func (py pythonRuntime) addFrames(c *checkpoint, plans map[string]*Plan, busy map[taskKey]bool, executions map[taskKey]pythonNode, resolve ResolveGraphonSource) error {
	if len(py.Runs) == 0 && len(py.Frames) == 0 {
		return nil
	}
	runs := map[string]pythonContainer{}
	children := map[string][]pythonChild{}
	for _, a := range py.Runs {
		if a.Invocation == "" || runs[a.Invocation].Node != "" || a.Node == "" {
			return ErrCheckpoint
		}
		runs[a.Invocation] = a
	}
	for _, f := range py.Frames {
		if f.ID == "" || f.Caller == "" || runs[f.Caller].Kind != f.Kind || len(f.Errors) > 0 {
			return ErrCheckpoint
		}
		children[f.Caller] = append(children[f.Caller], f)
	}
	// Python does not promise topological serialization order. Restore parents
	// before children and reject orphaned or cyclic invocation references.
	depths := map[string]int{"root": 0}
	for len(runs) > 0 {
		before := len(runs)
		for _, id := range slices.Sorted(maps.Keys(runs)) {
			a := runs[id]
			parent := plans[a.Frame]
			if parent == nil {
				continue
			}
			list := children[id]
			if len(list) == 0 || a.Kind != "iteration" && len(list) != 1 || a.Kind == "iteration" && len(list) != a.Scheduled-a.Completed {
				return ErrCheckpoint
			}
			n, ok := parent.nodes[a.Node]
			if !ok {
				return ErrCheckpoint
			}
			g, plan, err := a.group(n, 1+executions[taskKey{a.Frame, a.Node}].Retry, depths[a.Frame], resolve)
			if err != nil {
				return err
			}
			slices.SortFunc(list, func(a, b pythonChild) int { return a.Index - b.Index })
			for i, child := range list {
				if plans[child.ID] != nil || child.Index < 0 || child.Root != "" && child.Root != plan.root {
					return ErrCheckpoint
				}
				sf, err := plan.pythonFrame(child.ID, py.Version, child.State, busy)
				if err != nil {
					return err
				}
				c.Sequence++
				sf.Index, sf.Parent, sf.Caller, sf.Break, sf.Opened = child.Index, a.Frame, id, child.Break, c.Sequence
				depths[child.ID] = depths[a.Frame]
				if i == 0 {
					sf.Group = g
				}
				if a.Kind == "custom" {
					depths[child.ID]++
				} else if sf.Steps > 0 && slices.Contains(sf.Completed, plan.root) {
					// Python counts the child entry marker as a step in its private frame.
					sf.Steps--
				}
				plans[child.ID] = plan
				c.TotalSteps += sf.Steps
				c.Usage.add(sf.Usage)
				c.Frames = append(c.Frames, sf)
			}
			delete(runs, id)
		}
		if before == len(runs) {
			return ErrCheckpoint
		}
	}
	return nil
}
