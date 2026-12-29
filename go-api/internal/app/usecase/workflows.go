package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) Publish(ctx context.Context, scope domain.Scope, mark domain.Mark) (domain.Change, error) {
	var policy domain.PublishPolicy
	if s.Auth.Config.Edition == "ENTERPRISE" {
		snapshot, err := s.Apps.ReleaseSnapshot(ctx, scope)
		if err != nil {
			return domain.Change{}, err
		}
		issues, err := s.resourceIssues(ctx, scope, snapshot.Draft)
		if err != nil {
			return domain.Change{}, err
		}
		if len(issues) > 0 {
			return domain.Change{}, domain.Invalid(issues[0].Message)
		}
		policy.CheckedDraft = &snapshot.Version
	}
	if s.Auth.Config.Edition == "CLOUD" {
		subscription, err := s.Auth.SaaS.Subscription(ctx, scope.Tenant, true)
		if err != nil {
			return domain.Change{}, err
		}
		policy.Sandbox = subscription.Plan == "sandbox"
		policy.MaxDepth = int(subscription.Limits["workflow_max_tree_depth"])
		if policy.MaxDepth <= 0 {
			return domain.Change{}, errors.New("invalid subscription depth")
		}
	}
	checks, err := s.workflowToolChecks(ctx, scope)
	if err != nil {
		return domain.Change{}, err
	}
	policy.AgentTools = checks
	return s.Apps.Publish(ctx, scope, mark, policy)
}
