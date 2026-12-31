package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Daemon interface {
	AuthorizationURL(context.Context, domain.Dispatch, string, domain.Credentials) (string, error)
	ExchangeOAuth(context.Context, domain.Dispatch, string, domain.Credentials, string) (domain.OAuthGrant, error)
	Subscribe(ctx context.Context, d domain.Dispatch, endpoint string, params domain.Object) (domain.TriggerRegistration, error)
	RefreshTrigger(ctx context.Context, d domain.Dispatch, sub domain.TriggerRegistration) (domain.TriggerRegistration, error)
	Unsubscribe(ctx context.Context, d domain.Dispatch, sub domain.TriggerRegistration) error
	ValidateTrigger(context.Context, domain.Dispatch) error
	DynamicOptions(ctx context.Context, d domain.Dispatch, action, parameter string) ([]domain.Object, error)
	Moderate(context.Context, domain.Model, string) (bool, error)
	StreamSpeech(context.Context, domain.Model, string, string, func([]byte, string) error) error
	Embed(context.Context, domain.Model, []string, string) (domain.Object, error)
	EmbedFiles(context.Context, domain.Model, []domain.Object, string) (domain.Object, error)
	Rerank(context.Context, domain.Model, string, []string, *float64, *int) (domain.Object, error)
	domain.Catalog
	domain.Validator
	domain.Invoker
	domain.Manager
	domain.ToolCatalog
	ToolParameters(context.Context, domain.ToolRequest) ([]domain.Object, error)
	AgentProviders(context.Context, string) ([]domain.AgentProvider, error)
	AgentProvider(context.Context, string, domain.ID) (domain.AgentProvider, error)
	TriggerProviders(context.Context, string) ([]domain.TriggerProvider, error)
	TriggerProvider(context.Context, string, domain.ID) (domain.TriggerProvider, error)
}

type Service struct {
	GuestOAuthRoute func(ctx context.Context, state, provider string) (string, error)

	MCPOAuth       domain.MCPOAuth
	CheckMCP       func(context.Context, string, domain.MCPTool) error
	DiscoverMCP    func(context.Context, string, domain.MCPTool) ([]domain.Object, error)
	PreviewAPI     func(context.Context, string, string, domain.Credentials, domain.Object) (string, error)
	FetchAPISchema func(context.Context, string) (string, error)
	Auth           *accounts.Console
	Store          domain.Store
	Vault          domain.Vault
	Daemon         Daemon
	Packages       PackageSource
	Hosting        Hosting
}

func (s *Service) Authorize(ctx context.Context, scene string) (domain.Scope, error) {
	return s.authorize(ctx, scene, false)
}

func (s *Service) AuthorizeTriggerEditor(ctx context.Context, scene string) (domain.Scope, error) {
	return s.authorize(ctx, scene, true)
}

func (s *Service) authorize(ctx context.Context, scene string, editor bool) (domain.Scope, error) {
	actor, ok := identity.Console(ctx)
	if !ok {
		return domain.Scope{}, identity.ErrSession
	}
	scope := domain.Scope{Tenant: actor.ID, Account: actor.AccountID}
	if scene == "" {
		return scope, nil
	}
	if !s.Auth.Config.RBACEnabled {
		if actor.Role != "owner" && actor.Role != "admin" && (!editor || actor.Role != "editor") {
			return scope, domain.ErrForbidden
		}
		return scope, nil
	}
	allowed, err := s.Auth.Enterprise.CheckAccess(ctx, scope.Tenant, scope.Account, scene, "", "")
	if err != nil {
		return scope, err
	}
	if !allowed {
		return scope, domain.ErrForbidden
	}
	return scope, nil
}

type Workspace struct {
	Providers  []domain.Provider
	Config     domain.Configuration
	Scope      domain.Scope
	ConsoleURL string
	prices     map[string]int64
}

func (s *Service) Workspace(ctx context.Context, scope domain.Scope) (Workspace, error) {
	return s.workspace(ctx, scope, domain.Target{})
}

