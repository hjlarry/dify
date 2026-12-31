package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Check both KnowledgeFS authoring permissions before opening the editor
// transaction. The repository verifies local membership again at write time.
func (s *Service) authorizeComposer(ctx context.Context, sc domain.Scope, c domain.AgentComposer) error {
	if !s.Auth.Config.RBACEnabled {
		return nil
	}
	for _, id := range c.Spaces {
		for _, query := range []bool{false, true} {
			ok, err := s.Auth.Enterprise.KnowledgeSpaceAccess(ctx, sc.Tenant, sc.Account, id, query)
			if err != nil {
				return err
			}
			if !ok {
				return domain.ErrUnavailableSpace
			}
		}
	}
	return nil
}

func (s *Service) SaveBuild(ctx context.Context, sc domain.Scope, input map[string]any) (domain.AgentDraft, error) {
	c, err := domain.ParseAgentComposer(input, true)
	if err != nil {
		return domain.AgentDraft{}, err
	}
	if c.Soul == nil {
		return domain.AgentDraft{}, domain.ComposerParameterError("agent_soul is required")
	}
	if err = s.authorizeComposer(ctx, sc, c); err != nil {
		return domain.AgentDraft{}, err
	}
	return s.Apps.SaveBuild(ctx, sc, c)
}

func (s *Service) SaveComposer(ctx context.Context, sc domain.Scope, input map[string]any) (domain.View, error) {
	c, err := domain.ParseAgentComposer(input, true)
	if err != nil {
		return nil, err
	}
	if err = c.ValidateAppSave(); err != nil {
		return nil, err
	}
	if c.Input["save_strategy"] != "add_call_agent" {
		if err = s.authorizeComposer(ctx, sc, c); err != nil {
			return nil, err
		}
	}
	visible := domain.Filter{Unrestricted: true}
	if s.Auth.Config.RBACEnabled {
		if _, err = s.AgentVisibility(ctx, sc, &visible); err != nil {
			return nil, err
		}
	}
	return s.Apps.SaveComposer(ctx, sc, c, visible)
}

func (s *Service) requireAgentHistory(ctx context.Context, tenant string) error {
	if s.Auth.Config.Edition != "CLOUD" {
		return nil
	}
	if s.Auth.SaaS == nil {
		return identity.Reject(503, "service_unavailable", "Billing entitlement is temporarily unavailable.")
	}
	plans, err := s.Auth.SaaS.Plans(ctx, []string{tenant})
	if err != nil {
		return err
	}
	if plans[tenant] != "professional" && plans[tenant] != "team" {
		return identity.Reject(403, "forbidden", "This feature requires a paid plan.")
	}
	return nil
}

func (s *Service) RestoreAgentVersion(ctx context.Context, sc domain.Scope, id string) (domain.View, error) {
	if err := s.requireAgentHistory(ctx, sc.Tenant); err != nil {
		return nil, err
	}
	return s.Apps.RestoreAgentVersion(ctx, sc, id)
}

// PublishAgent does network-backed validation before reacquiring the draft
// lock. A changed source cannot consume validation performed on an older edit.
func (s *Service) PublishAgent(ctx context.Context, sc domain.Scope, note *string) (domain.View, error) {
	source, err := s.Apps.PrepareAgentRelease(ctx, sc)
	if err != nil {
		return nil, err
	}
	c, err := domain.StoredComposer(source.Config)
	if err != nil {
		return nil, err
	}
	if err = c.ValidatePublish(); err != nil {
		return nil, err
	}
	if c.Soul["model"] == nil {
		return nil, identity.Reject(400, "agent_model_not_configured", "Agent App requires the Agent Soul model to be configured.")
	}
	if err = s.validateDatasets(ctx, sc, c); err != nil {
		return nil, err
	}
	if err = s.Apps.CheckComposerApps(ctx, sc.Tenant, c.ToolApps); err != nil {
		return nil, err
	}
	if err = s.checkAgentTools(ctx, sc, c).RequireValid(); err != nil {
		return nil, err
	}
	if err = s.authorizeComposer(ctx, sc, c); err != nil {
		return nil, err
	}
	return s.Apps.PublishAgent(ctx, sc, source, note)
}

func (s *Service) PrepareAgentDebug(ctx context.Context, sc domain.Scope, build bool, conversation string) (domain.AgentDebug, error) {
	if sc.Agent != "" {
		if err := s.AgentAccess(ctx, sc, "agent_test_and_run", true); err != nil {
			return domain.AgentDebug{}, err
		}
	}
	if !build && s.Auth.Config.Edition != "CLOUD" && s.Auth.Config.Edition != "ENTERPRISE" {
		return domain.AgentDebug{}, domain.ErrPreviewUnavailable
	}
	return s.Apps.PrepareAgentDebug(ctx, sc, build, conversation)
}
