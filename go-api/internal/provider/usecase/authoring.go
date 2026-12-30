package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// AuthoringTools is read-only. It never instantiates a remote MCP
// connection, fetches an API schema or tests workspace credentials.
// Missing plugin inventory must not hide bundled or cached actions.
func (s *Service) AuthoringTools(ctx context.Context, tenant string) []domain.AuthoringTool {
	var tools []domain.AuthoringTool
	for _, name := range domain.BundledNames() {
		if s.ShowBuiltin(name) {
			p, _ := domain.BundledProvider(name)
			tools = append(tools, builtinAuthoringTools(p)...)
		}
	}
	if plugins, err := s.Daemon.ToolProviders(ctx, tenant); err == nil {
		for _, p := range plugins {
			if s.ShowBuiltin(p.ID.String()) {
				tools = append(tools, builtinAuthoringTools(p)...)
			}
		}
	}
	if list, err := s.Store.PublicToolDeclarations(ctx, tenant); err == nil {
		for _, p := range list {
			tools = append(tools, nativeAuthoringTools(p)...)
		}
	}
	slices.SortStableFunc(tools, func(a, b domain.AuthoringTool) int {
		return cmp.Or(strings.Compare(a.Provider, b.Provider), strings.Compare(a.Name, b.Name))
	})
	return tools
}

func authoringLabel(raw any) string {
	v, _ := raw.(Object)
	en, _ := v["en_US"].(string)
	zh, _ := v["zh_Hans"].(string)
	return cmp.Or(en, zh)
}

func builtinAuthoringTools(p domain.ToolProvider) []domain.AuthoringTool {
	id := p.ID.Name
	if p.ID.Plugin != "" {
		id = p.ID.String()
	}
	meta, _ := p.Declaration["identity"].(Object)
	base := domain.AuthoringTool{Kind: "builtin", Provider: id, Plugin: p.ID.Plugin, Identifier: p.Identifier,
		ProviderLabel: authoringLabel(meta["label"]), ProviderDescription: authoringLabel(meta["description"]),
		NeedsCredentials: len(p.Schema("api-key"))+len(p.Schema("oauth2")) > 0}
	if tags, ok := meta["tags"].([]any); ok {
		for _, tag := range tags {
			if s, ok := tag.(string); ok {
				base.Tags = append(base.Tags, s)
			}
		}
	}
	var tools []domain.AuthoringTool
	for _, item := range domain.ToolObjects(p.Declaration["tools"]) {
		t := base
		identity, _ := item["identity"].(Object)
		t.Name, _ = identity["name"].(string)
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		t.Label = authoringLabel(identity["label"])
		desc, _ := item["description"].(Object)
		t.Description, _ = desc["llm"].(string)
		t.Parameters = domain.ToolObjects(item["parameters"])
		t.Output, _ = item["output_schema"].(Object)
		tools = append(tools, t)
	}
	return tools
}

func nativeAuthoringTools(p domain.ToolDeclarations) []domain.AuthoringTool {
	var list []json.RawMessage
	if strings.TrimSpace(p.Provider) == "" || json.Unmarshal([]byte(p.Actions), &list) != nil {
		return nil
	}
	var tools []domain.AuthoringTool
	for _, raw := range list {
		t := domain.AuthoringTool{Kind: p.Kind, Provider: p.Provider, ProviderLabel: p.Label, ProviderDescription: p.Description, NeedsCredentials: true}
		switch p.Kind {
		case "api":
			var op struct {
				Operation      string `json:"operation_id"`
				Summary        string
				URL            *string `json:"server_url"`
				Method, Author *string
				Parameters     []Object
				OpenAPI        Object
			}
			if json.Unmarshal(raw, &op) != nil || op.Method == nil || op.URL == nil || op.Author == nil || op.OpenAPI == nil {
				continue
			}
			t.Name = cmp.Or(op.Operation, "default_tool")
			t.Label = t.Name
			t.Parameters = op.Parameters
			t.Responses = domain.ActionResponses(op.OpenAPI)
			t.Description = strings.TrimSpace(op.Summary)
			extra, _ := op.OpenAPI["description"].(string)
			if extra = strings.TrimSpace(extra); extra != "" && extra != t.Description {
				if t.Description != "" {
					t.Description += " — "
				}
				t.Description += extra
			}
		case "mcp":
			var m mcpDeclaration
			if json.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.Name) == "" || m.InputSchema.Type != "object" {
				continue
			}
			var decl struct{ InputSchema json.RawMessage }
			if json.Unmarshal(raw, &decl) != nil {
				continue
			}
			t.Input = decl.InputSchema
			t.Parameters = m.parameters()
			t.Output = m.OutputSchema
			t.Name, t.Label, t.Description = m.Name, cmp.Or(m.Title, m.Name), m.Description
			t.CachedAuth = p.Authed
		default:
			continue
		}
		tools = append(tools, t)
	}
	return tools
}
