package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Access follows the historical invocation and its source. A current
// binding cannot confer access to another account's tests or delegated calls.
func (s *Service) ExternalObservation(ctx context.Context, sc domain.Scope, id string) (domain.ExternalOwnerRef, error) {
	o, err := s.Apps.ExternalTraceOwner(ctx, sc.Tenant, id)
	if err != nil {
		return o, err
	}
	if sc.App != "" && o.App != sc.App {
		return o, domain.ErrAgentMissing
	}
	if o.Origin == "agent_call" || o.Origin != "production" && o.Actor != sc.Account {
		return o, domain.ErrForbidden
	}
	if o.App == "" {
		sc.Agent = o.Agent
	}
	access, err := s.ExternalAccess(ctx, sc, false, false)
	if err != nil {
		return o, err
	}
	if o.App != "" {
		user, _ := identity.Console(ctx)
		visible, err := s.Auth.VisibleApps(ctx, user, access.Permissions)
		if err != nil {
			return o, err
		}
		required := "app.acl.test_and_run"
		if o.Origin == "production" {
			required = "app.acl.log_and_annotation"
		}
		if (!visible.All && !slices.Contains(visible.IDs, o.App)) || !slices.Contains(access.Permissions.App.For(o.App), required) {
			return o, domain.ErrForbidden
		}
	}
	return o, nil
}
