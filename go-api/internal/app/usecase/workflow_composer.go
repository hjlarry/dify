package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) SaveWorkflowComposer(ctx context.Context, sc domain.Scope, node string, in map[string]any) (domain.View, error) {
	c, err := domain.ParseAgentComposer(in, true)
	if err != nil {
		return nil, err
	}
	if err = s.Apps.RequireComposerWorkflow(ctx, sc); err != nil {
		return nil, err
	}
	if c.Input["variant"] != "workflow" {
		return nil, domain.ComposerParameterError("Workflow composer endpoint only accepts workflow variant")
	}
	strategy := c.Input["save_strategy"]
	publishing := strategy == "save_as_new_version" || strategy == "save_as_new_agent" || strategy == "save_to_roster"
	if publishing {
		if err = c.ValidatePublish(); err != nil {
			return nil, err
		}
	}
	if c.Soul != nil {
		if err = s.Apps.CheckComposerApps(ctx, sc.Tenant, c.ToolApps); err != nil {
			return nil, err
		}
		if err = s.authorizeComposer(ctx, sc, c); err != nil {
			return nil, err
		}
		if publishing {
			if err = s.validateDatasets(ctx, sc, c); err != nil {
				return nil, err
			}
		}
	}
	visible := domain.Filter{Unrestricted: true}
	if s.Auth.Config.RBACEnabled {
		if _, err = s.AgentVisibility(ctx, sc, &visible); err != nil {
			return nil, err
		}
	}
	switch strategy {
	case "node_job_only", "add_call_agent":
		return s.Apps.SaveNodeJob(ctx, sc, node, c, visible)
	case "save_to_current_version", "save_as_new_version":
		if c.Soul != nil {
			if err = s.checkAgentTools(ctx, sc, c).RequireValid(); err != nil {
				return nil, err
			}
		}
		return s.Apps.SaveNodeVersion(ctx, sc, node, c, visible)
	case "save_as_new_agent", "save_to_roster":
		return s.saveNodeRoster(ctx, sc, node, c, visible)
	}
	return nil, domain.ErrInvalid
}

func (s *Service) saveNodeRoster(ctx context.Context, sc domain.Scope, node string, c domain.AgentComposer, visible domain.Filter) (domain.View, error) {
	source, err := s.Apps.PrepareNodeRoster(ctx, sc, node, c, visible)
	if err != nil {
		return nil, err
	}
	resolved, err := domain.StoredComposer(source.Config)
	if err != nil {
		return nil, err
	}
	if err = s.Apps.CheckComposerApps(ctx, sc.Tenant, resolved.ToolApps); err != nil {
		return nil, err
	}
	if err = s.checkAgentTools(ctx, sc, resolved).RequireValid(); err != nil {
		return nil, err
	}
	if err = s.authorizeComposer(ctx, sc, resolved); err != nil {
		return nil, err
	}
	if _, err = c.RosterMetadata(source.Identity); err != nil {
		return nil, err
	}
	if err = s.CheckCreation(ctx, sc.Tenant); err != nil {
		return nil, err
	}
	out, created, err := s.Apps.SaveNodeRoster(ctx, sc, node, c, visible, source)
	if err != nil {
		return nil, err
	}
	return out, s.agentCreated(ctx, created)
}

func (s *Service) WorkflowCallAccess(ctx context.Context, sc domain.Scope, checks domain.CallChecklist) (domain.Filter, func(string) bool) {
	var visible domain.Filter
	if len(checks) > 0 {
		_, _ = s.AgentVisibility(ctx, sc, &visible)
	}
	known := map[string]bool{}
	edit := func(id string) bool {
		if v, ok := known[id]; ok {
			return v
		}
		sc.Agent = id
		known[id] = visible.SeesAgent(id) && s.AgentAccess(ctx, sc, "agent_edit", true) == nil
		return known[id]
	}
	return visible, edit
}