func (s *Service) workspace(ctx context.Context, scope domain.Scope, target domain.Target) (Workspace, error) {
	providers, err := s.Daemon.Providers(ctx, scope.Tenant)
	if err != nil {
		return Workspace{}, err
	}
	state, err := s.Store.Read(ctx, scope)
	if err != nil {
		return Workspace{}, err
	}
	w := Workspace{Providers: providers, Config: state, Scope: scope, ConsoleURL: strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/")}
	if err := s.bindHosting(ctx, &w, target); err != nil {
		return Workspace{}, err
	}
	return w, nil
}

func (w Workspace) Provider(t domain.Target) (domain.Provider, error) {
	if !t.Valid() {
		return domain.Provider{}, domain.ErrInvalid
	}
	p, err := domain.Find(w.Providers, t.Provider)
	if err != nil || !p.Supports(t.Type) {
		return domain.Provider{}, domain.ErrMissing
	}
	return p, nil
}

func (w Workspace) dispatch(p domain.Provider, t domain.Target, credentials domain.Credentials) domain.Model {
	return domain.Model{Dispatch: domain.Dispatch{Tenant: w.Scope.Tenant, User: w.Scope.Account, ID: p.ID, Identifier: p.Identifier, Credentials: credentials}, Type: t.Type, Name: t.Model}
}

func (w Workspace) Selected(t domain.Target, id string) (domain.Credential, error) {
	if id != "" {
		if uuid.Validate(id) != nil {
			return domain.Credential{}, domain.ErrInvalid
		}
		key, ok := w.Config.Credential(t, id)
		if !ok {
			return key, domain.ErrCredentialMissing
		}
		return key, nil
	}
	key, _ := w.Config.Active(t)
	return key, nil
}

func (s *Service) Masked(ctx context.Context, w Workspace, t domain.Target, id string) (domain.Credentials, error) {
	p, err := w.Provider(t)
	if err != nil {
		return nil, err
	}
	key, err := w.Selected(t, id)
	if err != nil || key.Encrypted == "" {
		return nil, err
	}
	fields, err := p.Fields(t.Model != "")
	if err != nil {
		return nil, err
	}
	secrets := domain.Secrets(fields)
	plain, err := s.Vault.Decrypt(ctx, w.Scope.Tenant, key.Encrypted, secrets)
	if err != nil {
		return nil, err
	}
	public, err := domain.Form(plain, fields, false)
	if err != nil {
		return nil, err
	}
	return public.Masked(secrets), nil
}

// Validate at the daemon using the exact installation that supplied the form.
// Save only after validation. Updates carry the previous encrypted value so
// another editor's write cannot be lost while the plugin runs.
func (s *Service) Credential(ctx context.Context, w Workspace, e domain.Edit, form domain.Credentials, validateOnly bool) (string, error) {
	p, err := w.Provider(e.Target)
	if err != nil {
		return "", err
	}
	if e.Action != domain.Create && e.Action != domain.Update && !validateOnly {
		return s.Store.Edit(ctx, w.Scope, e)
	}
	fields, err := p.Fields(e.Target.Model != "")
	if err != nil {
		return "", err
	}
	values, err := domain.ProviderForm(form, fields, e.Target.Type)
	if err != nil {
		return "", err
	}
	secrets := domain.Secrets(fields)
	var old domain.Credentials
	if e.ID != "" {
		saved, err := w.Selected(e.Target, e.ID)
		if err != nil {
			return "", err
		}
		e.Previous = saved.Encrypted
		for _, key := range secrets {
			if values[key] == domain.Hidden {
				old, err = s.Vault.Decrypt(ctx, w.Scope.Tenant, saved.Encrypted, secrets)
				if err != nil {
					return "", err
				}
				break
			}
		}
	}
	values, err = values.Restore(old, secrets)
	if err != nil {
		return "", err
	}
	checked, err := s.Daemon.Validate(ctx, w.dispatch(p, e.Target, values))
	if err != nil {
		var pe *domain.PluginError
		if errors.As(err, &pe) && (pe.Kind == "CredentialsValidateFailedError" || pe.Kind == "InvokeAuthorizationError") {
			return "", domain.ErrValidation
		}
		return "", err
	}
	if validateOnly {
		return "", nil
	}
	e.Encrypted, err = s.Vault.Encrypt(ctx, w.Scope.Tenant, checked, secrets)
	if err != nil {
		return "", err
	}
	return s.Store.Edit(ctx, w.Scope, e)
}

func (s *Service) resolve(ctx context.Context, w Workspace, t domain.Target, stage policyStage) (domain.Model, error) {
	p, err := w.Provider(t)
	if err != nil {
		return domain.Model{}, err
	}
	selected, err := w.pick(t)
	if err != nil {
		return domain.Model{}, err
	}
	resolved := func(plain domain.Credentials) domain.Model {
		m := w.dispatch(p, t, plain)
		m.Cost = selected.cost
		return m
	}
	if selected.plain != nil {
		return resolved(selected.plain), nil
	}
	if err = s.checkCredential(ctx, selected.credential.ID, p.ID.String(), commercial.ModelCredential, stage); err != nil {
		return domain.Model{}, err
	}
	fields, err := p.Fields(selected.modelKey)
	if err != nil {
		return domain.Model{}, err
	}
	plain, err := s.Vault.Decrypt(ctx, w.Scope.Tenant, selected.credential.Encrypted, domain.Secrets(fields))
	if err != nil {
		return domain.Model{}, err
	}
	return resolved(plain), nil
}

// Resolve runs on the host side of the workflow boundary. Clients choose a
// provider/model; the host resolves the tenant, enabled state and actual key.
func (s *Service) Resolve(ctx context.Context, scope domain.Scope, t domain.Target) (domain.Model, error) {
	w, err := s.workspace(ctx, scope, t)
	if err != nil {
		return domain.Model{}, err
	}
	if t.Model == "" {
		var ok bool
		t, ok = w.Default(t.Type)
		if !ok {
			return domain.Model{}, domain.ErrMissing
		}
	}
	return s.resolve(ctx, w, t, runtimePolicy)
}

func (w Workspace) checkDefault(t domain.Target) error {
	p, err := w.Provider(t)
	if err != nil {
		return err
	}
	if !w.hasModel(p, t) {
		return domain.ErrMissing
	}
	if _, err := w.pick(t); err != nil {
		return domain.ErrInvalid
	}
	return nil
}

func (s *Service) SetDefault(ctx context.Context, w Workspace, t domain.Target) error {
	if err := w.checkDefault(t); err != nil {
		return err
	}
	return s.Store.SetDefault(ctx, w.Scope, t)
}

func (s *Service) SetDefaults(ctx context.Context, w Workspace, targets []domain.Target) error {
	for _, t := range targets {
		if err := w.checkDefault(t); err != nil {
			return err
		}
	}
	return s.Store.ReplaceDefaults(ctx, w.Scope, targets)
}

// Moderate uses the tenant's OpenAI installation and custom credentials.
// Platform-hosted keys and the generation model's credentials are ineligible.
func (s *Service) Moderate(ctx context.Context, tenant, user, app, text string) (bool, error) {
	scope := domain.Scope{Tenant: tenant}
	providers, err := s.Daemon.Providers(ctx, tenant)
	if err != nil {
		return false, err
	}
	config, err := s.Store.Read(ctx, scope)
	if err != nil {
		return false, err
	}
	config.System = nil
	id, _ := domain.ParseID("openai")
	target := domain.Target{Provider: id, Type: "moderation", Model: "omni-moderation-latest"}
	model, err := s.resolve(ctx, Workspace{Providers: providers, Config: config, Scope: scope}, target, runtimePolicy)
	if err != nil {
		return false, err
	}
	model.User, model.App, model.CreatedBy = user, app, "moderation"
	return s.Daemon.Moderate(ctx, model, text)
}
