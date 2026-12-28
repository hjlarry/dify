package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Service) EditTags(ctx context.Context, kind, target string, removeTag bool) error {
	sub, ok := identity.Console(ctx)
	if !ok {
		return identity.ErrSession
	}
	if domain.TargetName(kind) == "" {
		return domain.ErrInvalid
	}
	if kind == "agent" && s.Auth.Config.RBACEnabled {
		scene, pool := "agent_tag_manage", ""
		if target != "" {
			scene, pool = "agent_edit", "agent"
		}
		allowed, err := s.Auth.Enterprise.CheckAccess(ctx, sub.ID, sub.AccountID, scene, pool, target)
		if err != nil {
			return err
		}
		if !allowed {
			return domain.ErrForbidden
		}
		return nil
	}
	switch sub.Role {
	case "owner", "admin", "editor":
		return nil
	case "dataset_operator":
		if !removeTag && kind != "agent" {
			return nil
		}
	}
	return domain.ErrForbidden
}
