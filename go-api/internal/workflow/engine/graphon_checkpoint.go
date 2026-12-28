package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// GraphonSnapshot contains just the engine portion of a Python pause.
// Deployment, user and storage ownership belong to the host.
type GraphonSnapshot struct {
	ResolveSource   ResolveGraphonSource
	RunID           string
	Elapsed         time.Duration
	Runtime, Filter []byte
}

type pythonFrame struct {
	Pool    json.RawMessage      `json:"variable_pool"`
	Outputs json.RawMessage      `json:"outputs"`
	Usage   *Usage               `json:"llm_usage"`
	Steps   *int                 `json:"node_run_steps"`
	Nodes   map[string]EdgeState `json:"graph_node_states"`
	Edges   map[string]EdgeState `json:"graph_edge_states"`
}
type pythonRuntime struct {
	pythonFrame
	Version   string
	Start     *float64          `json:"start_at"`
	Execution string            `json:"graph_execution"`
	Ready     string            `json:"ready_queue"`
	Deferred  string            `json:"deferred_ready_tasks"`
	Runs      []pythonContainer `json:"container_runs"`
	Frames    []pythonChild     `json:"container_frames"`
	// Graphon runtime v1 used one full-graph state and two node ID lists.
	Graph         *struct{ Nodes, Edges map[string]EdgeState } `json:"graph_state"`
	PausedNodes   []string                                     `json:"paused_nodes"`
	DeferredNodes []string                                     `json:"deferred_nodes"`
}
type pythonNode struct {
	Frame     string `json:"frame_id"`
	ID        string `json:"node_id"`
	Retry     int    `json:"retry_count"`
	Execution string `json:"execution_id"`
}
type pythonExecution struct {
	Version                             string
	Workflow                            string `json:"workflow_id"`
	Started, Completed, Aborted, Paused bool
	Error                               json.RawMessage
	Reasons                             []PauseReason `json:"pause_reasons"`
	Exceptions                          int           `json:"exceptions_count"`
	Nodes                               []pythonNode  `json:"node_executions"`
}

type taskKey struct{ Frame, Node string }

func pythonTasks(raw string) ([]taskKey, error) {
	var q struct {
		Version string
		Items   []json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &q) != nil || q.Items == nil || q.Version != "1.0" && q.Version != "2.0" {
		return nil, ErrCheckpoint
	}
	var tasks []taskKey
	for _, data := range q.Items {
		var t struct {
			Kind  string
			Frame string `json:"frame_id"`
			Node  string `json:"node_id"`
		}
		if q.Version == "1.0" {
			t.Frame = "root"
			if json.Unmarshal(data, &t.Node) != nil {
				return nil, ErrCheckpoint
			}
		} else if json.Unmarshal(data, &t) != nil || t.Kind != "start" {
			return nil, ErrCheckpoint
		}
		if t.Frame == "" || t.Node == "" {
			return nil, ErrCheckpoint
		}
		tasks = append(tasks, taskKey{t.Frame, t.Node})
	}
	return tasks, nil
}

func (py *pythonRuntime) tasks() ([]taskKey, error) {
	ready, err := pythonTasks(py.Ready)
	if err != nil {
		return nil, err
	}
	switch py.Version {
	case "1.0":
		if py.Graph == nil || py.PausedNodes == nil || py.DeferredNodes == nil {
			return nil, ErrCheckpoint
		}
		py.Nodes, py.Edges = py.Graph.Nodes, py.Graph.Edges
		for _, id := range append(py.PausedNodes, py.DeferredNodes...) {
			ready = append(ready, taskKey{"root", id})
		}
	case "2.0", "3.0":
		if py.Frames == nil || py.Runs == nil {
			return nil, ErrCheckpoint
		}
		deferred, err := pythonTasks(py.Deferred)
		if err != nil {
			return nil, err
		}
		ready = append(ready, deferred...)
	default:
		return nil, ErrCheckpoint
	}
	return ready, nil
}

