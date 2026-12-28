package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) oauthSource(ctx context.Context, tenant string, id provider.ID) (provider.Datasource, error) {
	if s.SourcePlugins == nil || s.Vault == nil {
		return provider.Datasource{}, domain.ErrSourceUnavailable
	}
	p, err := s.SourcePlugins.Datasource(ctx, tenant, id)
	if err != nil {
		return p, domain.ErrSourceOAuth
	}
	if _, err = p.Fields("oauth2"); err != nil {
		return p, domain.ErrSourceClient
	}
	return p, nil
}

func (s *Service) sourceClient(ctx context.Context, tenant string, p provider.Datasource) (provider.Credentials, error) {
	settings, err := s.Store.SourceClient(ctx, tenant, sourceProvider(p.ID))
	if err != nil {
		return nil, err
	}
	var client provider.Credentials
	if settings.Enabled && settings.Sealed != "" {
		fields, e := p.Fields("client")
		if e != nil {
			return nil, domain.ErrSourceClient
		}
		client, err = s.Vault.Decrypt(ctx, tenant, settings.Sealed, provider.Secrets(fields))
	} else if settings.System != "" {
		manifest, e := s.SourcePlugins.Manifest(ctx, tenant, p.Identifier)
		if e != nil || manifest["verified"] != true {
			return nil, domain.ErrSourceClient
		}
		client, err = provider.ParseCredentials(settings.System)
	}
	if err != nil || len(client) == 0 {
		return nil, domain.ErrSourceClient
	}
	return client, nil
}

func (s *Service) oauthTarget(ctx context.Context, a domain.Scope, id provider.ID, credential string) (*domain.SourceCredential, error) {
	if credential == "" {
		return nil, nil
	}
	current, err := s.Store.SourceCredential(ctx, a, sourceProvider(id), credential, false)
	if err != nil {
		return nil, err
	}
	if current.AuthType != "oauth2" {
		return nil, domain.ErrSourceCredential
	}
	return &current, nil
}

func (s *Service) AuthorizeSource(ctx context.Context, a domain.Scope, path, credential, visibility string) (string, string, error) {
	id, err := provider.ParseID(path)
	if err != nil {
		return "", "", domain.Invalid("Invalid plugin id")
	}
	if _, err = s.oauthTarget(ctx, a, id, credential); err != nil {
		return "", "", err
	}
	p, err := s.oauthSource(ctx, a.Tenant, id)
	if err != nil {
		return "", "", err
	}
	client, err := s.sourceClient(ctx, a.Tenant, p)
	if err != nil {
		return "", "", err
	}
	req := provider.Dispatch{Tenant: a.Tenant, User: a.Account, ID: id, Identifier: p.Identifier}
	url, err := s.SourcePlugins.AuthorizationURL(ctx, req, s.sourceRedirect(path), client)
	if err != nil {
		return "", "", domain.ErrSourceOAuth
	}
	if visibility != "all_team_members" {
		visibility = "only_me"
	}
	nonce, err := s.Store.SaveSourceAuthorization(ctx, domain.SourceAuthorization{Tenant: a.Tenant, Actor: a.Account, Plugin: id.Plugin, Provider: id.Name, Credential: credential, Visibility: visibility, Identifier: p.Identifier})
	return url, nonce, err
}

func (s *Service) oauthActor(ctx context.Context, state domain.SourceAuthorization) (domain.Scope, error) {
	role, err := s.Store.JobActor(ctx, state.Tenant, state.Actor)
	if err != nil {
		return domain.Scope{}, err
	}
	a := domain.Scope{Tenant: state.Tenant, Account: state.Actor, Role: role, RBAC: s.Auth.Config.RBACEnabled}
	const scene = "credential_manage"
	allowed := legacyRole(role, scene, false)
	if a.RBAC {
		allowed, err = s.Auth.Enterprise.CheckAccess(ctx, a.Tenant, a.Account, scene, "", "")
		if err != nil {
			return a, err
		}
	}
	if !allowed {
		return a, domain.ErrForbidden
	}
	return a, nil
}

func (s *Service) ExchangeSource(ctx context.Context, path, nonce, query string) error {
	state, err := s.Store.TakeSourceAuthorization(ctx, nonce)
	if err != nil {
		return err
	}
	id, err := provider.ParseID(path)
	if err != nil || state.Plugin != id.Plugin || state.Provider != id.Name {
		return domain.ErrForbidden
	}
	a, err := s.oauthActor(ctx, state)
	if err != nil {
		return err
	}
	previous, err := s.oauthTarget(ctx, a, id, state.Credential)
	if err != nil {
		return err
	}
	p, err := s.oauthSource(ctx, a.Tenant, id)
	if err != nil {
		return err
	}
	if state.Identifier != p.Identifier {
		return domain.ErrForbidden
	}
	client, err := s.sourceClient(ctx, a.Tenant, p)
	if err != nil {
		return err
	}
	req := provider.Dispatch{Tenant: a.Tenant, User: a.Account, ID: id, Identifier: p.Identifier}
	grant, err := s.SourcePlugins.ExchangeOAuth(ctx, req, s.sourceRedirect(path), client, query)
	if err != nil {
		return domain.ErrSourceOAuth
	}
	fields, err := p.Fields("oauth2")
	if err != nil {
		return domain.ErrSourceOAuth
	}
	sealed, err := s.Vault.Encrypt(ctx, a.Tenant, grant.Credentials, provider.Secrets(fields))
	if err != nil {
		return domain.ErrSourceOAuth
	}
	// The member, grant or role can change while the provider exchanges the code.
	a, err = s.oauthActor(ctx, state)
	if err != nil {
		return err
	}
	edit := domain.SourceEdit{Action: "create", Expected: previous, Credential: domain.SourceCredential{ID: state.Credential, AuthType: "oauth2", Sealed: sealed, Expires: grant.ExpiresAt, Visibility: "only_me", Owner: a.Account}}
	if previous != nil {
		edit.Action = "reauthorize"
	} else {
		edit.Credential.Name = domain.Text(grant.Metadata["name"])
		if state.Visibility == "all_team_members" {
			edit.Credential.Visibility = state.Visibility
		}
	}
	if avatar := domain.Text(grant.Metadata["avatar_url"]); avatar != "" {
		edit.Credential.Avatar = &avatar
	}
	return s.Store.EditSource(ctx, a, sourceProvider(id), edit)
}
