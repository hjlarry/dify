package usecase

import (
	"context"
	"errors"
	"math"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type resolvedClient struct {
	meta     oauthMetadata
	dispatch domain.Dispatch
	params   domain.Credentials
}

func (s *Service) resolveClient(ctx context.Context, sc domain.Scope, key domain.OAuthProvider) (resolvedClient, error) {
	var client resolvedClient
	snap, err := s.Store.ReadOAuthClient(ctx, sc, key)
	if err != nil {
		return client, err
	}
	meta, err := s.clientMetadata(ctx, sc, key)
	if err != nil {
		return client, err
	}
	client.meta = meta
	client.dispatch = domain.Dispatch{Tenant: sc.Tenant, User: sc.Account, ID: key.ID, Identifier: meta.identifier}
	if snap.Enabled {
		client.params, err = s.clientValues(ctx, sc, key, snap, meta)
		return client, err
	}
	if snap.System != "" && meta.identifier != "" {
		manifest, err := s.Daemon.Manifest(ctx, sc.Tenant, meta.identifier)
		if err != nil {
			return client, err
		}
		if manifest["verified"] == true {
			client.params, err = crypto.DecryptSystemParams(s.Auth.Config.SecretKey, snap.System)
			if err != nil {
				if key.Trigger {
					return client, domain.ErrTriggerClientConfig
				}
				return client, domain.ErrCredentials
			}
			return client, nil
		}
	}
	if key.Trigger {
		return client, domain.ErrTriggerOAuthClient
	}
	return client, domain.ErrOAuthClient
}

func (s *Service) StartPluginOAuth(ctx context.Context, sc domain.Scope, key domain.OAuthProvider, path, visibility string) (Object, string, error) {
	client, err := s.resolveClient(ctx, sc, key)
	if err != nil {
		return nil, "", err
	}
	attempt := domain.OAuthAttempt{Tenant: sc.Tenant, Actor: sc.Account, Plugin: key.Plugin, Provider: key.Name, Identifier: client.meta.identifier,
		Redirect: s.OAuthRedirect(path, key.Trigger)}
	out := Object{}
	if key.Trigger {
		draft, err := s.CreateTriggerDraft(ctx, sc, key.ID, "oauth2")
		if err != nil {
			return nil, "", err
		}
		attempt.Flow, attempt.Draft = "trigger", draft["id"].(string)
		out["subscription_builder_id"], out["subscription_builder"] = attempt.Draft, draft
	} else {
		if visibility != "all_team_members" {
			visibility = "only_me"
		}
		attempt.Flow, attempt.Visibility = "tool", visibility
	}
	url, err := s.Daemon.AuthorizationURL(ctx, client.dispatch, attempt.Redirect, client.params)
	if err != nil {
		if key.Trigger {
			return nil, "", domain.ErrTriggerOAuthProvider
		}
		return nil, "", domain.ErrOAuthProvider
	}
	out["authorization_url"] = url
	nonce, err := s.Store.SaveOAuthAttempt(ctx, attempt)
	return out, nonce, err
}

func (s *Service) oauthMember(ctx context.Context, attempt domain.OAuthAttempt, trigger bool) (domain.Scope, error) {
	if err := s.Auth.Accounts.ActiveAccount(ctx, attempt.Actor); err != nil {
		return domain.Scope{}, domain.ErrForbidden
	}
	w, err := s.Auth.Accounts.OpenWorkspace(ctx, attempt.Actor, attempt.Tenant)
	if err != nil || w.Role == "" || w.Status != "normal" {
		return domain.Scope{}, domain.ErrForbidden
	}
	ctx = identity.WithConsole(ctx, identity.ConsoleSubject{AccountID: attempt.Actor, Workspace: w})
	if trigger {
		return s.AuthorizeTriggerEditor(ctx, "plugin_preferences")
	}
	return s.Authorize(ctx, "credential_manage")
}

func (s *Service) FinishPluginOAuth(ctx context.Context, key domain.OAuthProvider, path, nonce, query string) (string, error) {
	invalid, failed, flow := domain.ErrToolOAuthInvalid, domain.ErrOAuthProvider, "tool"
	if key.Trigger {
		invalid, failed, flow = domain.ErrTriggerOAuthContext, domain.ErrTriggerOAuthProvider, "trigger"
	} else if nonce == "" {
		return "", domain.ErrToolOAuthMissing
	}
	attempt, err := s.Store.TakeOAuthAttempt(ctx, nonce)
	if err != nil {
		if errors.Is(err, domain.ErrOAuthContext) {
			return "", invalid
		}
		return "", err
	}
	redirect := s.OAuthRedirect(path, key.Trigger)
	if attempt.Plugin != key.Plugin || attempt.Provider != key.Name {
		if !key.Trigger {
			return "", identity.Reject(403, "forbidden", "OAuth context belongs to another provider")
		}
		return "", invalid
	}
	if (attempt.Draft != "") != key.Trigger ||
		attempt.Flow != "" && attempt.Flow != flow || attempt.Redirect != "" && attempt.Redirect != redirect {
		return "", invalid
	}
	sc, err := s.oauthMember(ctx, attempt, key.Trigger)
	if err != nil {
		return "", err
	}
	client, err := s.resolveClient(ctx, sc, key)
	if err != nil {
		return "", err
	}
	if attempt.Identifier != "" && attempt.Identifier != client.meta.identifier {
		if !key.Trigger {
			return "", identity.Reject(403, "forbidden", "Plugin changed during OAuth authorization; restart authorization")
		}
		return "", invalid
	}
	if key.Trigger {
		draft, err := s.Store.TriggerDraft(ctx, sc, key.ID, attempt.Draft)
		if err != nil || draft == nil || draft.Kind != "oauth2" {
			return "", invalid
		}
	}
	result, err := s.Daemon.ExchangeOAuth(ctx, client.dispatch, redirect, client.params, query)
	if err != nil || len(result.Credentials) == 0 {
		return "", failed
	}
	if key.Trigger {
		if result.ExpiresAt > math.MaxInt32 || result.ExpiresAt < math.MinInt32 {
			return "", failed
		}
		expires := int32(result.ExpiresAt)
		patch := domain.TriggerPatch{Credentials: result.Credentials, CredentialExpires: &expires}
		return "", s.Store.EditTriggerDraft(ctx, sc, key.ID, attempt.Draft, patch, false, nil)
	}
	fields, err := client.meta.provider.Fields("oauth2")
	if err != nil {
		return "", failed
	}
	sealed, err := s.Vault.Encrypt(ctx, sc.Tenant, result.Credentials, domain.Secrets(fields))
	if err != nil {
		return "", err
	}
	visibility := attempt.Visibility
	if visibility != "all_team_members" {
		visibility = "only_me"
	}
	return s.Store.CreateOAuthTool(ctx, sc, key.ID, sealed, visibility, result.ExpiresAt)
}
