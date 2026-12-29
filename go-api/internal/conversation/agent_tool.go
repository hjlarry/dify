package conversation

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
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
	a, owner, err := s.toolAccess(ctx, r.Caller.AgentCaller, r.Caller.Authority)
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
		var rt nodes.ToolRuntime
		j := run.Job{Execution: a.Execution, Lease: a.Lease}
		if owner != nil {
			rt, err = s.Workflows.CallTools(j, *owner)
		} else {
			rt, err = s.Workflows.CallbackTools(j, a.Caller.Execution, s.Store)
		}
		if err != nil {
			return result, err
		}
		tool, err := s.Workflows.PrepareNativeTool(ctx, a.Owner, rt, op)
		if err != nil {
			return result, err
		}
		if a.Child != nil && a.Child.Plan != nil {
			if err := a.Child.Plan.CheckGrant(tool.Grant(op)); err != nil {
				return result, domain.ErrToolPermission
			}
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

func (s *Service) toolAccess(ctx context.Context, c domain.AgentCaller, auth *run.FileAuthority) (domain.AgentAccess, *run.CallFileOwner, error) {
	if auth == nil {
		a, err := s.Store.AgentAccess(ctx, c)
		return a, nil, err
	}
	var empty domain.AgentAccess
	owner, err := s.Workflows.OpenCallFile(ctx, *auth, true)
	p := owner.Parent
	if err != nil || p.Tenant != c.Tenant || p.User != c.User || p.Role != c.Role {
		return empty, nil, domain.ErrToolPermission
	}
	var a domain.AgentAccess
	if owner.Child != "" {
		a, err = s.childAccess(ctx, c, run.ChildIdentity{ID: auth.Call, Token: auth.Token, Run: auth.Native})
	} else {
		a, err = s.Store.AgentAccess(ctx, c)
		if c.App != p.App || c.Agent != p.Agent || c.Snapshot != p.Config.Snapshot || p.WorkflowRun != c.Run || p.Execution != c.Execution ||
			p.Surface == "agent_app" && (p.Conversation != c.Conversation || p.Message != a.Message || p.Task != a.Task) {
			return empty, nil, domain.ErrToolPermission
		}
	}
	if err != nil {
		return empty, nil, domain.ErrToolPermission
	}
	return a, &owner, nil
}
