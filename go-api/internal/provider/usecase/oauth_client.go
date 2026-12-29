package usecase

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type oauthMetadata struct {
	identifier string
	provider   domain.ToolProvider
	schema     []any
	secrets    []string
}

func (s *Service) clientMetadata(ctx context.Context, sc domain.Scope, key domain.OAuthProvider) (oauthMetadata, error) {
	var p domain.ToolProvider
	var err error
	if key.Trigger {
		trigger, e := s.Daemon.TriggerProvider(ctx, sc.Tenant, key.ID)
		if e != nil {
			return oauthMetadata{}, e
		}
		ctor, _ := trigger.Declaration["subscription_constructor"].(domain.Object)
		p = domain.ToolProvider{Identifier: trigger.Identifier, Declaration: ctor}
	} else if local, ok := domain.BundledProvider(key.Name); ok && key.Plugin == "langgenius/"+key.Name {
		p = local
	} else {
		p, err = s.Daemon.ToolProvider(ctx, sc.Tenant, key.ID)
		if err != nil {
			return oauthMetadata{}, err
		}
	}
	fields, err := p.Fields("client")
	if err != nil {
		return oauthMetadata{}, err
	}
	return oauthMetadata{provider: p, identifier: p.Identifier, schema: append([]any{}, p.Schema("client")...), secrets: domain.Secrets(fields)}, nil
}

func (s *Service) clientValues(ctx context.Context, sc domain.Scope, key domain.OAuthProvider, snap domain.OAuthClientSnapshot, meta oauthMetadata) (domain.Credentials, error) {
	if snap.ID == "" || snap.Sealed == "" {
		return domain.Credentials{}, nil
	}
	var raw domain.Object
	if json.Unmarshal([]byte(snap.Sealed), &raw) != nil || raw == nil {
		if key.Trigger {
			return nil, domain.ErrTriggerClientConfig
		}
		return nil, domain.ErrCredentials
	}
	return s.Vault.Decrypt(ctx, sc.Tenant, snap.Sealed, meta.secrets)
}

func (s *Service) OAuthRedirect(provider string, trigger bool) string {
	path := "/tool/callback"
	if trigger {
		path = "/trigger/callback"
	}
	return strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/oauth/plugin/" + provider + path
}

func (s *Service) OAuthSettings(ctx context.Context, sc domain.Scope, key domain.OAuthProvider, provider string, paramsOnly bool) (Object, error) {
	snap, err := s.Store.ReadOAuthClient(ctx, sc, key)
	if err != nil {
		return nil, err
	}
	if paramsOnly && snap.ID == "" {
		return Object{}, nil
	}
	meta, err := s.clientMetadata(ctx, sc, key)
	if err != nil {
		return nil, err
	}
	values, err := s.clientValues(ctx, sc, key, snap, meta)
	if err != nil {
		return nil, err
	}
	params := values.MaskTool(meta.secrets)
	if paramsOnly {
		return Object(params), nil
	}
	system := false
	if snap.System != "" && meta.identifier != "" {
		manifest, err := s.Daemon.Manifest(ctx, sc.Tenant, meta.identifier)
		if err != nil {
			return nil, err
		}
		system = manifest["verified"] == true
	}
	redirect := s.OAuthRedirect(provider, key.Trigger)
	if key.Trigger {
		return Object{"configured": system || len(params) > 0, "system_configured": system, "custom_configured": len(params) > 0, "oauth_client_schema": meta.schema, "custom_enabled": snap.Enabled, "params": params, "redirect_uri": redirect}, nil
	}
	return Object{"schema": meta.schema, "is_oauth_custom_client_enabled": snap.Enabled, "is_system_oauth_params_exists": system, "client_params": params, "redirect_uri": redirect}, nil
}

func (s *Service) SetOAuthClient(ctx context.Context, sc domain.Scope, key domain.OAuthProvider, params domain.Credentials, enable *bool) error {
	if key.Trigger && params == nil && enable == nil {
		return nil
	}
	snap, err := s.Store.ReadOAuthClient(ctx, sc, key)
	if err != nil {
		return err
	}
	enabled := !key.Trigger || snap.ID == "" || snap.Enabled
	if enable != nil {
		enabled = *enable
	}
	meta, err := s.clientMetadata(ctx, sc, key)
	if err != nil {
		return err
	}
	sealed := "{}"
	if params != nil || !key.Trigger {
		current, err := s.clientValues(ctx, sc, key, snap, meta)
		if err != nil {
			return err
		}
		if params == nil {
			params = domain.Credentials{}
		}
		clear := restoreHiddenFields(params, current)
		if reflect.DeepEqual(current, clear) && snap.Sealed != "" {
			sealed = snap.Sealed
		} else {
			sealed, err = s.Vault.Encrypt(ctx, sc.Tenant, clear, meta.secrets)
			if err != nil {
				return err
			}
		}
	}
	return s.Store.SaveOAuthClient(ctx, sc, key, snap, sealed, enabled)
}
