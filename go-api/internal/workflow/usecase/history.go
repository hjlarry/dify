package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type EventStore interface {
	Record(context.Context, domain.Job, domain.Change) error
}
type lineage struct {
	iteration, loop, workflow, execution string
	iterationIndex, loopIndex            int
}

// History belongs to one dispatcher. Both sinks are called synchronously on
// its event loop. Only Visible receives chunks eligible for the response.
type History struct {
	tracer    *telemetry.Provider
	operation telemetry.Operation
	output    *chatOutput
	Forms     *RunForms
	Job       domain.Job
	Position  domain.Position
	Store     EventStore
	active    map[string]domain.NodeRecord
	frames    map[string]lineage
	previous  map[[2]string]string
	children  map[string]int
}

func NewHistory(s EventStore, j domain.Job, pos domain.Position) *History {
	h := &History{Store: s, Job: j, Position: pos, active: map[string]domain.NodeRecord{}, frames: map[string]lineage{}, previous: map[[2]string]string{}, children: map[string]int{}}
	for _, n := range pos.Open {
		h.active[n.Execution] = n
	}
	return h
}

func (h *History) Visible(ctx context.Context, e engine.Event) error {
	if e.Hidden || e.Kind != engine.NodeRunStreamChunk || e.Chunk.Text == "" {
		return nil
	}
	if h.output == nil {
		return h.writeAnswer(ctx, e.Chunk.Text, e.Chunk.Selector, false)
	}
	text, replace, err := h.output.gate.Append(ctx, e.Chunk.Text)
	if err != nil {
		return err
	}
	if err = h.writeAnswer(ctx, text, e.Chunk.Selector, replace); err != nil {
		return err
	}
	if replace {
		return errOutputBlocked
	}
	return nil
}

func (h *History) Observe(ctx context.Context, e engine.Event) error {
	if e.RunID != h.Job.Owner.Run {
		return domain.ErrRunConflict
	}
	var c domain.Change
	var err error
	switch e.Kind {
	case engine.GraphRunStarted:
		if len(h.Job.Checkpoint) > 0 {
			return nil
		}
		c.Initial = e.Reason == "initial"
		err = emitFrame(&c, h.Job, "workflow_started", engine.Fields{"id": e.RunID, "workflow_id": h.Job.Owner.Workflow, "inputs": h.Job.Inputs, "reason": e.Reason, "created_at": time.Now().Unix()})
	case engine.FrameStarted:
		path := h.frames[e.ParentFrameID]
		parent := h.active[e.ContainerInvocationID]
		switch parent.Type {
		case "iteration":
			path.iteration, path.iterationIndex = parent.Node, e.Index
		case "loop":
			path.loop, path.loopIndex = parent.Node, e.Index
		case "tool":
			path = lineage{workflow: parent.Workflow, execution: parent.Execution}
		}
		h.frames[e.FrameID] = path
		return nil
	case engine.FrameFinished:
		delete(h.frames, e.FrameID)
		return nil
	case engine.GraphEdgeTaken:
		h.previous[[2]string{e.FrameID, e.Edge.Target}] = e.Edge.Source
		return nil
	case engine.NodeRunStarted:
		err = h.startNode(&c, e)
	case engine.NodeRunSucceeded, engine.NodeRunException, engine.NodeRunFailed, engine.NodeRunRetry, engine.NodeRunPauseRequested:
		if err = h.Forms.completed(&c, e); err == nil {
			err = h.finishNode(&c, e)
		}
	case engine.NodeRunVariableUpdated:
		if !e.Hidden && h.Job.Owner.Conversation != "" {
			for _, w := range e.Writes {
				if len(w.Selector) != 2 || w.Selector[0] != "conversation" {
					continue
				}
				data, err := json.Marshal(engine.Fields{"id": w.ID, "selector": w.Selector, "name": w.Name, "description": w.Description, "value_type": w.Value.Kind(), "value": publicValue(w.Value)})
				if err != nil {
					return err
				}
				c.Variables = append(c.Variables, domain.Variable{ID: domain.VariableID(w.ID, w.Name), Data: data})
			}
		}
	case engine.NodeRunAgentLog:
		if !e.Hidden && h.output == nil {
			err = emitFrame(&c, h.Job, "agent_log", publicFields(e.AgentLog))
		}
	case engine.NodeRunReasoningChunk:
		if !e.Hidden && h.output == nil {
			err = emitFrame(&c, h.Job, "reasoning_chunk", engine.Fields{"text": e.Chunk.Text, "from_variable_selector": e.Chunk.Selector})
		}
	case engine.NodeRunIterationStarted, engine.NodeRunIterationNext, engine.NodeRunIterationSucceeded, engine.NodeRunIterationFailed, engine.NodeRunLoopStarted, engine.NodeRunLoopNext, engine.NodeRunLoopSucceeded, engine.NodeRunLoopFailed:
		if !e.Hidden {
			err = h.container(&c, e)
		}
	default:
		return nil
	}
	if err != nil {
		return err
	}
	if c.Start == nil && c.Finish == nil && len(c.Events) == 0 && len(c.Variables) == 0 {
		return nil
	}
	if err = h.Store.Record(ctx, h.Job, c); err != nil {
		return err
	}
	if n := c.Finish; h.tracer != nil && n != nil && n.Trigger != "workflow-tool" {
		// A nested tool belongs to its own app. Its internal node identifiers do
		// not belong in the caller's export.
		op := h.operation
		op.Node, op.NodeType, op.Execution, op.Started = n.Node, n.Type, n.ID, n.Created
		_, span := h.tracer.Start(ctx, "workflow.node", op)
		u := e.Result.Usage
		span.End(telemetry.Outcome{Status: n.Status, Input: u.Prompt, Output: u.Completion, Total: u.Total, Finished: n.Finished})
	}
	return nil
}

