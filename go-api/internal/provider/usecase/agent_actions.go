package usecase

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// AgentDeclarations reads operations in provider order. Runtime expansion
// needs just the names. Editor checks also hydrate workspace audio options.
func (s *Service) AgentDeclarations(ctx context.Context, sc domain.Scope, kind, id string) (domain.AgentCatalog, error) {
	catalog := domain.AgentCatalog{ID: id}
	var tools []Object
	switch kind {
	case "builtin", "plugin":
		p, local := domain.BundledProvider(id)
		if !local || kind != "builtin" {
			key, err := domain.ToolID(id)
			if err != nil {
				return catalog, domain.ErrMissing
			}
			p, err = s.Daemon.ToolProvider(ctx, sc.Tenant, key)
			if err != nil {
				return catalog, err
			}
		}
		list, _ := p.Declaration["tools"].([]any)
		for _, raw := range list {
			m, _ := raw.(Object)
			identity, _ := m["identity"].(Object)
			tools = append(tools, Object{"name": identity["name"], "parameters": m["parameters"]})
		}
		if local && kind == "builtin" && id == "audio" && sc.Account != "" {
			if err := s.AudioParameters(ctx, sc, tools); err != nil {
				return catalog, err
			}
		}
	case "workflow":
		if uuid.Validate(id) != nil {
			return catalog, domain.ErrMissing
		}
		row, err := s.Store.WorkflowTool(ctx, sc.Tenant, id)
		if err != nil {
			return catalog, err
		}
		tool, ok := workflowTool(domain.StoredProvider{Name: row.Name, Description: row.Description, Workflow: row})
		if !ok {
			return catalog, domain.ErrProtocol
		}
		tools = []Object{tool}
	case "api":
		if uuid.Validate(id) != nil {
			return catalog, domain.ErrMissing
		}
		row, err := s.Store.APITool(ctx, sc.Tenant, id)
		if err != nil {
			return catalog, err
		}
		v := Object{}
		if err = s.apiTools(ctx, sc.Tenant, domain.StoredProvider{API: row}, v, false); err != nil {
			return catalog, err
		}
		tools, _ = v["tools"].([]Object)
	case "mcp":
		row, err := s.Store.MCPTool(ctx, sc.Tenant, id)
		if err != nil {
			return catalog, err
		}
		if !json.Valid([]byte(row.Tools)) {
			return catalog, domain.ErrProtocol
		}
		catalog.ID = row.Server
		tools = mcpTools(domain.StoredProvider{MCP: row})
	default:
		return catalog, domain.ErrMissing
	}
	for _, t := range tools {
		name, _ := t["name"].(string)
		if name == "" {
			return catalog, domain.ErrProtocol
		}
		action := domain.AgentAction{Name: name}
		if sc.Account != "" {
			raw, err := json.Marshal(t["parameters"])
			if err != nil || json.Unmarshal(raw, &action.Parameters) != nil {
				return catalog, domain.ErrProtocol
			}
		}
		catalog.Actions = append(catalog.Actions, action)
	}
	return catalog, nil
}
