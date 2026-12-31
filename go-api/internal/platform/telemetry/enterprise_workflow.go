package telemetry

import (
	"cmp"
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

const (
	workflowRun = "dify.workflow.run"
	nodeRun     = "dify.node.execution"
	draftRun    = "dify.node.execution.draft"
)

var ErrSourceMissing = errors.New("telemetry source unavailable")

func (e *Enterprise) Workflow(ctx context.Context, scope Scope, id, trace string, draft bool) {
	if e == nil {
		return
	}
	name := workflowRun
	if draft {
		name = draftRun
	}
	e.enqueue(ctx, enterpriseEvent{Name: name, Tenant: scope.Tenant, App: scope.App, Execution: id, Trace: trace})
}

type ExecutionSummary struct {
	Start, End      time.Time
	Elapsed         float64
	Status, Error   string
	Usage           TokenUsage
	Inputs, Outputs map[string]any
}

type WorkflowRecord struct {
	Scope
	ExecutionSummary
	Run, Workflow, Version, User, Message, Conversation string
	Trace, Trigger, Query, AppName, WorkspaceName       string
	ParentRun, ParentExecution                          string
	Nodes                                               []NodeRecord
}

type NodeRecord struct {
	ExecutionSummary
	Execution, Node, Type, Title, Predecessor string
	Index                                     int64
	Iteration, Loop, Parallel, Tool, Plugin   string
	IterationIndex, LoopIndex                 *int64
	Currency                                  string
	Price                                     float64
	Process                                   map[string]any
}

func scalarAttributes(values map[string]any) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, len(values))
	for k, v := range values {
		switch m := v.(type) {
		case string:
			attrs = append(attrs, attribute.String(k, m))
		case int64:
			attrs = append(attrs, attribute.Int64(k, m))
		case float64:
			attrs = append(attrs, attribute.Float64(k, m))
		case bool:
			attrs = append(attrs, attribute.Bool(k, m))
		}
	}
	return attrs
}

func (w WorkflowRecord) identity() map[string]any {
	attrs := map[string]any{
		"dify.trace_id": cmp.Or(w.Trace, w.Run), "dify.tenant_id": w.Tenant, "dify.app_id": w.App,
		"dify.workflow.id": w.Workflow, "dify.workflow.run_id": w.Run,
	}
	if w.Message != "" {
		attrs["dify.message.id"] = w.Message
	}
	if w.Conversation != "" {
		attrs["dify.conversation.id"] = w.Conversation
	}
	if w.User != "" {
		attrs["gen_ai.user.id"] = w.User
	}
	return attrs
}

func (w WorkflowRecord) actor() string {
	if w.User == "" {
		return "anonymous"
	}
	return "user:" + w.User
}

func (e *Enterprise) workflow(ctx context.Context, w WorkflowRecord, draft bool) {
	if !draft {
		ref := "ref:workflow_run_id=" + w.Run
		attrs := w.identity()
		attrs["dify.workflow.status"] = w.Status
		attrs["dify.workflow.error"] = e.failure(w.Error, ref)
		attrs["dify.workflow.elapsed_time"] = w.Elapsed
		attrs["dify.invoke_from"] = w.Trigger
		attrs["dify.invoked_by"] = w.actor()
		attrs["gen_ai.usage.total_tokens"] = w.Usage.Total
		if w.ParentRun != "" {
			attrs["dify.parent.workflow.run_id"] = w.ParentRun
			attrs["dify.parent.node.execution_id"] = w.ParentExecution
		}
		e.span(ctx, workflowRun, cmp.Or(w.ParentRun, w.Run), w.Run, w.ParentExecution, w.Start, w.End, scalarAttributes(attrs))
		attrs["dify.app.name"], attrs["dify.workspace.name"] = w.AppName, w.WorkspaceName
		attrs["dify.workflow.version"] = w.Version
		attrs["dify.workflow.inputs"] = e.content(w.Inputs, ref)
		attrs["dify.workflow.outputs"] = e.content(w.Outputs, ref)
		attrs["dify.workflow.query"] = e.content(w.Query, ref)
		e.detail(ctx, "span_detail", workflowRun, w.Tenant, w.User, w.Run, w.Run, attrs)
		e.tokens(ctx, w.Scope, "workflow", "", w.Usage)
		status := attribute.String("status", w.Status)
		kind := attribute.String("type", "workflow")
		e.counters["dify.requests.total"].Add(ctx, 1, w.labels(kind, status, attribute.String("invoke_from", w.Trigger)))
		e.durations["dify.workflow.duration"].Record(ctx, w.End.Sub(w.Start).Seconds(), w.labels(status))
		if w.Error != "" {
			e.counters["dify.errors.total"].Add(ctx, 1, w.labels(kind))
		}
	}
	for _, n := range w.Nodes {
		e.node(ctx, w, n, draft)
	}
}