func needsFence(typ string) bool {
	switch typ {
	case "start", "end", "answer", "human-input", "if-else", "assigner", "variable-aggregator", "list-operator", "iteration", "loop", "loop-end":
		return false
	}
	return true
}

func (h *History) startNode(c *domain.Change, e engine.Event) error {
	j := h.Job
	path := h.frames[e.FrameID]
	n, ok := h.active[e.InvocationID]
	if !ok {
		n = domain.NodeRecord{ID: e.InvocationID, Execution: e.InvocationID, Node: e.NodeID, Type: e.NodeType, Title: e.NodeTitle, Created: time.Now().UTC(),
			App: j.Owner.App, Workflow: j.Owner.Workflow, Trigger: "workflow-run", Previous: h.previous[[2]string{e.FrameID, e.NodeID}]}
		if j.DebugContainer {
			n.Trigger = "single-step"
		}
		if uuid.Validate(n.ID) != nil {
			n.ID = uuid.NewString()
		}
		if e.Hidden {
			for _, tool := range j.Tools {
				if tool.Workflow == e.SourceID {
					n.Workflow, n.App, n.Trigger = e.SourceID, tool.App, "workflow-tool"
					break
				}
			}
			if n.Trigger != "workflow-tool" {
				return domain.ErrRunConflict
			}
			n.ParentWorkflow, n.ParentExecution = path.workflow, path.execution
			h.children[path.execution]++
			n.Index = h.children[path.execution]
		} else {
			h.Position.Index++
			n.Index = h.Position.Index
		}
	} else if n.Node != e.NodeID || n.Type != e.NodeType || n.Status != "paused" {
		return domain.ErrRunConflict
	}
	n.Status = "running"
	h.active[e.InvocationID] = n
	c.Start = &n
	c.Effect = needsFence(n.Type)
	if e.Hidden || n.Type == "iteration" || n.Type == "loop" {
		return nil
	}
	data := nodeData(n, path)
	data["extras"], data["agent_strategy"] = engine.Fields{}, nil
	return emitFrame(c, j, "node_started", data)
}

func nodeData(n domain.NodeRecord, path lineage) engine.Fields {
	return engine.Fields{"id": n.Execution, "node_id": n.Node, "node_type": n.Type, "title": n.Title, "index": n.Index, "predecessor_node_id": optional(n.Previous),
		"created_at": n.Created.Unix(), "iteration_id": optional(path.iteration), "loop_id": optional(path.loop), "inputs": nil, "inputs_truncated": false}
}

