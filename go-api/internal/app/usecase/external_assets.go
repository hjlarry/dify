package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
)

type ExternalAccess struct {
	domain.Scope
	Role          string
	Visible       identity.Visibility
	Permissions   commercial.Permissions
	CreatorRights bool
}

// External Agents have independent workspace role gates. An Agent ACL alone
// cannot authorize saving a connection, even when the actor is the creator.
func (s *Service) ExternalAccess(ctx context.Context, sc domain.Scope, manage, list bool) (ExternalAccess, error) {
	user, ok := identity.Console(ctx)
	if !ok || user.ID != sc.Tenant || user.AccountID != sc.Account {
		return ExternalAccess{}, identity.ErrSession
	}
	access := ExternalAccess{Scope: sc, Role: user.Role, CreatorRights: s.Auth.Config.RBACEnabled}
	if user.Role != "owner" && user.Role != "admin" && (manage || (user.Role != "editor" && !(list && user.Role == "normal"))) {
		return access, domain.ErrForbidden
	}
	p, err := s.Auth.Permissions(ctx, user, commercial.Resources{})
	if err != nil {
		return access, err
	}
	access.Permissions = p
	access.Visible, err = s.Auth.VisibleAgents(ctx, user, p)
	if err != nil {
		return access, err
	}
	if sc.Agent != "" && !access.Visible.All && !slices.Contains(access.Visible.IDs, sc.Agent) {
		return access, domain.ErrForbidden
	}
	return access, nil
}

func (a ExternalAccess) present(v domain.View) {
	id, _ := v["id"].(string)
	keys := a.Permissions.Agent.For(id)
	if a.CreatorRights && v["created_by"] == a.Account {
		keys = accounts.AgentCreatorPermissions()
	}
	v["permission_keys"] = append([]string{}, keys...)
}

func (s *Service) ExternalCapabilities(ctx context.Context, sc domain.Scope) (domain.View, error) {
	config := s.Auth.Config.ExternalAgents
	modes := []any{"*/*"}
	if sc.Agent != "" {
		if _, err := s.ExternalAccess(ctx, sc, false, false); err != nil {
			return nil, err
		}
		_, connection, err := s.Apps.ExternalDetail(ctx, sc)
		if err != nil {
			return nil, err
		}
		var ok bool
		if modes, ok = connection.Card["defaultInputModes"].([]any); !ok {
			return nil, domain.ErrExternalInput
		}
		for _, mode := range modes {
			if _, ok := mode.(string); !ok {
				return nil, domain.ErrExternalInput
			}
		}
	}
	supported, types := domain.ExternalFileTypes(modes)
	return domain.View{"enabled": config.Enabled, "protocol": "a2a-1.0.1", "transport": "HTTP+JSON",
		"authentication": []string{"none", "bearer"}, "input_file_modes": supported, "input_file_types": types, "limits": config.Limits}, nil
}

func (s *Service) readableExternalReferences(ctx context.Context, a ExternalAccess, targets []string) ([]domain.View, error) {
	refs, err := s.Apps.ExternalReferences(ctx, a.Scope, targets, a.Visible)
	if err != nil {
		return nil, err
	}
	result := []domain.View{}
	for _, ref := range refs {
		if slices.Contains(a.Permissions.App.For(ref["app_id"].(string)), "app.acl.monitor") {
			result = append(result, ref)
		}
	}
	return result, nil
}

func (s *Service) ExternalRoster(ctx context.Context, sc domain.Scope, f domain.ExternalFilter) (domain.ExternalPage, error) {
	a, err := s.ExternalAccess(ctx, sc, false, true)
	if err != nil {
		return domain.ExternalPage{}, err
	}
	f.Unrestricted, f.Permitted = a.Visible.All, a.Visible.IDs
	page, err := s.Apps.ExternalRoster(ctx, sc, f)
	if err != nil {
		return page, err
	}
	targets := make([]string, 0, len(page.Items))
	for _, asset := range page.Items {
		a.present(asset)
		targets = append(targets, asset["id"].(string))
	}
	if len(targets) == 0 || a.Role == "normal" {
		return page, nil
	}
	refs, err := s.readableExternalReferences(ctx, a, targets)
	if err != nil {
		return page, err
	}
	counts := map[string]int{}
	for _, ref := range refs {
		counts[ref["target_id"].(string)]++
	}
	for _, asset := range page.Items {
		asset["reference_count"] = counts[asset["id"].(string)]
	}
	return page, nil
}

func (s *Service) ExternalDetail(ctx context.Context, sc domain.Scope) (domain.View, domain.Connection, error) {
	a, err := s.ExternalAccess(ctx, sc, false, false)
	if err != nil {
		return nil, domain.Connection{}, err
	}
	asset, c, err := s.Apps.ExternalDetail(ctx, sc)
	if err == nil {
		a.present(asset)
		c.Card = domain.DisplayCard(c.Card)
	}
	return asset, c, err
}

func (s *Service) ExternalReferences(ctx context.Context, sc domain.Scope) ([]domain.View, bool, error) {
	a, err := s.ExternalAccess(ctx, sc, false, false)
	if err != nil {
		return nil, false, err
	}
	if _, _, err = s.Apps.ExternalDetail(ctx, sc); err != nil {
		return nil, false, err
	}
	refs, err := s.readableExternalReferences(ctx, a, []string{sc.Agent})
	if err != nil {
		return nil, false, err
	}
	for _, ref := range refs {
		delete(ref, "target_id")
	}
	active, err := s.Apps.ExternalInFlight(ctx, sc)
	return refs, active, err
}
