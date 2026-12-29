package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func localized(v string) Object { return Object{"en_US": v, "zh_Hans": v} }

func toolIcon(raw string) any {
	var icon map[string]string
	if json.Unmarshal([]byte(raw), &icon) == nil {
		bg, b := icon["background"]
		content, c := icon["content"]
		if b && c {
			return Object{"background": bg, "content": content}
		}
	}
	return Object{"content": "😁", "background": "#252525"}
}

func (s *Service) StoredTools(ctx context.Context, sc domain.Scope, kind string, includeSettings bool) ([]Object, error) {
	list, err := s.Store.StoredProviders(ctx, sc.Tenant, kind)
	if err != nil {
		return nil, err
	}
	out := make([]Object, 0, len(list))
	for _, p := range list {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := Object{
			"id": p.ID, "author": p.Author, "name": p.Label, "type": kind,
			"label": localized(p.Label), "description": localized(p.Description), "icon": toolIcon(p.Icon), "icon_dark": "",
			"team_credentials": domain.Credentials{}, "is_team_authorization": true, "allow_delete": true,
			"labels": append([]string{}, p.Labels...), "plugin_id": nil, "plugin_unique_identifier": nil,
		}
		switch kind {
		case "api":
			if err := s.apiTools(ctx, sc.Tenant, p, v, includeSettings); err != nil {
				return nil, err
			}
		case "workflow":
			tool, ok := workflowTool(p)
			if !ok {
				continue
			}
			v["workflow_app_id"] = p.Workflow.App
			v["tools"] = []Object{tool}
		case "mcp":
			v["server_identifier"], v["is_team_authorization"], v["tools"] = p.MCP.Server, p.MCP.Authed, mcpTools(p)
			if includeSettings {
				if err := s.mcpSettings(ctx, sc.Tenant, p, v); err != nil {
					return nil, err
				}
			}
		default:
			return nil, domain.ErrMissing
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) apiTools(ctx context.Context, tenant string, p domain.StoredProvider, v Object, includeSettings bool) error {
	var operations []struct {
		Author, Summary string
		Operation       string `json:"operation_id"`
		Parameters      []Object
		Output          Object `json:"output_schema"`
	}
	if json.Unmarshal([]byte(p.API.Tools), &operations) != nil {
		return domain.ErrInvalid
	}
	tools := make([]Object, 0, len(operations))
	for _, op := range operations {
		name := cmp.Or(op.Operation, "default_tool")
		if op.Output == nil {
			op.Output = Object{}
		}
		tools = append(tools, Object{
			"author": op.Author, "name": name, "label": localized(name), "description": localized(op.Summary),
			"parameters": append([]Object{}, op.Parameters...), "labels": v["labels"], "output_schema": op.Output,
		})
	}
	v["tools"] = tools
	if !includeSettings {
		return nil
	}
	// Never return arbitrary fields such as the original OpenAPI document,
	// server URL, headers or keys no longer present in the credential form.
	secrets := []string{"api_key_value"}
	creds, err := s.Vault.Decrypt(ctx, tenant, p.API.Credentials, secrets)
	if err != nil {
		return err
	}
	display := domain.Credentials{}
	for _, key := range []string{"auth_type", "api_key_value", "api_key_header", "api_key_header_prefix", "api_key_query_param"} {
		if value, ok := creds[key].(string); ok {
			display[key] = value
		}
	}
	v["team_credentials"] = display.MaskTool(secrets)
	return nil
}

func (s *Service) mcpSettings(ctx context.Context, tenant string, p domain.StoredProvider, v Object) error {
	raw, err := json.Marshal(map[string]string{"url": p.MCP.URL})
	if err != nil {
		return err
	}
	creds, err := s.Vault.Decrypt(ctx, tenant, string(raw), []string{"url"})
	if err != nil {
		return err
	}
	plain, _ := creds["url"].(string)
	endpoint, err := url.Parse(plain)
	if err != nil || endpoint.Hostname() == "" || endpoint.Scheme != "http" && endpoint.Scheme != "https" {
		return domain.ErrCredentials
	}
	// The Console needs the origin. Queries and fragments can also contain
	// bearer tokens, so strip them even when the server uses a root path.
	masked := url.URL{Scheme: endpoint.Scheme, Host: endpoint.Host, Path: endpoint.Path}
	if masked.Path != "" && masked.Path != "/" {
		masked.Path, masked.RawPath = "/******", "/******"
	}
	if p.UploadedIcon {
		cfg := s.Auth.Config
		signed, err := (crypto.Preview{Secret: cfg.SecretKey}).URI("file", p.Icon, false, time.Now())
		if err != nil {
			return err
		}
		v["icon"] = strings.TrimRight(cmp.Or(os.Getenv("FILES_URL"), cfg.ConsoleAPIURL), "/") + signed
	}
	v["plugin_id"], v["plugin_unique_identifier"] = "", ""
	v["server_url"], v["updated_at"] = masked.String(), p.UpdatedAt
	v["identity_mode"], v["is_dynamic_registration"] = p.MCP.Mode, true
	v["configuration"] = Object{"timeout": p.MCP.Timeout, "sse_read_timeout": p.MCP.ReadTimeout}
	return nil
}