func (h *History) finishNode(c *domain.Change, e engine.Event) error {
	n, ok := h.active[e.InvocationID]
	if !ok || n.Node != e.NodeID {
		return domain.ErrRunConflict
	}
	n.Finished, n.Error = time.Now().UTC(), e.Error
	n.Status = map[engine.EventKind]string{engine.NodeRunRetry: "retry", engine.NodeRunException: "exception", engine.NodeRunPauseRequested: "paused", engine.NodeRunFailed: "failed", engine.NodeRunSucceeded: "succeeded"}[e.Kind]
	if h.Job.Origin == "debugger" && !e.Hidden {
		var err error
		c.Draft, err = DraftOutputs(n, e.Result, e.ContainerID != "")
		if err != nil {
			return err
		}
	}
	result := e.Result
	if wait := e.PauseReason; e.Kind == engine.NodeRunPauseRequested && wait.WaitType == domain.ExternalAgentWait {
		result.Process = engine.Fields{"external_invocation_id": wait.SessionID}
		result.Metadata = engine.Fields{"agent_log": engine.Fields{"invocation_id": wait.SessionID, "external_wait": true, "frame_id": wait.FrameID}}
	}
	if n.Type == "start" {
		// The debugger can reset these two editable system variables from
		// the recorded start. Never persist the flattened environment here.
		result.Outputs = result.Inputs
		if h.Job.Origin == "debugger" {
			result.Outputs = engine.Fields{}
			maps.Copy(result.Outputs, result.Inputs)
			for _, key := range []string{"sys.files", "sys.query"} {
				if value, ok := e.Result.Outputs[key]; ok {
					result.Outputs[key] = value
				}
			}
		}
	}
	inputs, outputs, process, meta := publicFields(result.Inputs), publicFields(result.Outputs), publicFields(result.Process), publicFields(result.Metadata)
	if e.ContainerID != "" {
		if meta == nil {
			meta = engine.Fields{}
		}
		path := h.frames[e.FrameID]
		if _, set := meta["iteration_id"]; !set && path.iteration != "" {
			meta["iteration_id"], meta["iteration_index"] = path.iteration, path.iterationIndex
		}
		if _, set := meta["loop_id"]; !set && path.loop != "" {
			meta["loop_id"], meta["loop_index"] = path.loop, path.loopIndex
		}
	}
	for _, field := range []struct {
		src engine.Fields
		dst *json.RawMessage
	}{{inputs, &n.Inputs}, {outputs, &n.Outputs}, {process, &n.Process}, {meta, &n.Metadata}} {
		if field.src != nil {
			raw, err := json.Marshal(field.src)
			if err != nil {
				return err
			}
			*field.dst = raw
		}
	}
	if !e.Hidden && h.Job.Message != "" && len(result.Sources) > 0 {
		var features struct {
			Resource struct{ Enabled bool } `json:"retriever_resource"`
		}
		if json.Unmarshal([]byte(h.Job.Definition.Features), &features) == nil && features.Resource.Enabled {
			c.Sources = result.Sources
		}
	}
	c.Finish = &n
	delete(h.active, e.InvocationID)
	kind := "node_finished"
	if n.Status == "retry" {
		kind = "node_retry"
		next := n
		next.ID, next.Status, next.Created, next.Finished = uuid.NewString(), "running", n.Finished, time.Time{}
		next.Inputs, next.Outputs, next.Metadata, next.Process, next.Error = nil, nil, nil, nil, ""
		h.active[e.InvocationID] = next
		c.Start = &next
		c.Effect = true
	}
	if e.Hidden || n.Type == "iteration" || n.Type == "loop" || n.Status == "paused" {
		return nil
	}
	data := nodeData(n, h.frames[e.FrameID])
	maps.Copy(data, engine.Fields{"inputs": inputs, "outputs": outputs, "process_data": process, "inputs_truncated": false, "outputs_truncated": false, "process_data_truncated": false,
		"execution_metadata": meta, "status": n.Status, "error": optional(n.Error), "elapsed_time": max(0, n.Finished.Sub(n.Created).Seconds()), "finished_at": n.Finished.Unix(), "files": outputFiles(outputs)})
	if kind == "node_retry" {
		data["retry_index"] = e.RetryIndex
	}
	return h.nodeFrame(c, kind, data)
}

func (h *History) container(c *domain.Change, e engine.Event) error {
	n, ok := h.active[e.InvocationID]
	if !ok {
		return domain.ErrRunConflict
	}
	now := time.Now().UTC()
	data := engine.Fields{"id": n.Node, "node_id": n.Node, "node_type": n.Type, "title": n.Title, "created_at": now.Unix(), "extras": engine.Fields{}}
	kind := n.Type
	dict := func(d engine.Fields) engine.Fields {
		if d == nil {
			return engine.Fields{}
		}
		return publicFields(d)
	}
	switch e.Kind {
	case engine.NodeRunIterationNext, engine.NodeRunLoopNext:
		kind += "_next"
		data["index"] = e.Index
		if n.Type == "loop" {
			data["pre_loop_output"] = engine.Fields{}
		}
	case engine.NodeRunIterationStarted, engine.NodeRunLoopStarted:
		kind += "_started"
		data["inputs"], data["inputs_truncated"], data["metadata"] = dict(e.Result.Inputs), false, dict(e.Result.Metadata)
	default:
		kind += "_completed"
		status := "succeeded"
		if e.Error != "" {
			status = "failed"
		}
		maps.Copy(data, engine.Fields{"inputs": dict(e.Result.Inputs), "inputs_truncated": false, "outputs": dict(e.Result.Outputs), "outputs_truncated": false, "status": status,
			"error": optional(e.Error), "elapsed_time": now.Sub(n.Created).Seconds(), "total_tokens": e.Result.Usage.Total, "execution_metadata": dict(e.Result.Metadata), "finished_at": now.Unix(), "steps": cmp.Or(e.Index, h.Position.Index)})
	}
	return h.nodeFrame(c, kind, data)
}
