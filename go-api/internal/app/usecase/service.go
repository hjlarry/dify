package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
)

type Service struct {
	Auth      *accounts.Console
	Apps      domain.Store
	Remote    domain.Downloader
	Plugins   domain.PluginDependencies
	Templates domain.Templates
}

// Authorize is called after authentication and before any request body is read.
// Scene names are from the enterprise check-access contract, not UI permission keys.
func (s *Service) Authorize(ctx context.Context, app, scene string, admin bool) (domain.Scope, error) {
	user, ok := identity.Console(ctx)
	if !ok {
		return domain.Scope{}, identity.ErrSession
	}
	scope := domain.Scope{Tenant: user.ID, Account: user.AccountID, App: app}
	if scene == "" {
		return scope, nil
	}
	if !s.Auth.Config.RBACEnabled {
		if user.Role != "admin" && user.Role != "owner" && (admin || user.Role != "editor") {
			return scope, domain.ErrForbidden
		}
		return scope, nil
	}
	kind := ""
	if app != "" {
		kind = "app"
	}
	allowed, err := s.Auth.Enterprise.CheckAccess(ctx, scope.Tenant, scope.Account, scene, kind, app)
	if err != nil {
		return scope, err
	}
	if !allowed {
		return scope, domain.ErrForbidden
	}
	return scope, nil
}

func (s *Service) CheckCreation(ctx context.Context, tenant string) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	plan, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return err
	}
	apps := plan.Quotas["apps"]
	if plan.BillingEnabled && apps.Limit > 0 && apps.Size >= float64(apps.Limit) {
		return domain.ErrQuota
	}
	return nil
}

func (s *Service) Create(ctx context.Context, scope domain.Scope, m domain.Metadata) (string, error) {
	if err := m.Validate(true); err != nil {
		return "", err
	}
	if err := s.CheckCreation(ctx, scope.Tenant); err != nil {
		return "", err
	}
	id, err := s.Apps.Create(ctx, scope, m, nil)
	if err != nil {
		return "", err
	}
	return id, s.Auth.Enterprise.SyncCreator(ctx, scope.Tenant, scope.Account, "app", id)
}

func (s *Service) Delete(ctx context.Context, scope domain.Scope) error {
	if s.Auth.Config.Edition == "ENTERPRISE" {
		if _, err := s.Detail(ctx, scope); err != nil {
			return err
		}
		ok, err := s.Auth.Enterprise.AppDeletable(ctx, scope.App)
		if err != nil {
			return domain.ErrDeployment
		}
		if !ok {
			return domain.ErrDeployed
		}
	}
	return s.Apps.Remove(ctx, scope)
}

func preview(keys []string) bool {
	return slices.Contains(keys, "app.acl.preview") || slices.Contains(keys, "app.preview") || slices.Contains(keys, "app.full_access")
}

func (s *Service) Read(ctx context.Context, scope domain.Scope, f domain.Filter) (domain.Page, error) {
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != scope.Tenant || sub.AccountID != scope.Account {
		return domain.Page{}, domain.ErrForbidden
	}
	perms, err := s.Auth.Permissions(ctx, sub, commercial.Resources{App: scope.App})
	if err != nil {
		return domain.Page{}, err
	}
	filter, err := s.Auth.Enterprise.AppWhitelist(ctx, scope.Tenant, scope.Account)
	if err != nil {
		return domain.Page{}, err
	}
	f.Permitted = nil
	f.Unrestricted = filter.Unrestricted && (preview(perms.App.Default) || preview(perms.Workspace.Keys))
	if !filter.Unrestricted {
		f.Permitted = filter.IDs
	} else if !f.Unrestricted {
		for _, grant := range perms.App.Overrides {
			if preview(grant.Keys) {
				f.Permitted = append(f.Permitted, grant.ResourceID)
			}
		}
	}
	page, err := s.Apps.Read(ctx, scope, f)
	if err != nil {
		return page, err
	}
	for _, item := range page.Data {
		id, _ := item["id"].(string)
		item["permission_keys"] = append([]string{}, perms.App.For(id)...)
		// Keep historical tool parameters private if masking could not
		// be performed using a provider's parameter schema.
		if model, _ := item["model_config"].(domain.View); model != nil {
			agent, _ := model["agent_mode"].(map[string]any)
			tools, _ := agent["tools"].([]any)
			for _, v := range tools {
				tool, _ := v.(map[string]any)
				if _, ok := tool["tool_parameters"]; ok {
					tool["tool_parameters"] = map[string]any{}
				}
			}
		}
	}
	return page, nil
}

func (s *Service) Detail(ctx context.Context, scope domain.Scope) (domain.View, error) {
	if err := s.Auth.CheckLicense(ctx); err != nil {
		return nil, err
	}
	page, err := s.Read(ctx, scope, domain.Filter{Page: 1, Limit: 1, Mode: "all"})
	if err != nil {
		return nil, err
	}
	if len(page.Data) == 0 {
		return nil, domain.ErrMissing
	}
	return page.Data[0], nil
}
