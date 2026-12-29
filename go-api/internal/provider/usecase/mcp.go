package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type MCPAuthentication struct {
	ClientID string  `json:"client_id"`
	Secret   *string `json:"client_secret"`
}

type MCPSettings struct {
	Name, Address, Server, Icon, IconType, Background, Identity string
	Timeout, ReadTimeout                                        float64
	Headers                                                     map[string]string
	Auth                                                        *MCPAuthentication
}

func (s *Service) AllowMCP(ctx context.Context, sc domain.Scope) error {
	if !s.Auth.Config.RBACEnabled {
		return nil
	}
	allowed, err := s.Auth.Enterprise.CheckAccess(ctx, sc.Tenant, sc.Account, "mcp_manage", "", "")
	if err != nil {
		return err
	}
	if !allowed {
		return domain.ErrForbidden
	}
	return nil
}

func (s *Service) initMCP(ctx context.Context, sc domain.Scope, p *domain.StoredProvider, settings MCPSettings) (bool, error) {
	previous := p.MCP
	changed := false
	if p.ID == "" || !strings.Contains(settings.Address, domain.Hidden) {
		endpoint, err := url.Parse(settings.Address)
		if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Scheme != "http" && endpoint.Scheme != "https" {
			return false, identity.Reject(400, "bad_request", "Server URL is not valid.")
		}
		p.MCP.URLHash = fmt.Sprintf("%x", sha256.Sum256([]byte(settings.Address)))
		changed = p.ID != "" && p.MCP.URLHash != previous.URLHash
		p.MCP.URL, err = s.sealMCPString(ctx, sc.Tenant, settings.Address)
		if err != nil {
			return false, err
		}
	}
	p.Name, p.MCP.Name, p.MCP.Server = settings.Name, settings.Name, settings.Server
	p.MCP.Timeout, p.MCP.ReadTimeout = settings.Timeout, settings.ReadTimeout
	if settings.Identity != "" {
		p.MCP.Mode = settings.Identity
	}
	if p.MCP.Mode == "" || settings.Identity != "" && s.Auth.Config.Edition != "ENTERPRISE" {
		p.MCP.Mode = "off"
	}
	if p.MCP.Mode != "off" && p.MCP.Mode != "idp_token" {
		return false, domain.ErrInvalid
	}
	p.UploadedIcon = settings.IconType != "emoji"
	if p.UploadedIcon {
		p.Icon = settings.Icon
	} else {
		icon, _ := json.Marshal(Object{"background": settings.Background, "content": settings.Icon})
		p.Icon = string(icon)
	}
	var err error
	p.MCP.Headers, err = s.mergeMCPHeaders(ctx, sc.Tenant, previous.Headers, settings.Headers, changed)
	if err != nil {
		return false, err
	}
	p.MCP.Credentials, err = s.mergeMCPClient(ctx, sc.Tenant, previous.Credentials, settings.Auth, changed)
	return changed, err
}

func (s *Service) probeMCP(ctx context.Context, sc domain.Scope, p *domain.StoredProvider, challengeOK bool) error {
	if s.DiscoverMCP == nil {
		return domain.ErrInvalid
	}
	tools, err := s.DiscoverMCP(ctx, sc.Tenant, p.MCP)
	if err != nil {
		var auth *domain.MCPChallenge
		if challengeOK && errors.As(err, &auth) {
			p.MCP.Authed, p.MCP.Tools = false, "[]"
			return nil
		}
		return err
	}
	if tools == nil {
		tools = []Object{}
	}
	data, err := json.Marshal(tools)
	if err != nil {
		return domain.ErrInvalid
	}
	p.MCP.Authed, p.MCP.Tools = true, string(data)
	return nil
}

var errMCPConnect = identity.Reject(400, "bad_request", "Failed to connect to MCP server.")

func (s *Service) SaveMCP(ctx context.Context, sc domain.Scope, id string, settings MCPSettings) (string, error) {
	p := domain.StoredProvider{MCP: domain.MCPTool{Tools: "[]"}}
	var err error
	if id != "" {
		p, err = s.Store.MCPConfiguration(ctx, sc.Tenant, id)
		if err != nil {
			return "", err
		}
	}
	changed, err := s.initMCP(ctx, sc, &p, settings)
	if err != nil {
		return "", err
	}
	if changed {
		if err = s.probeMCP(ctx, sc, &p, true); err != nil {
			return "", errMCPConnect
		}
	}
	key, err := s.Store.SaveMCPConfiguration(ctx, sc, p)
	if err != nil || id != "" {
		return key, err
	}
	// Persist before first contact so an unavailable server can be configured
	// and authenticated later. Re-read its revision before external I/O.
	p, err = s.Store.MCPConfiguration(ctx, sc.Tenant, key)
	if err != nil {
		return "", err
	}
	if err = s.probeMCP(ctx, sc, &p, true); err == nil && p.MCP.Authed {
		_, err = s.Store.SaveMCPConfiguration(ctx, sc, p)
		if err != nil && !errors.Is(err, domain.ErrCredentialChanged) {
			return "", err
		}
	}
	return key, nil
}

func (s *Service) RefreshMCP(ctx context.Context, sc domain.Scope, id string) error {
	p, err := s.Store.MCPConfiguration(ctx, sc.Tenant, id)
	if err != nil {
		return err
	}
	if !p.MCP.Authed {
		return identity.Reject(400, "bad_request", "Please auth the tool first")
	}
	if err = s.probeMCP(ctx, sc, &p, false); err != nil {
		var challenge *domain.MCPChallenge
		if !errors.As(err, &challenge) {
			return errMCPConnect
		}
		p.MCP, err = s.RenewMCP(ctx, sc.Tenant, p.MCP, challenge.Authenticate)
		if err != nil || s.probeMCP(ctx, sc, &p, false) != nil {
			return errMCPConnect
		}
	}
	_, err = s.Store.SaveMCPConfiguration(ctx, sc, p)
	return err
}

func (s *Service) MCPDetails(ctx context.Context, sc domain.Scope, id string) (Object, error) {
	p, err := s.Store.MCPConfiguration(ctx, sc.Tenant, id)
	if err != nil {
		return nil, err
	}
	v := Object{"id": p.ID, "type": "mcp", "name": p.Name, "author": p.Author, "icon": toolIcon(p.Icon), "icon_dark": "",
		"label": localized(p.Name), "description": localized(""), "labels": []string{}, "team_credentials": Object{}, "allow_delete": true,
		"is_team_authorization": p.MCP.Authed, "server_identifier": p.MCP.Server, "tools": mcpTools(p)}
	if err = s.mcpSettings(ctx, sc.Tenant, p, v); err != nil {
		return nil, err
	}
	headers, err := s.mcpHeaders(ctx, sc.Tenant, p.MCP.Headers)
	if err != nil {
		return nil, err
	}
	v["masked_headers"] = headers.MaskTool(slices.Collect(maps.Keys(headers)))
	auth, dynamic, err := s.mcpClient(ctx, sc.Tenant, p.MCP.Credentials)
	if err != nil {
		return nil, err
	}
	if len(auth) > 0 {
		v["authentication"] = auth.MaskTool([]string{"client_id", "client_secret"})
	}
	v["is_dynamic_registration"] = dynamic
	return v, nil
}
