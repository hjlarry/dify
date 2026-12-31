package usecase

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) mcpRedirect() string {
	return strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/mcp/oauth/callback"
}

func (s *Service) mcpValues(ctx context.Context, tenant, raw string) (domain.Credentials, domain.MCPClient, error) {
	var client domain.MCPClient
	stored, err := domain.ParseCredentials(raw)
	if err != nil {
		return nil, client, err
	}
	var keys []string
	for k, v := range stored {
		if str, ok := v.(string); ok && str != "" {
			keys = append(keys, k)
		}
	}
	plain, err := s.Vault.Decrypt(ctx, tenant, raw, keys)
	if err != nil {
		return nil, client, err
	}
	values, _, err := s.mcpClient(ctx, tenant, raw)
	if err != nil {
		return nil, client, err
	}
	client.ID, _ = values["client_id"].(string)
	client.Secret, _ = values["client_secret"].(string)
	return plain, client, nil
}

func (s *Service) exchangeMCP(ctx context.Context, tenant string, row *domain.MCPTool, grant domain.MCPGrant) error {
	tokens, err := s.MCPOAuth.Token(ctx, grant)
	if err != nil || tokens["access_token"] == nil {
		return errMCPConnect
	}
	// Credentials have exactly one nested client object. Replace the
	// previous token set and remove old PKCE verifiers on successful consent.
	previous, err := domain.ParseCredentials(row.Credentials)
	if err != nil {
		return err
	}
	tokens["client_information"] = previous["client_information"]
	row.Credentials, err = s.Vault.Encrypt(ctx, tenant, tokens, []string{"access_token", "refresh_token", "token_type", "scope", "grant_type"})
	if err != nil {
		return err
	}
	row.Authed = true
	row.Revision, err = s.Store.SaveMCPAuthorization(ctx, tenant, *row)
	return err
}

func (s *Service) clearMCP(ctx context.Context, tenant string, row domain.MCPTool) error {
	row.Credentials, row.Tools, row.Authed = "{}", "[]", false
	if _, err := s.Store.SaveMCPAuthorization(ctx, tenant, row); err != nil {
		return err
	}
	return errMCPConnect
}

func (s *Service) AuthorizeMCP(ctx context.Context, sc domain.Scope, id string, hasCode bool) (Object, error) {
	if err := s.AllowMCP(ctx, sc); err != nil {
		return nil, err
	}
	p, err := s.Store.MCPConfiguration(ctx, sc.Tenant, id)
	if err != nil {
		return nil, err
	}
	if s.CheckMCP == nil || s.MCPOAuth == nil {
		return nil, domain.ErrInvalid
	}
	err = s.CheckMCP(ctx, sc.Tenant, p.MCP)
	if err == nil {
		p.MCP.Authed = true
		_, err = s.Store.SaveMCPAuthorization(ctx, sc.Tenant, p.MCP)
		return Object{"result": "success"}, err
	}
	var challenge *domain.MCPChallenge
	if !errors.As(err, &challenge) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, s.clearMCP(ctx, sc.Tenant, p.MCP)
	}
	// The POST payload carries no state. Only the single-use callback can
	// exchange an authorization code for tokens.
	if hasCode {
		return nil, domain.ErrInvalid
	}
	return s.mcpGrant(ctx, sc, &p.MCP, challenge.Authenticate, true)
}

