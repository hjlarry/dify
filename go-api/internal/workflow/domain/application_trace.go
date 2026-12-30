package domain

import (
	"context"
	"encoding/json"
	"strings"
)

// ApplicationTrace is the Agent execution_context.tracing wire contract.
// The parent span is the invocation span. Provider credentials stay with
// the application and are never part of the Agent request or checkpoint.
type ApplicationTrace struct {
	Version    int    `json:"version"`
	Run        string `json:"run_id"`
	Invocation string `json:"invocation_id"`
	Trace      string `json:"trace_id"`
	Parent     string `json:"parent_span_id"`
	Session    string `json:"session_id"`
	Content    bool   `json:"capture_content"`
	Sampled    bool   `json:"sampled"`
}

// ApplicationTracer failures must not change the business outcome.
type ApplicationTracer interface {
	BindCallTrace(context.Context, CallParent, *ApplicationTrace)
	PrepareChildTrace(context.Context, CallWork) *ApplicationTrace
	FreezeWorkflow(context.Context, Execution)
	PrepareAgent(ctx context.Context, scope AgentScope, agent, session string, attempt int) *ApplicationTrace
	CompleteMessage(ctx context.Context, owner RunOwner, message, outcome, answer string)
	CompleteWorkflow(context.Context, RunOwner)
	CompletePreview(ctx context.Context, owner RunOwner, execution string)
}

// Use the admitted graph, even when a branch skips every Agent node.
func (e Execution) HasNativeAgent() bool {
	var graph struct {
		Nodes []struct {
			Data struct {
				Type    string `json:"type"`
				Version any    `json:"version"`
				Kind    string `json:"agent_node_kind"`
			} `json:"data"`
		} `json:"nodes"`
	}
	dec := json.NewDecoder(strings.NewReader(e.Definition.Graph))
	dec.UseNumber()
	if dec.Decode(&graph) != nil {
		return false
	}
	for _, n := range graph.Nodes {
		v := n.Data
		if (v.Type == "agent" || v.Type == "agent-v2") && (v.Version == "2" || v.Version == json.Number("2")) && v.Kind == "dify_agent" {
			return true
		}
	}
	return false
}
