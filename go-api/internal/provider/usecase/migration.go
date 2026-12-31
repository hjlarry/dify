package usecase

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// MigrationAPI is the private operator representation. In particular, the
// redacted package must not contain a mask that could be imported as a key.
func (s *Service) MigrationAPI(ctx context.Context, tenant, name string, secrets bool) (Object, error) {
	p, err := s.Store.CustomAPI(ctx, tenant, name)
	if err != nil {
		return nil, err
	}
	item := Object{
		"provider_name": name, "source_tenant_id": tenant, "schema_type": p.API.SchemaType, "schema": p.API.Schema,
		"description": p.Description, "icon": toolIcon(p.Icon), "privacy_policy": p.API.Privacy,
		"custom_disclaimer": p.API.Disclaimer, "labels": append([]string{}, p.Labels...),
	}
	if secrets {
		creds, err := s.apiFields(ctx, tenant, p)
		if err != nil {
			return nil, err
		}
		item["credentials"] = creds
	}
	return item, nil
}

// MigrationMCP exports the v1 private connection. The caller omits the entire
// section and records only the reference when secrets are disabled.
func (s *Service) MigrationMCP(ctx context.Context, tenant, ref string) (Object, error) {
	resolved, err := s.Store.MCPTool(ctx, tenant, ref)
	if err != nil {
		return nil, err
	}
	p, err := s.Store.MCPConfiguration(ctx, tenant, resolved.ID)
	if err != nil {
		return nil, err
	}
	m := p.MCP
	if ref != p.ID && ref != m.Server {
		return nil, domain.ErrCredentialChanged
	}
	address, err := s.OpenTenantString(ctx, tenant, m.URL)
	if err != nil {
		return nil, err
	}
	headers, err := s.mcpHeaders(ctx, tenant, m.Headers)
	if err != nil {
		return nil, err
	}
	// Dify 1.21.1 serializes authentication from the decrypted headers.
	// Do not include cached OAuth tokens or a registered client's secrets.
	var auth Object
	if id, _ := headers["client_id"].(string); id != "" {
		auth = Object{"client_id": id, "client_secret": headers["client_secret"]}
	}
	var tools []Object
	if json.Unmarshal([]byte(m.Tools), &tools) != nil || tools == nil {
		tools = []Object{}
	}
	item := Object{
		"source_tenant_id": tenant, "id": p.ID, "name": p.Name, "server_url": address, "server_identifier": m.Server,
		"configuration":  Object{"timeout": m.Timeout, "sse_read_timeout": m.ReadTimeout},
		"authentication": auth, "headers": headers, "tools": tools,
	}
	var emoji Object
	if json.Unmarshal([]byte(p.Icon), &emoji) == nil && emoji != nil {
		item["icon"], item["icon_background"], item["icon_type"] = emoji["content"], emoji["background"], "emoji"
	} else {
		if !p.UploadedIcon {
			return nil, domain.ErrMissing
		}
		icon, err := s.uploadedIcon(p.Icon)
		if err != nil {
			return nil, err
		}
		item["icon"], item["icon_background"], item["icon_type"] = icon, nil, "url"
	}
	return item, nil
}

// RestoreMCP initializes tenant encryption and pins the exported catalog in a
// single write. Importing a package must not send its secrets to a remote URL.
// Missing catalogs can be refreshed explicitly in the destination workspace.
func (s *Service) RestoreMCP(ctx context.Context, sc domain.Scope, id string, settings MCPSettings, tools []Object) (string, error) {
	if err := s.AllowMCP(ctx, sc); err != nil {
		return "", err
	}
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
	if tools != nil {
		raw, err := json.Marshal(tools)
		if err != nil {
			return "", domain.ErrInvalid
		}
		p.MCP.Tools, p.MCP.Authed = string(raw), true
	} else if changed {
		p.MCP.Tools, p.MCP.Authed = "[]", false
	}
	return s.Store.SaveMCPConfiguration(ctx, sc, p)
}