func (s *Service) mcpGrant(ctx context.Context, sc domain.Scope, row *domain.MCPTool, challenge string, interactive bool) (Object, error) {
	if s.MCPOAuth == nil {
		return nil, errMCPConnect
	}
	address, err := s.OpenTenantString(ctx, sc.Tenant, row.URL)
	if err != nil {
		return nil, err
	}
	values, client, err := s.mcpValues(ctx, sc.Tenant, row.Credentials)
	if err != nil {
		return nil, err
	}
	scope, _ := values["scope"].(string)
	meta, err := s.MCPOAuth.Discover(ctx, address, challenge, scope)
	if err != nil {
		return nil, errMCPConnect
	}
	refresh, _ := values["refresh_token"].(string)
	if !meta.Code || refresh != "" {
		if client.ID == "" || meta.Code && !meta.Refresh {
			return nil, errMCPConnect
		}
		grant := domain.MCPGrant{Endpoint: meta.Token, Scope: meta.Scope, Client: client}
		if meta.Code {
			grant.RefreshToken = refresh
		}
		err = s.exchangeMCP(ctx, sc.Tenant, row, grant)
		if interactive && grant.RefreshToken != "" && errors.Is(err, errMCPConnect) {
			return nil, s.clearMCP(ctx, sc.Tenant, *row)
		}
		return Object{"result": "success"}, err
	}
	if !interactive {
		return nil, errMCPConnect
	}
	redirect := s.mcpRedirect()
	if client.ID == "" {
		client, err = s.MCPOAuth.Register(ctx, meta.Register, redirect)
		if err != nil || client.ID == "" {
			return nil, errMCPConnect
		}
		row.Credentials, err = s.sealMCPClient(ctx, sc.Tenant, client, true)
		if err != nil {
			return nil, err
		}
		row.Revision, err = s.Store.SaveMCPAuthorization(ctx, sc.Tenant, *row)
		if err != nil {
			return nil, err
		}
	}
	var random [32]byte
	if _, err = rand.Read(random[:]); err != nil {
		return nil, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(random[:])
	target, verifier := s.MCPOAuth.Start(meta, client.ID, redirect, nonce)
	attempt := domain.MCPAttempt{Tenant: sc.Tenant, Actor: sc.Account, Provider: row.ID, Revision: row.Revision, Verifier: verifier, Redirect: redirect}
	attempt.Metadata.Token = meta.Token
	if err = s.Store.SaveMCPAttempt(ctx, nonce, attempt); err != nil {
		return nil, err
	}
	return Object{"authorization_url": target}, nil
}

func (s *Service) FinishMCP(ctx context.Context, nonce, code string) error {
	if code == "" || s.MCPOAuth == nil {
		return domain.ErrInvalid
	}
	state, err := s.Store.TakeMCPAttempt(ctx, nonce)
	if err != nil {
		return err
	}
	if state.Redirect != s.mcpRedirect() {
		return domain.ErrOAuthContext
	}
	p, err := s.Store.MCPConfiguration(ctx, state.Tenant, state.Provider)
	if err != nil {
		return err
	}
	if state.Actor != "" {
		if state.Revision != p.MCP.Revision {
			return domain.ErrCredentialChanged
		}
		if err = s.Auth.Accounts.ActiveAccount(ctx, state.Actor); err != nil {
			return domain.ErrForbidden
		}
		w, err := s.Auth.Accounts.OpenWorkspace(ctx, state.Actor, state.Tenant)
		if err != nil || w.Role == "" || w.Status != "normal" {
			return domain.ErrForbidden
		}
		if err = s.AllowMCP(ctx, domain.Scope{Tenant: state.Tenant, Account: state.Actor}); err != nil {
			return err
		}
	}
	values, client, err := s.mcpValues(ctx, state.Tenant, p.MCP.Credentials)
	if err != nil {
		return err
	}
	if state.Actor == "" {
		// 1.21.1 stored a second copy of the verifier on the provider.
		// Accept an in-flight callback only if all three bindings still match.
		address, err := s.OpenTenantString(ctx, state.Tenant, p.MCP.URL)
		if err != nil || state.Server != address || state.LegacyClient == nil || state.LegacyClient.ID != client.ID || values["code_verifier"] != state.Verifier {
			return domain.ErrOAuthContext
		}
	}
	return s.exchangeMCP(ctx, state.Tenant, &p.MCP, domain.MCPGrant{Client: client, Code: code, Endpoint: state.Metadata.Token, Verifier: state.Verifier, Redirect: state.Redirect})
}

// RenewMCP is the noninteractive path for a rejected catalog request or
// workflow call. A concurrent refresh can be reused, but a provider edit
// must never redirect the pending operation to a different destination.
func (s *Service) RenewMCP(ctx context.Context, tenant string, used domain.MCPTool, challenge string) (domain.MCPTool, error) {
	var next domain.MCPTool
	err := s.Store.WithMCPRefresh(ctx, tenant, used.ID, func(lease context.Context) error {
		p, err := s.Store.MCPConfiguration(lease, tenant, used.ID)
		if err != nil {
			return err
		}
		row := p.MCP
		if !used.Authed || !row.Authed || row.URL != used.URL || row.Headers != used.Headers || row.Mode != used.Mode || row.Tools != used.Tools {
			return domain.ErrCredentialChanged
		}
		if row.Credentials == used.Credentials {
			if _, err = s.mcpGrant(lease, domain.Scope{Tenant: tenant}, &row, challenge, false); err != nil {
				return err
			}
		} else {
			_, before, err := s.mcpValues(lease, tenant, used.Credentials)
			if err != nil {
				return err
			}
			values, after, err := s.mcpValues(lease, tenant, row.Credentials)
			if err != nil || before.ID == "" || before != after || values["access_token"] == nil {
				return domain.ErrCredentialChanged
			}
		}
		next = row
		return nil
	})
	return next, err
}
