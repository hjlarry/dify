package usecase

import (
	"context"
	"encoding/json"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func validatePublication(p domain.StoredProvider) error {
	var g struct {
		Nodes []struct {
			ID, Type string
			Data     struct {
				Type   string
				Source string `json:"credential_source"`
			}
		}
	}
	if json.Unmarshal([]byte(p.Workflow.Graph), &g) != nil {
		return domain.ErrInvalid
	}
	for _, n := range g.Nodes {
		if n.Type != "custom-note" && n.Data.Type == "tool" && n.Data.Source == "end_user" {
			return identity.Reject(400, "bad_request", "Node "+n.ID+": EndUser credentials are not supported in workflow tools.")
		}
	}
	if _, ok := workflowTool(p); !ok {
		return identity.Reject(400, "bad_request", "Invalid workflow tool parameters or unsupported variable type.")
	}
	return nil
}

func (s *Service) PublishTool(ctx context.Context, sc domain.Scope, p domain.StoredProvider) (string, error) {
	return s.Store.PublishTool(ctx, sc, p, validatePublication)
}

func (s *Service) PublishedTool(ctx context.Context, sc domain.Scope, id, app string) (Object, error) {
	p, err := s.Store.PublishedTool(ctx, sc.Tenant, id, app)
	if err != nil {
		return nil, err
	}
	tool, ok := workflowTool(p)
	if !ok {
		return nil, domain.ErrInvalid
	}
	return Object{"workflow_tool_id": p.ID, "workflow_app_id": p.Workflow.App, "name": p.Name, "label": p.Label, "icon": toolIcon(p.Icon),
		"description": p.Description, "parameters": json.RawMessage(p.Workflow.Parameters), "output_schema": tool["output_schema"],
		"tool": tool, "synced": p.Workflow.Synced, "privacy_policy": p.Workflow.Privacy}, nil
}
