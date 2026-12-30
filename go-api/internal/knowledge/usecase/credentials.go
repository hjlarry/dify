package usecase

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type SourcePlugins interface {
	RefreshOAuth(context.Context, provider.Dispatch, string, provider.Credentials) (provider.Credentials, int64, error)
	Manifest(context.Context, string, string) (provider.Object, error)
	AuthorizationURL(context.Context, provider.Dispatch, string, provider.Credentials) (string, error)
	ExchangeOAuth(context.Context, provider.Dispatch, string, provider.Credentials, string) (provider.OAuthGrant, error)
	Datasources(context.Context, string) ([]provider.Datasource, error)
	Datasource(context.Context, string, provider.ID) (provider.Datasource, error)
	ValidateDatasource(context.Context, provider.Dispatch) error
	InvokeDatasource(context.Context, provider.DatasourceRequest, func(domain.Object) error) error
}

type CredentialInput struct {
	ID         string               `json:"id"`
	Credential string               `json:"credential_id"`
	Name       string               `json:"name"`
	Values     provider.Credentials `json:"credentials"`
	Client     provider.Credentials `json:"client_params"`
	Enabled    *bool                `json:"enable_oauth_custom_client"`
}

func sourceProvider(id provider.ID) domain.SourceProvider {
	return domain.SourceProvider{Plugin: id.Plugin, Name: id.Name}
}
func (s *Service) sourceRedirect(providerID string) string {
	return strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/oauth/plugin/" + providerID + "/datasource/callback"
}

