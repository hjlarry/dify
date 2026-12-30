package generation

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type toolSource struct {
	id   string
	tool *Tool
}

func (b Builder) toolContext(id string) (string, string) {
	if len(b.sources) == 0 {
		return "", ""
	}
	seen := b.producers.ancestors(strings.TrimSpace(id))
	var api, other []toolSource
	for _, src := range b.sources {
		if !seen[src.id] {
			continue
		}
		if src.tool.Kind == "api" {
			api = append(api, src)
		} else {
			other = append(other, src)
		}
	}
	return toolSection(api, true), toolSection(other, false)
}

func bodyTransport(c provider.ResponseContracts) string {
	if c.State == "declared" && len(c.Schemas) == 1 {
		switch c.Schemas[0].Schema["type"] {
		case "object":
			return "json"
		case "array", "string", "number", "integer", "boolean", "null":
			return "text"
		}
	}
	return "unverified"
}

func (src toolSource) output(oversized bool) any {
	t := src.tool
	if t.Kind == "api" {
		c := t.Responses
		if c.State == "" {
			c = provider.ResponseContracts{State: "absent", Schemas: []provider.ResponseSchema{}}
		}
		if oversized {
			c = provider.ResponseContracts{State: "oversized", Schemas: []provider.ResponseSchema{}}
		}
		return struct {
			ID        string                     `json:"node_id"`
			Provider  string                     `json:"provider_id"`
			Tool      string                     `json:"tool_name"`
			Label     string                     `json:"tool_label"`
			Roots     json.RawMessage            `json:"output_roots"`
			Contracts provider.ResponseContracts `json:"response_contracts"`
			Transport string                     `json:"response_body_transport"`
		}{src.id, t.Provider, t.Name, t.Label, json.RawMessage(`{"text":"string","files":"array[file]","json":"array[object]"}`), c, bodyTransport(c)}
	}
	state, schema := "declared", t.Output
	if len(schema) == 0 {
		state, schema = "absent", Object{}
	}
	if oversized {
		state, schema = "oversized", Object{}
	}
	return struct {
		ID         string          `json:"node_id"`
		Provider   string          `json:"provider_id"`
		Identifier string          `json:"plugin_unique_identifier"`
		Tool       string          `json:"tool_name"`
		Roots      json.RawMessage `json:"output_roots"`
		State      string          `json:"output_schema_state"`
		Schema     Object          `json:"output_schema"`
	}{src.id, t.Provider, t.Identifier, t.Name, json.RawMessage(`{"text":"string","files":"array[file]","json":"array"}`), state, schema}
}

// Keep independent budgets for the API and plugin channels. An oversized
// schema can be omitted without losing the producer's native output roots.
func toolSection(selected []toolSource, api bool) string {
	if len(selected) == 0 {
		return ""
	}
	heading, rules, omitted := "# Upstream plugin output contracts and native Tool message channels", toolChannels, "omitted_upstream_tool_nodes"
	if api {
		heading, rules, omitted = "# Native API output contracts", apiGuidance, "omitted_upstream_api_nodes"
	}
	payload := func(items []any) string {
		return fmt.Sprintf(`{"tools":%s,"%s":%d}`, compact(items), omitted, len(selected)-len(items))
	}
	items := make([]any, 0, 8)
	for _, source := range selected[:min(len(selected), 8)] {
		for _, oversized := range []bool{false, true} {
			candidate := append(items, source.output(oversized))
			data := payload(candidate)
			if !api || oversized {
				data, _ = pyjson.Ordered(data, "")
			}
			if len(data)+len(rules)+100 <= 16000 {
				items = candidate
				break
			}
		}
	}
	return heading + "\n\n" + payload(items) + "\n\n" + rules + "\n\n"
}
