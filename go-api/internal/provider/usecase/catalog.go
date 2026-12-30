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

func storedView(p domain.StoredProvider, kind string) Object {
	return Object{
		"id": p.ID, "author": p.Author, "name": p.Label, "type": kind,
		"label": localized(p.Label), "description": localized(p.Description), "icon": toolIcon(p.Icon), "icon_dark": "",
		"team_credentials": domain.Credentials{}, "is_team_authorization": true, "allow_delete": true,
		"labels": append([]string{}, p.Labels...), "plugin_id": nil, "plugin_unique_identifier": nil,
	}
}

// The provider picker only expands MCP servers. API and workflow entries
// omit their action schemas and never need to open stored API keys.
func (s *Service) StoredProviderSummaries(ctx context.Context, sc domain.Scope, kind string) ([]Object, error) {
	list, err := s.Store.StoredProviders(ctx, sc.Tenant, kind)
	if err != nil {
		return nil, err
	}
	out := make([]Object, 0, len(list))
	for _, p := range list {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if kind == "mcp" {
			v, err := s.mcpDetails(ctx, sc, p)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
			continue
		}
		v := storedView(p, kind)
		v["tools"] = []Object{}
		out = append(out, v)
	}
	return out, nil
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
		v := storedView(p, kind)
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
	plain, err := s.OpenTenantString(ctx, tenant, p.MCP.URL)
	if err != nil {
		return err
	}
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
		v["icon"], err = s.uploadedIcon(p.Icon)
		if err != nil {
			return err
		}
	}
	v["plugin_id"], v["plugin_unique_identifier"] = "", ""
	v["server_url"], v["updated_at"] = masked.String(), p.UpdatedAt
	v["identity_mode"], v["is_dynamic_registration"] = p.MCP.Mode, true
	v["configuration"] = Object{"timeout": p.MCP.Timeout, "sse_read_timeout": p.MCP.ReadTimeout}
	return nil
}

func (s *Service) uploadedIcon(id string) (string, error) {
	cfg := s.Auth.Config
	signed, err := (crypto.Preview{Secret: cfg.SecretKey}).URI("file", id, false, time.Now())
	if err != nil {
		return "", err
	}
	return strings.TrimRight(cmp.Or(os.Getenv("FILES_URL"), cfg.ConsoleAPIURL), "/") + signed, nil
}

const workspacePath = "/console/api/workspaces/current/"

func (s *Service) PluginIcon(tenant string, raw any) any {
	name, ok := raw.(string)
	if !ok || name == "" {
		return raw
	}
	return strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + workspacePath + "plugin/icon?tenant_id=" + url.QueryEscape(tenant) + "&filename=" + url.QueryEscape(name)
}

// ToolLogIcons resolves each catalog at most once per page. An uninstalled
// provider or an unavailable daemon must not hide the historical calls.
func (s *Service) ToolLogIcons(ctx context.Context, tenant string, refs []domain.ToolRef) (map[domain.ToolRef]any, error) {
	out := map[domain.ToolRef]any{}
	plugins := map[domain.ID][]domain.ToolRef{}
	var stored []domain.ToolRef
	for _, ref := range refs {
		if _, ok := out[ref]; ok || ref.ID == "" {
			continue
		}
		out[ref] = toolIcon("")
		switch ref.Kind {
		case "api", "workflow", "mcp":
			stored = append(stored, ref)
		case "builtin", "plugin":
			if ref.Kind == "builtin" && domain.IsBundled(ref.ID) {
				out[ref] = strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + workspacePath + "tool-provider/builtin/" + ref.ID + "/icon"
			} else if id, err := domain.ToolID(ref.ID); err == nil {
				plugins[id] = append(plugins[id], ref)
			}
		default:
			out[ref] = ""
		}
	}
	if len(stored) > 0 {
		icons, err := s.Store.LogToolIcons(ctx, tenant, stored)
		if err != nil {
			return nil, err
		}
		for ref, icon := range icons {
			if icon.Uploaded {
				if link, err := s.uploadedIcon(icon.Value); err == nil {
					out[ref] = link
				}
			} else {
				out[ref] = toolIcon(icon.Value)
			}
		}
	}
	if len(plugins) > 0 && s.Daemon != nil {
		providers, err := s.Daemon.ToolProviders(ctx, tenant)
		if err == nil {
			for _, p := range providers {
				ident, _ := p.Declaration["identity"].(Object)
				for _, ref := range plugins[p.ID] {
					if icon := s.PluginIcon(tenant, ident["icon"]); icon != nil && icon != "" {
						out[ref] = icon
					}
				}
			}
		}
	}
	return out, ctx.Err()
}
