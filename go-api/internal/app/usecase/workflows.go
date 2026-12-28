package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) Publish(ctx context.Context, scope domain.Scope, mark domain.Mark) (domain.Change, error) {
	policy := domain.PublishPolicy{Evaluation: s.Auth.Config.Evaluation}
	if s.Auth.Config.Edition == "CLOUD" {
		subscription, err := s.Auth.SaaS.Subscription(ctx, scope.Tenant, true)
		if err != nil {
			return domain.Change{}, err
		}
		policy.MaxDepth = int(subscription.Limits["workflow_max_tree_depth"])
		if policy.MaxDepth <= 0 {
			return domain.Change{}, errors.New("invalid subscription depth")
		}
		policy.Sandbox = subscription.Plan == "sandbox"
	}
	return s.Apps.Publish(ctx, scope, mark, policy)
}