func importOutputs(data json.RawMessage) (savedFields, []string, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, nil, ErrCheckpoint
	}
	fields := savedFields{}
	var order []string
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if !ok || err != nil || fields[name].Kind != "" {
			return nil, nil, ErrCheckpoint
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, nil, ErrCheckpoint
		}
		v, err := importOutput(raw)
		if err != nil {
			return nil, nil, err
		}
		fields[name] = v
		order = append(order, name)
	}
	return fields, order, nil
}

func importOutput(data json.RawMessage) (savedOutput, error) {
	var seg struct {
		Kind  Kind `json:"value_type"`
		Value json.RawMessage
	}
	if json.Unmarshal(data, &seg) == nil && seg.Kind != "" && seg.Value != nil {
		v, err := DecodeValue(seg.Kind, seg.Value)
		if err != nil {
			return savedOutput{}, ErrCheckpoint
		}
		return saveOutput(v)
	}
	v, err := DecodeValue("", data)
	if err != nil {
		return savedOutput{}, ErrCheckpoint
	}
	return saveOutput(v.Raw())
}

func (p *Plan) pythonFrame(frameID, version string, py pythonFrame, busy map[taskKey]bool) (savedFrame, error) {
	if py.Usage == nil || py.Steps == nil || py.Nodes == nil || py.Edges == nil || *py.Steps < 0 || !validUsage(*py.Usage) {
		return savedFrame{}, ErrCheckpoint
	}
	if _, err := RestorePool(py.Pool); err != nil {
		return savedFrame{}, ErrCheckpoint
	}
	outputs, order, err := importOutputs(py.Outputs)
	if err != nil {
		return savedFrame{}, err
	}
	f := savedFrame{ID: frameID, Plan: p.fingerprint(), Variables: py.Pool, Outputs: outputs, Order: order, Edges: map[string]EdgeState{}, Steps: *py.Steps, Usage: *py.Usage}
	sched := newSchedule(p)
	for key, state := range py.Edges {
		if version != "3.0" {
			key = p.legacyEdges[key]
			if key == "" {
				continue
			}
		}
		if _, ok := sched.edges[key]; ok {
			f.Edges[key] = state
		}
	}
	for _, id := range p.order {
		if sched.nodes[id] == nil {
			continue
		}
		state := py.Nodes[id]
		if state != Unknown && state != Taken && state != Skipped {
			return savedFrame{}, ErrCheckpoint
		}
		// On the second pause, Graphon may still report a resumed human node
		// as unknown even though its selected edge has been committed.
		selected := false
		for _, e := range p.outgoing[id] {
			if f.Edges[e.ID] == Taken {
				selected = true
			}
		}
		if !busy[taskKey{frameID, id}] && (state == Taken || state == Unknown && selected) {
			f.Completed = append(f.Completed, id)
		}
	}
	if _, err = restoreSchedule(p, f); err != nil {
		return savedFrame{}, err
	}
	return f, nil
}

