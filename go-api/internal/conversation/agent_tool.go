package conversation

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) InvokeAgentTool(ctx context.Context, r domain.AgentToolRequest) (domain.AgentObservation, error) {
	var result domain.AgentObservation
	t := r.Tool
	if t.Name == "" || t.ID == "" {
		return result, domain.ErrInvalid
	}
	switch t.Provider {
	case "plugin", "builtin", "workflow", "api", "mcp":
	default:
		return result, domain.ErrInvalid
	}
	if x := r.Caller.Authority; len(x) > 0 && string(x) != "null" {
		return result, domain.ErrToolPermission
	}
	a, err := s.Store.AgentAccess(ctx, r.Caller.AgentCaller)
	if err != nil {
		return result, err
	}
	a.TraceSession = r.Caller.Trace
	ops, err := s.Workflows.AgentTools(ctx, a.Owner.Tenant, a.Soul)
	if err != nil {
		return result, err
	}
	for _, op := range ops {
		if op.Provider != t.Provider || op.ID != t.ID || op.Name != t.Name {
			continue
		}
		if op.Credential != t.Credential {
			return result, provider.ErrCredentials
		}
		rt, err := s.Workflows.CallbackTools(run.Job{Execution: a.Execution, Lease: a.Lease}, a.Caller.Execution, s.Store)
		if err != nil {
			return result, err
		}
		tool, err := s.Workflows.PrepareNativeTool(ctx, a.Owner, rt, op)
		if err != nil {
			return result, err
		}
		// Only the server-resolved values will be used. Refuse substitutions.
		fixed, _ := tool.Config["runtime_parameters"].(object)
		for k, v := range t.Runtime {
			expected, ok := fixed[k]
			b, _ := json.Marshal(expected)
			raw, _ := json.Marshal(v)
			if !ok || string(b) != string(raw) {
				return result, provider.ErrInvalid
			}
		}
		obs, err := rt.InvokeNative(ctx, tool, t.Parameters)
		if err != nil {
			if errors.Is(err, provider.ErrInvalid) {
				return result, err
			}
			return result, domain.ErrToolCall
		}
		return domain.AgentObservation{Messages: obs.Messages, Text: obs.Text, Metadata: object{"provider_type": t.Provider, "provider_id": t.ID, "tool_name": t.Name}}, nil
	}
	return result, provider.ErrMissing
}
