package repo

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func enterpriseSourceError(err error) error {
	if errors.Is(err, domain.ErrTraceSource) || errors.Is(err, domain.ErrTracePayload) {
		return errors.Join(err, telemetry.ErrSourceMissing)
	}
	return err
}

// Reconstruct after commit using the same scoped node tree as application
// traces. Only identifiers cross the queue, never prompts or provider output.
func (s *Store) EnterpriseWorkflow(ctx context.Context, scope telemetry.Scope, source string, draft bool) (telemetry.WorkflowRecord, error) {
	out := telemetry.WorkflowRecord{Scope: scope, Run: source}
	snap := domain.TraceSnapshot{Ref: domain.TraceRunRef{Tenant: scope.Tenant, App: scope.App}, Source: source}
	if draft {
		id, err := sqlc.New(s.Pool).TraceDraftIdentity(ctx, sqlc.TraceDraftIdentityParams{Tenant: scope.Tenant, App: scope.App, Source: source})
		if err != nil {
			return out, enterpriseSourceError(missing(err, domain.ErrTraceSource))
		}
		n, err := s.TracePreviewRecord(ctx, snap)
		if err != nil {
			return out, enterpriseSourceError(err)
		}
		out.Workflow, out.User = n.Workflow, id.Actor
		out.AppName, out.WorkspaceName = id.AppName, id.WorkspaceName
		n.Execution = n.ID
		out.Nodes = []telemetry.NodeRecord{enterpriseNode(n)}
		return out, nil
	}
	w, err := s.TraceWorkflowRecord(ctx, snap)
	if err != nil {
		return out, enterpriseSourceError(err)
	}
	if w.End.IsZero() || w.Status == "paused" || w.Status == "running" {
		return out, domain.ErrTraceSource
	}
	out.Workflow, out.User, out.Message, out.Query = w.Workflow, w.User, w.Message, w.Query
	out.Start, out.End, out.Status, out.Error = w.Start, w.End, w.Status, w.Failure
	out.Inputs, out.Outputs = w.Inputs, w.Outputs
	out.Elapsed, _ = w.Attributes["elapsed_time"].(float64)
	out.Usage.Total, _ = w.Attributes["total_tokens"].(int64)
	out.AppName, _ = w.Attributes["app_name"].(string)
	out.WorkspaceName, _ = w.Attributes["workspace_name"].(string)
	out.Conversation, _ = w.Attributes["conversation_id"].(string)
	out.Version, _ = w.Attributes["version"].(string)
	out.Trigger, _ = w.Attributes["triggered_from"].(string)
	var prompt, completion int64
	for _, row := range w.Nodes {
		n := enterpriseNode(row)
		// Nested workflow-tool calls count towards the run's usage, but
		// do not generate duplicate outer node spans in the Enterprise sink.
		if n.Usage.Prompt != nil {
			prompt += *n.Usage.Prompt
		}
		if n.Usage.Completion != nil {
			completion += *n.Usage.Completion
		}
		if row.ToolParent == "" {
			out.Nodes = append(out.Nodes, n)
		}
	}
	out.Usage.Prompt, out.Usage.Completion = &prompt, &completion
	return out, nil
}

func telemetryCount(value any) *int64 {
	n, ok := value.(json.Number)
	if !ok {
		return nil
	}
	i, err := n.Int64()
	if err != nil {
		f, err := n.Float64()
		if err != nil || f < 0 || f >= math.MaxInt64 {
			return nil
		}
		i = int64(f)
	}
	if i < 0 {
		return nil
	}
	return &i
}

func enterpriseNode(n domain.TraceNode) telemetry.NodeRecord {
	r := telemetry.NodeRecord{
		ExecutionSummary: telemetry.ExecutionSummary{Start: n.Start, End: n.End, Elapsed: n.Elapsed, Status: n.Status, Error: n.Failure, Inputs: n.Inputs, Outputs: n.Outputs},
		Execution:        n.Execution, Node: n.Node, Type: n.Type, Title: n.Title, Predecessor: n.Predecessor, Index: n.Index, Process: n.Process,
	}
	meta := n.Metadata
	if total := telemetryCount(meta["total_tokens"]); total != nil {
		r.Usage.Total = *total
	}
	usage, _ := n.Outputs["usage"].(map[string]any)
	r.Usage.Prompt = telemetryCount(usage["prompt_tokens"])
	r.Usage.Completion = telemetryCount(usage["completion_tokens"])
	r.Usage.Provider, _ = n.Process["model_provider"].(string)
	r.Usage.Model, _ = n.Process["model_name"].(string)
	r.Iteration, _ = meta["iteration_id"].(string)
	r.Loop, _ = meta["loop_id"].(string)
	r.Parallel, _ = meta["parallel_id"].(string)
	r.IterationIndex = telemetryCount(meta["iteration_index"])
	r.LoopIndex = telemetryCount(meta["loop_index"])
	tool, _ := meta["tool_info"].(map[string]any)
	r.Tool, _ = tool["tool_name"].(string)
	r.Currency, _ = meta["currency"].(string)
	switch price := meta["total_price"].(type) {
	case json.Number:
		r.Price, _ = price.Float64()
	case string:
		r.Price, _ = strconv.ParseFloat(price, 64)
	}
	if math.IsInf(r.Price, 0) || math.IsNaN(r.Price) {
		r.Price = 0
	}
	return r
}