// ImportGraphon translates a stopped Python runtime once. It never modifies
// the historical object and never starts a node to reconstruct missing data.
func ImportGraphon(p *Plan, in GraphonSnapshot) ([]byte, error) {
	if p == nil || in.RunID == "" || in.Elapsed < 0 || len(in.Runtime)+len(in.Filter) > maxCheckpointBytes {
		return nil, ErrCheckpoint
	}
	var py pythonRuntime
	var exec pythonExecution
	if json.Unmarshal(in.Runtime, &py) != nil || py.Start == nil || json.Unmarshal([]byte(py.Execution), &exec) != nil ||
		!exec.Started || exec.Aborted || exec.Completed || !exec.Paused || len(exec.Reasons) == 0 || exec.Exceptions < 0 || exec.Workflow == "" ||
		exec.Version != "2.0" && exec.Version != "1.0" || len(exec.Error) > 0 && string(exec.Error) != "null" {
		return nil, ErrCheckpoint
	}
	tasks, err := py.tasks()
	if err != nil {
		return nil, err
	}
	busy := map[taskKey]bool{}
	for _, key := range tasks {
		busy[key] = true
	}
	for _, a := range py.Runs {
		key := taskKey{a.Frame, a.Node}
		if busy[key] {
			return nil, ErrCheckpoint
		}
		busy[key] = true
	}
	root, err := p.pythonFrame("root", py.Version, py.pythonFrame, busy)
	if err != nil {
		return nil, err
	}
	c := &checkpoint{RunID: in.RunID, Usage: root.Usage, TotalSteps: root.Steps, Elapsed: in.Elapsed, Exceptions: exec.Exceptions, Frames: []savedFrame{root}}
	ids := map[taskKey]pythonNode{}
	for _, n := range exec.Nodes {
		if exec.Version == "1.0" {
			n.Frame = "root"
		}
		key := taskKey{n.Frame, n.ID}
		if n.Retry < 0 || n.Frame == "" || n.ID == "" || ids[key].ID != "" || exec.Version == "2.0" && n.Execution == "" {
			return nil, ErrCheckpoint
		}
		ids[key] = n
	}
	plans := map[string]*Plan{"root": p}
	if err := py.addFrames(c, plans, busy, ids, in.ResolveSource); err != nil {
		return nil, err
	}
	pauses := map[string]PauseReason{}
	for _, reason := range exec.Reasons {
		if reason.Type != "hitl_required" || reason.NodeID == "" || reason.SessionID == "" || strings.HasPrefix(reason.SessionID, "hitlv2:") || pauses[reason.SessionID].SessionID != "" {
			return nil, ErrCheckpoint
		}
		pauses[reason.SessionID] = reason
	}
	seen := map[taskKey]bool{}
	for _, key := range tasks {
		plan := plans[key.Frame]
		if seen[key] || plan == nil {
			return nil, ErrCheckpoint
		}
		seen[key] = true
		n, ok := plan.nodes[key.Node]
		if !ok {
			return nil, ErrCheckpoint
		}
		execution := ids[key]
		index := slices.IndexFunc(c.Frames, func(f savedFrame) bool { return f.ID == key.Frame })
		if index < 0 {
			return nil, ErrCheckpoint
		}
		sf := &c.Frames[index]
		if n.Type == "human-input" {
			if exec.Version == "1.0" && execution.Execution == "" {
				for id, reason := range pauses {
					if reason.NodeID == key.Node {
						execution.Execution = id
						break
					}
				}
			}
			if reason, ok := pauses[execution.Execution]; ok {
				if reason.NodeID != key.Node || execution.Retry != 0 {
					return nil, ErrCheckpoint
				}
				c.Pauses = append(c.Pauses, savedPause{Frame: key.Frame, Node: key.Node, ID: execution.Execution, Session: reason.SessionID})
				delete(pauses, execution.Execution)
				continue
			}
		}
		if execution.Retry > 0 {
			if execution.Retry > n.failure.retries || execution.Execution == "" {
				return nil, ErrCheckpoint
			}
			c.Retries = append(c.Retries, savedRetry{Frame: key.Frame, Node: key.Node, ID: execution.Execution, Attempt: execution.Retry + 1})
			continue
		}
		if execution.Execution != "" {
			if sf.DeferredIDs == nil {
				sf.DeferredIDs = map[string]string{}
			}
			sf.DeferredIDs[key.Node] = execution.Execution
		}
		if len(sf.Ready) == 0 {
			c.Ready = append(c.Ready, sf.ID)
		}
		sf.Ready = append(sf.Ready, key.Node)
	}
	if len(pauses) > 0 || c.TotalSteps <= 0 {
		return nil, ErrCheckpoint
	}
	c.Stream, err = pythonStream(in.Filter, c, plans)
	if err != nil {
		return nil, err
	}
	return encodeCheckpoint(c)
}