func (s *Service) visibleCredentials(ctx context.Context, a domain.Scope, p provider.Datasource) ([]domain.Object, error) {
	rows, err := s.Store.VisibleSources(ctx, a, sourceProvider(p.ID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.Object, 0, len(rows))
	for _, r := range rows {
		fields, err := p.Fields(r.AuthType)
		if err != nil {
			return nil, domain.ErrSourceCredential
		}
		values, err := provider.ParseCredentials(r.Sealed)
		if err != nil {
			return nil, domain.ErrSourceCredential
		}
		filtered, err := provider.Form(values, fields, false)
		if err != nil {
			return nil, domain.ErrSourceCredential
		}
		masked := filtered.Masked(provider.Secrets(fields))
		out = append(out, domain.Object{"id": r.ID, "type": r.AuthType, "name": r.Name, "avatar_url": r.Avatar, "is_default": r.Default, "credential": masked})
	}
	return out, nil
}

func (s *Service) SourceList(ctx context.Context, a domain.Scope, defaults bool) ([]domain.Object, error) {
	out := []domain.Object{}
	if s.SourcePlugins == nil {
		return out, nil
	}
	plugins, err := s.SourcePlugins.Datasources(ctx, a.Tenant)
	if err != nil {
		return nil, domain.ErrSourceUnavailable
	}
	for _, p := range plugins {
		if defaults {
			switch p.ID.Plugin {
			case "langgenius/firecrawl_datasource", "watercrawl/watercrawl_datasource", "langgenius/jina_datasource", "langgenius/notion_datasource":
			default:
				continue
			}
		}
		meta := domain.Child(p.Declaration["identity"])
		credentials, err := s.visibleCredentials(ctx, a, p)
		if err != nil {
			return nil, err
		}
		schema := p.Schema("api-key")
		if schema == nil {
			schema = []any{}
		}
		row := domain.Object{"provider": p.ID.Name, "name": p.ID.Name, "plugin_id": p.ID.Plugin, "plugin_unique_identifier": p.Identifier, "icon": meta["icon"],
			"author": meta["author"], "description": meta["description"], "label": meta["label"], "credential_schema": schema, "oauth_schema": nil, "credentials_list": credentials}
		if domain.Child(p.Declaration["oauth_schema"]) != nil {
			settings, err := s.Store.SourceClient(ctx, a.Tenant, sourceProvider(p.ID))
			if err != nil {
				return nil, err
			}
			var client provider.Credentials
			if settings.Sealed != "" {
				fields, err := p.Fields("client")
				if err != nil || s.Vault == nil {
					return nil, domain.ErrSourceCredential
				}
				secret := provider.Secrets(fields)
				v, err := s.Vault.Decrypt(ctx, a.Tenant, settings.Sealed, secret)
				if err != nil {
					return nil, domain.ErrSourceCredential
				}
				filtered, err := provider.Form(v, fields, false)
				if err != nil {
					return nil, domain.ErrSourceCredential
				}
				client = filtered.MaskTool(secret)
			}
			row["oauth_schema"] = domain.Object{"client_schema": p.Schema("client"), "credentials_schema": p.Schema("oauth2"), "oauth_custom_client_params": client,
				"is_oauth_custom_client_enabled": settings.Enabled, "is_system_oauth_params_exists": settings.System != "", "redirect_uri": s.sourceRedirect(p.ID.String())}
		}
		out = append(out, row)
	}
	return out, nil
}
func (s *Service) CredentialList(ctx context.Context, a domain.Scope, id provider.ID) ([]domain.Object, error) {
	if s.SourcePlugins == nil {
		return nil, domain.ErrSourceUnavailable
	}
	plugin, err := s.SourcePlugins.Datasource(ctx, a.Tenant, id)
	if err != nil {
		return nil, domain.ErrSourceUnavailable
	}
	return s.visibleCredentials(ctx, a, plugin)
}

func (s *Service) sealSource(ctx context.Context, a domain.Scope, id provider.ID, values provider.Credentials, kind, previous string) (string, error) {
	if s.SourcePlugins == nil || s.Vault == nil {
		return "", domain.ErrSourceUnavailable
	}
	p, err := s.SourcePlugins.Datasource(ctx, a.Tenant, id)
	if err != nil {
		return "", domain.ErrSourceUnavailable
	}
	fields, err := p.Fields(kind)
	if err != nil {
		return "", domain.ErrSourceCredential
	}
	keys := provider.Secrets(fields)
	var old provider.Credentials
	if previous != "" {
		old, err = s.Vault.Decrypt(ctx, a.Tenant, previous, keys)
		if err != nil {
			return "", domain.ErrSourceCredential
		}
	}
	restored, err := values.Restore(old, keys)
	if err != nil {
		return "", domain.ErrSourceCredential
	}
	saved, err := provider.Form(restored, fields, true)
	if err != nil {
		return "", domain.ErrSourceValidation
	}
	if kind != "client" {
		// Never send an echoed secret to an endpoint supplied by this edit.
		for _, key := range keys {
			if values[key] == provider.Hidden && !reflect.DeepEqual(old["base_url"], saved["base_url"]) {
				return "", domain.Invalid("Enter the API key again when changing the provider URL.")
			}
		}
		req := provider.Dispatch{Tenant: a.Tenant, User: a.Account, ID: id, Identifier: p.Identifier, Credentials: saved}
		if err = s.SourcePlugins.ValidateDatasource(ctx, req); err != nil {
			var upstream *provider.PluginError
			if errors.As(err, &upstream) {
				if upstream.Status == 429 || strings.Contains(upstream.Kind, "RateLimit") {
					return "", domain.ErrSourceThrottled
				}
				if upstream.Kind == "DatasourceCredentialValidationError" || upstream.Kind == "ToolProviderCredentialValidationError" {
					return "", domain.ErrSourceValidation
				}
			}
			return "", domain.ErrSourceUnavailable
		}
	}
	return s.Vault.Encrypt(ctx, a.Tenant, saved, keys)
}
func (s *Service) SaveSource(ctx context.Context, a domain.Scope, id provider.ID, action string, in CredentialInput) error {
	p := sourceProvider(id)
	v := domain.SourceCredential{ID: in.Credential, Name: in.Name}
	edit := domain.SourceEdit{Action: action}
	switch action {
	case "create":
		if in.Values == nil {
			return domain.ErrSourceCredential
		}
		v.AuthType, v.Visibility, v.Expires = "api-key", "all_team_members", -1
	case "default":
		v.ID = in.ID
	case "update-name":
		if in.Name == "" {
			return domain.Invalid("Name is required.")
		}
	case "update", "delete":
	default:
		return domain.ErrSourceCredential
	}
	if action == "create" || action == "update" && len(in.Values) > 0 {
		var prior domain.SourceCredential
		var err error
		if action == "update" {
			if v.ID == "" {
				return domain.ErrSourceCredential
			}
			prior, err = s.Store.SourceCredential(ctx, a, p, v.ID, false)
			if err != nil {
				return err
			}
			if prior.AuthType != "api-key" {
				return domain.Invalid("Use reauthorization to update OAuth credentials")
			}
			edit.Expected = &prior
		}
		v.Sealed, err = s.sealSource(ctx, a, id, in.Values, "api-key", prior.Sealed)
		if err != nil {
			return err
		}
	}
	edit.Credential = v
	return s.Store.EditSource(ctx, a, p, edit)
}
func (s *Service) SaveClient(ctx context.Context, a domain.Scope, id provider.ID, in CredentialInput, remove bool) error {
	p := sourceProvider(id)
	before, err := s.Store.SourceClient(ctx, a.Tenant, p)
	if err != nil {
		return err
	}
	var next domain.SourceClient
	if !remove {
		next = before
		if next.Sealed == "" {
			next.Sealed = "{}"
		}
		if in.Client != nil {
			next.Sealed, err = s.sealSource(ctx, a, id, in.Client, "client", before.Sealed)
			if err != nil {
				return err
			}
		}
		if in.Enabled != nil {
			next.Enabled = *in.Enabled
		}
	}
	return s.Store.SetSourceClient(ctx, a, p, before, next)
}