func (e *Enterprise) node(ctx context.Context, w WorkflowRecord, n NodeRecord, draft bool) {
	name, kind, parent := nodeRun, "node", w.Run
	if draft {
		name, kind, parent = draftRun, "draft_node", ""
	}
	ref := "ref:node_execution_id=" + n.Execution
	attrs := w.identity()
	attrs["dify.node.execution_id"] = n.Execution
	attrs["dify.node.id"], attrs["dify.node.type"], attrs["dify.node.title"] = n.Node, n.Type, n.Title
	attrs["dify.node.status"], attrs["dify.node.elapsed_time"], attrs["dify.node.index"] = n.Status, n.Elapsed, n.Index
	attrs["dify.node.invoked_by"] = w.actor()
	attrs["gen_ai.usage.total_tokens"] = n.Usage.Total
	if n.Error != "" {
		attrs["dify.node.error"] = e.failure(n.Error, ref)
	}
	if n.Usage.Prompt != nil {
		attrs["gen_ai.usage.input_tokens"] = *n.Usage.Prompt
	}
	if n.Usage.Completion != nil {
		attrs["gen_ai.usage.output_tokens"] = *n.Usage.Completion
	}
	for key, value := range map[string]string{
		"dify.node.predecessor_node_id": n.Predecessor, "dify.node.iteration_id": n.Iteration, "dify.node.loop_id": n.Loop,
		"dify.node.parallel_id": n.Parallel, "gen_ai.request.model": n.Usage.Model, "gen_ai.provider.name": n.Usage.Provider,
	} {
		if value != "" {
			attrs[key] = value
		}
	}
	e.span(ctx, name, cmp.Or(w.ParentRun, w.Run), n.Execution, parent, n.Start, n.End, scalarAttributes(attrs))
	attrs["dify.app.name"], attrs["dify.workspace.name"], attrs["dify.invoke_from"] = w.AppName, w.WorkspaceName, w.Trigger
	attrs["dify.node.total_price"], attrs["dify.node.currency"] = n.Price, n.Currency
	attrs["gen_ai.tool.name"], attrs["dify.plugin.name"] = n.Tool, n.Plugin
	attrs["dify.node.iteration_index"], attrs["dify.node.loop_index"] = n.IterationIndex, n.LoopIndex
	attrs["dify.node.inputs"] = e.content(n.Inputs, ref)
	attrs["dify.node.outputs"] = e.content(n.Outputs, ref)
	attrs["dify.node.process_data"] = e.content(n.Process, ref)
	e.detail(ctx, "span_detail", name, w.Tenant, w.User, w.Run, n.Execution, attrs)
	if n.Usage.Total != 0 {
		e.tokens(ctx, w.Scope, "node_execution", n.Type, n.Usage)
	}
	labels := []attribute.KeyValue{attribute.String("node_type", n.Type), attribute.String("model_provider", n.Usage.Provider), attribute.String("model_name", n.Usage.Model)}
	requestType := attribute.String("type", kind)
	e.counters["dify.requests.total"].Add(ctx, 1, w.labels(append(labels, requestType, attribute.String("status", n.Status))...))
	if n.Error != "" {
		e.counters["dify.errors.total"].Add(ctx, 1, w.labels(append(labels, requestType)...))
	}
	if n.Plugin != "" && (n.Type == "tool" || n.Type == "knowledge-retrieval") {
		labels = append(labels, attribute.String("plugin_name", n.Plugin))
	}
	e.durations["dify.node.duration"].Record(ctx, n.Elapsed, w.labels(labels...))
}
