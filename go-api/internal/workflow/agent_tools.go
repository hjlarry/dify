package workflow

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func (s *Service) AgentTools(ctx context.Context, tenant string, soul domain.AgentSoul) ([]domain.AgentTool, error) {
	return soul.AgentTools(func(t domain.AgentTool) (domain.AgentOperations, error) {
		result := domain.AgentOperations{ID: t.ID}
		var data string
		switch t.Provider {
		case "builtin", "plugin":
			id, err := provider.ToolID(t.ID)
			if err != nil {
				return result, err
			}
			p, err := s.Providers.Daemon.ToolProvider(ctx, tenant, id)
			if err != nil {
				return result, err
			}
			list, _ := p.Declaration["tools"].([]any)
			for _, raw := range list {
				m, _ := raw.(provider.Object)
				identity, _ := m["identity"].(provider.Object)
				name, _ := identity["name"].(string)
				if name == "" {
					return result, provider.ErrProtocol
				}
				result.Names = append(result.Names, name)
			}
			return result, nil
		case "workflow":
			row, err := s.Providers.Store.WorkflowTool(ctx, tenant, t.ID)
			if err != nil {
				return result, err
			}
			result.Names = []string{row.Name}
			return result, nil
		case "api":
			row, err := s.Providers.Store.APITool(ctx, tenant, t.ID)
			if err != nil {
				return result, err
			}
			data = row.Tools
		case "mcp":
			row, err := s.Providers.Store.MCPTool(ctx, tenant, t.ID)
			if err != nil {
				return result, err
			}
			data, result.ID = row.Tools, row.Server
		default:
			return result, provider.ErrInvalid
		}
		var list []struct {
			Name      string
			Operation string `json:"operation_id"`
		}
		if json.Unmarshal([]byte(data), &list) != nil {
			return result, provider.ErrMissing
		}
		for _, item := range list {
			name := item.Name
			if t.Provider == "api" {
				name = item.Operation
				if name == "" {
					name = "default_tool"
				}
			}
			result.Names = append(result.Names, name)
		}
		return result, nil
	})
}

func (s *Service) PrepareNativeTool(ctx context.Context, o domain.RunOwner, rt nodes.ToolRuntime, t domain.AgentTool) (nodes.NativeTool, error) {
	if rt.Resolve == nil || !o.Principal().Valid() {
		return nodes.NativeTool{}, domain.ErrAgentBinding
	}
	binding, err := rt.Resolve(ctx, nodes.NativeSpec(t))
	if err != nil {
		return nodes.NativeTool{}, err
	}
	return nodes.PrepareNativeTool(ctx, t, binding, func(ctx context.Context, cipher string) (string, error) { return s.decrypt(ctx, o.Tenant, cipher) })
}

func (s *Service) bindAgentResources(rt *nodes.NativeRuntime, e domain.Execution, tools nodes.ToolRuntime) {
	rt.Calls = s
	if rt.File == nil {
		rt.File = func(ctx context.Context, session domain.AgentSession, run string, ref engine.Fields) (engine.File, error) {
			if run == "" || session.Scope.Owner.Principal() != e.Owner.Principal() || tools.ResolveFile == nil {
				return engine.File{}, domain.ErrAgentBinding
			}
			return tools.ResolveFile(ctx, ref)
		}
	}
	if rt.Resources != nil {
		return
	}
	rt.Resources = func(ctx context.Context, in engine.Invocation, session domain.AgentSession, soul domain.AgentSoul) (nodes.NativeResources, error) {
		var res nodes.NativeResources
		if session.Scope.Owner.Principal() != e.Owner.Principal() {
			return res, domain.ErrAgentBinding
		}
		ops, err := s.AgentTools(ctx, e.Owner.Tenant, soul)
		if err != nil {
			return res, err
		}
		res.Mention = nodes.NativeMentions(soul)
		res.Uploads = e.DefaultUploads
		if s.AgentShellEnabled {
			res.Config, res.Warnings = nodes.NativeConfig(soul, session.Agent, session.SnapshotID)
			token := ""
			if session.EncryptedCLI != "" {
				if s.Providers == nil || s.Providers.Vault == nil {
					return res, domain.ErrAgentBinding
				}
				token, err = s.decrypt(ctx, e.Owner.Tenant, session.EncryptedCLI)
				if err != nil || token == "" {
					return res, domain.ErrAgentBinding
				}
			}
			if res.Shell, err = nodes.NativeShell(soul, token); err != nil {
				return res, err
			}
		}
		if len(soul.Knowledge.Spaces) > 0 {
			spaces, err := knowledge.AgentSpaces(soul.Knowledge.Spaces, soul.Knowledge.Sets)
			if err != nil || res.Shell == nil {
				return res, domain.ErrAgentBinding
			}
			res.KnowledgeFS = engine.Fields{"execution_context": "execution_context", "shell": "shell", "spaces": spaces}
		}
		res.Knowledge, err = nodes.NativeKnowledge(soul.Knowledge.Sets, in.Variables)
		if err != nil {
			return res, err
		}
		res.Labels = map[string]string{}
		var plugins, core []engine.Fields
		for _, op := range ops {
			tool, err := s.PrepareNativeTool(ctx, e.Owner, tools, op)
			if err != nil {
				return res, err
			}
			label, _ := tool.Labels["en_US"].(string)
			if label == "" {
				label = op.Name
			}
			res.Labels[op.Name] = label
			if soul.Temporary || session.Scope.Temporary {
				res.Grants = append(res.Grants, tool.Grant(op))
			}
			if tool.Plugin {
				plugins = append(plugins, tool.Config)
			} else {
				core = append(core, tool.Config)
			}
		}
		if len(plugins) > 0 {
			res.Tools = engine.Fields{"execution_context": "execution_context", "tools": plugins}
		}
		if len(core) > 0 {
			res.Core = engine.Fields{"execution_context": "execution_context", "tools": core}
		}
		return res, nil
	}
}

// CallbackTools restores the same file writer and ownership as the worker.
// A standalone debug execution has a node row but no workflow job lease.
func (s *Service) CallbackTools(j domain.Job, execution string, writer adapter.FileWriter) (nodes.ToolRuntime, error) {
	o := j.Owner
	if o.Mode == "agent" {
		return s.MessageTools(j.Execution, writer)
	}
	if !o.Principal().Valid() || uuid.Validate(execution) != nil || uuid.Validate(o.Workflow) != nil {
		return nodes.ToolRuntime{}, domain.ErrNoRun
	}
	files := s.files(j)
	if o.Run == "" {
		if j.Lease != "" || o.Role != "account" || j.Origin != "debugger" {
			return nodes.ToolRuntime{}, domain.ErrNoRun
		}
		files.Writer = &repo.DebugStep{Runs: s.Runs, Started: domain.NodeRecord{ID: execution}}
		j.Owner.Run = execution
	} else if !o.Valid() || uuid.Validate(j.Lease) != nil {
		return nodes.ToolRuntime{}, domain.ErrNoRun
	}
	return s.agentTools(j.Execution, files), nil
}
