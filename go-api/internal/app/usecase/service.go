package usecase

import (
	"context"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	providers "github.com/langgenius/dify/go-api/internal/provider/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type Service struct {
	ExternalCallGrant func(context.Context, string) (string, error)
	ExternalDebug     func(context.Context, run.Principal, string, run.NodeRecord, []run.DraftValue) error
	ExternalFiles     uploads.Files
	ExternalGateway   domain.ExternalGateway
	ExternalExporter  TraceExporter
	Creators          domain.CreatorsPlatform
	Auth              *accounts.Console
	Apps              domain.Store
	Remote            domain.Downloader
	Plugins           domain.PluginDependencies
	Personal          *providers.Service
	Resources         WorkflowResources
	AgentTools        AgentDeclarations
	WorkflowTools     WorkflowPublisher
	Classic           ClassicCatalog
	Vault             provider.Vault
	TraceVerifier     TraceVerifier
	ExportStorage     blob.Store
	Archives          archive.Files
	PackageStorage    blob.Store
	PackageUploads    files.UploadLimits
	PackageLimits     dsl.AgentLimits
	AgentHomes        run.AgentHomes
	Templates         domain.Templates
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
	return s.checkCreation(ctx, tenant, 1)
}

func (s *Service) checkCreation(ctx context.Context, tenant string, count int) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	plan, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return err
	}
	apps := plan.Quotas["apps"]
	if plan.BillingEnabled && apps.Limit > 0 && apps.Size+float64(count) > float64(apps.Limit) {
		return domain.ErrQuota
	}
	return nil
}

func (s *Service) Create(ctx context.Context, scope domain.Scope, m domain.Metadata, initial *domain.Draft) (string, error) {
	if err := m.Validate(true); err != nil {
		return "", err
	}
	if err := s.CheckCreation(ctx, scope.Tenant); err != nil {
		return "", err
	}
	m.HoldAccess = s.Auth.Config.Edition == "ENTERPRISE"
	id, err := s.Apps.Create(ctx, scope, m, initial)
	if err != nil {
		return "", err
	}
	scope.App = id
	if m.HoldAccess {
		if err = s.initializeWebAccess(ctx, scope, m.Mode, "", true, true); err != nil {
			return id, err
		}
	}
	if s.Auth.Config.RBACEnabled {
		s.bindAppCreator(ctx, scope, id)
		target := commercial.AccessTarget{Tenant: scope.Tenant, Actor: scope.Account, Kind: "app", Resource: id}
		automatic := s.Auth.Config.RBACAppAutoInclude
		if _, err = s.Auth.UpdateWhitelist(ctx, target, automatic); err != nil {
			return id, err
		}

	}
	if s.Auth.Config.BillingEnabled {
		if err = s.Auth.Sessions.InvalidateBilling(ctx, scope.Tenant); err != nil {
			return id, err
		}
	}
	return id, nil
}

func (s *Service) Delete(ctx context.Context, scope domain.Scope) error {
	if s.Auth.Config.Edition == "ENTERPRISE" {
		if scope.Agent == "" {
			if _, err := s.Detail(ctx, scope); err != nil {
				return err
			}
		} else if app, err := s.Apps.AgentApplication(ctx, scope.Tenant, scope.Agent); err != nil {
			return err
		} else if app != scope.App {
			return domain.ErrAgentMissing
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

func (s *Service) Read(ctx context.Context, scope domain.Scope, f domain.Filter) (domain.Page, error) {
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != scope.Tenant || sub.AccountID != scope.Account {
		return domain.Page{}, domain.ErrForbidden
	}
	perms, err := s.Auth.Permissions(ctx, sub, commercial.Resources{App: scope.App})
	if err != nil {
		return domain.Page{}, err
	}
	visible, err := s.Auth.VisibleApps(ctx, sub, perms)
	if err != nil {
		return domain.Page{}, err
	}
	f.Permitted, f.Unrestricted = visible.IDs, visible.All
	page, err := s.Apps.Read(ctx, scope, f)
	if err != nil {
		return page, err
	}
	for _, item := range page.Data {
		id, _ := item["id"].(string)
		item["permission_keys"] = append([]string{}, perms.App.For(id)...)
		s.maskClassicTools(ctx, scope, item)
	}
	return page, nil
}

func (s *Service) Detail(ctx context.Context, scope domain.Scope) (domain.View, error) {
	if err := s.Auth.CheckLicense(ctx); err != nil {
		return nil, err
	}
	// A roster Agent's site toggles return the backing app. Regular app
	// discovery deliberately excludes that mode.
	mode := "all"
	if scope.Agent != "" {
		mode = "agent"
	}
	page, err := s.Read(ctx, scope, domain.Filter{Page: 1, Limit: 1, Mode: mode})
	if err != nil {
		return nil, err
	}
	if len(page.Data) == 0 {
		return nil, domain.ErrMissing
	}
	return page.Data[0], nil
}

// The app has already committed. As in 1.21.1 a creator sync failure
// should not ask the client to repeat a successful creation or DSL import.
func (s *Service) bindAppCreator(ctx context.Context, scope domain.Scope, id string) {
	if err := s.Auth.Enterprise.SyncCreator(ctx, scope.Tenant, scope.Account, "app", id); err != nil {
		slog.WarnContext(ctx, "app creator access synchronization failed", "app_id", id)
	}
}

func maskLegacyTools(item domain.View) {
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

// New Enterprise apps commit offline. A failed call, lost response, or canceled
// request therefore cannot leave a site or API live with an unknown policy.
func (s *Service) initializeWebAccess(ctx context.Context, scope domain.Scope, mode, source string, api, site bool) error {
	access := "private"
	if source != "" {
		inherited, err := s.Auth.Enterprise.WebAppAccessMode(ctx, source)
		if err == nil && (commercial.WebAccess{Mode: inherited}).Known() && (inherited != "public" || s.Auth.Config.PublicAccess) {
			access = inherited
		}
	}
	if err := s.Auth.Enterprise.InitializeWebAppAccess(ctx, scope.App, access); err != nil {
		return commercial.ErrWebAppAccess
	}
	if !api && !site {
		return nil
	}
	_, err := s.Apps.WriteSettings(ctx, scope, domain.SettingsChange{Mode: mode, InitializingAccess: true, APIEnabled: &api, SiteEnabled: &site})
	return err
}
