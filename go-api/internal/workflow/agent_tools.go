package workflow

import (
	"context"
	"encoding/json"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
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
