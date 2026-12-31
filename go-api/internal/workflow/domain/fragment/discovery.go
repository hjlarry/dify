package fragment

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/cases"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

func (s *Session) ListModels(providers []Object, query string, offset int) Object {
	fold := cases.Fold()
	filter := fold.String(strings.TrimSpace(query))
	matches := []Object{}
	for _, p := range providers {
		id := text(p["provider"])
		for _, item := range provider.ToolObjects(p["models"]) {
			name := text(item["model"])
			if name == "" || id == "" || item["status"] != "active" || item["deprecated"] == true {
				continue
			}
			if mode, ok := obj(item["model_properties"])["mode"]; ok && mode != "chat" {
				continue
			}
			if !strings.Contains(fold.String(id+"/"+name), filter) {
				continue
			}
			features := item["features"]
			if features == nil {
				features = []string{}
			}
			matches = append(matches, Object{"provider": id, "name": name, "mode": "chat", "features": features})
		}
	}
	page := Paginate("models", matches, offset, 30)
	for _, m := range page["models"].([]Object) {
		s.Resolver.Models[Model{text(m["provider"]), text(m["name"])}] = true
	}
	return page
}

var marketQuery = regexp.MustCompile(`^[\pL\pN_ ./+-]{1,64}$`)

func ValidMarketQuery(value string) bool { return marketQuery.MatchString(value) }

func (s *Session) DiscoverPackages(packages []Dependency) Object {
	matches := []Object{}
	for _, pkg := range packages {
		i := slices.IndexFunc(s.Resolver.Packages, func(existing Dependency) bool { return existing.Plugin == pkg.Plugin })
		if i < 0 {
			s.Resolver.Packages = append(s.Resolver.Packages, pkg)
		} else {
			s.Resolver.Packages[i] = pkg
		}
		tools := []Object{}
		for _, tool := range pkg.Tools[:min(len(pkg.Tools), 20)] {
			inputs := []Object{}
			for _, p := range tool.Parameters {
				if p.Form == "llm" && p.Type != "secret-input" {
					inputs = append(inputs, Object{"name": p.Name, "type": p.Type})
				}
			}
			tools = append(tools, Object{"name": tool.Name, "inputs": inputs})
		}
		matches = append(matches, Object{"plugin_id": pkg.Plugin, "provider": pkg.Provider, "tools": tools})
	}
	return Object{"matches": matches}
}

func (s *Session) ToolSettings(op Operation, installed func() []provider.AuthoringTool) (Object, error) {
	for _, pkg := range s.Resolver.Packages {
		if pkg.Provider != op.Provider {
			continue
		}
		for _, tool := range pkg.Tools {
			if tool.Name != op.Tool {
				continue
			}
			params := make([]Object, 0, len(tool.Parameters))
			for _, p := range tool.Parameters {
				params = append(params, Object{"name": p.Name, "type": p.Type, "form": p.Form, "default": p.Default})
			}
			return toolSettings(op, provider.AuthoringTool{Kind: "builtin", Plugin: pkg.Plugin, Identifier: pkg.Identifier, Label: tool.Name, Parameters: params, Output: tool.Output}), nil
		}
		return nil, errtext.New("Unknown tool identity. Use search_tools first.")
	}
	t := generation.FindInstalled(installed(), op.Provider, op.Tool)
	if t == nil {
		return nil, errtext.New("Unknown tool identity. Use search_tools first.")
	}
	return toolSettings(op, *t), nil
}

func toolSettings(op Operation, t provider.AuthoringTool) Object {
	values, settings := Object{}, Object{}
	params := []any{}
	for _, param := range t.Parameters {
		name := text(param["name"])
		if name == "" {
			continue
		}
		if param["type"] == "secret-input" {
			param = maps.Clone(param)
			delete(param, "default")
		} else {
			switch param["form"] {
			case "llm":
				values[name] = nil
			case "form":
				if param["default"] != nil {
					settings[name] = Object{"type": "constant", "value": param["default"]}
				}
			}
		}
		params = append(params, param)
	}
	output := t.Output
	if output == nil {
		output = Object{}
	}
	return Object{"provider_id": op.Provider, "provider_name": op.Provider, "provider_type": t.Kind, "plugin_id": t.Plugin,
		"plugin_unique_identifier": t.Identifier, "tool_name": op.Tool, "tool_label": t.Label, "tool_node_version": "2",
		"tool_parameters": values, "tool_configurations": settings, "paramSchemas": params, "output_schema": output}
}
