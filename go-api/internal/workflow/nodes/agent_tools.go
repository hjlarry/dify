package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func strategySupportsMCP(version string) bool {
	var a, b, c int
	n, _ := fmt.Sscanf(version, "%d.%d.%d", &a, &b, &c)
	return n == 3 && (a > 0 || b > 0 || c > 1)
}

func (rt AgentRuntime) agentTools(ctx context.Context, in engine.Invocation, raw any, req *provider.AgentRequest, log engine.Fields, key string) ([]any, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, engine.ErrType
	}
	shown, _ := log[key].([]any)
	tools, logs := []any{}, []any{}
	for i, item := range list {
		obj, ok := item.(engine.Fields)
		if !ok {
			return nil, engine.ErrType
		}
		if obj["enabled"] != true {
			continue
		}
		kind, _ := obj["type"].(string)
		if kind == "" {
			kind = "builtin"
		}
		if kind == "mcp" && !strategySupportsMCP(req.Strategy.MetaVersion) {
			continue
		}
		var spec ToolSpec
		spec.Provider = kind
		spec.ID, _ = obj["provider_name"].(string)
		spec.Name, _ = obj["tool_name"].(string)
		spec.Identifier, _ = obj["plugin_unique_identifier"].(string)
		spec.Credential, _ = obj["credential_id"].(string)
		if spec.Name == "" || spec.ID == "" || rt.Tools.Resolve == nil {
			return nil, provider.ErrInvalid
		}
		binding, err := rt.Tools.Resolve(ctx, spec)
		if err != nil {
			return nil, err
		}
		display := engine.Fields{}
		if i < len(shown) {
			display, _ = shown[i].(engine.Fields)
		}
		runtime, manual, logValues, err := agentToolValues(in.Variables, binding, obj, display)
		if err != nil {
			return nil, err
		}
		description, _ := obj["extra"].(engine.Fields)
		tool, err := agentToolDeclaration(spec, binding, manual, description)
		if err != nil {
			return nil, err
		}
		tool["runtime_parameters"] = runtime
		tool["provider_type"] = spec.Provider
		tool["credential_id"] = nil
		if spec.Credential != "" {
			if spec.Provider != "builtin" && spec.Provider != "plugin" {
				return nil, provider.ErrCredentials
			}
			id, _ := tool["identity"].(engine.Fields)["provider"].(string)
			if previous := req.ToolCredentials[id]; previous != "" && previous != spec.Credential {
				return nil, provider.ErrCredentials
			}
			req.ToolCredentials[id] = spec.Credential
			tool["credential_id"] = spec.Credential
		}
		tools = append(tools, tool)
		logs = append(logs, engine.Fields{"type": kind, "provider_name": spec.ID, "tool_name": spec.Name, "parameters": logValues, "enabled": true})
	}
	log[key] = logs
	return tools, nil
}

func agentToolValues(r engine.Reader, binding ToolBinding, obj, display engine.Fields) (engine.Fields, map[string]bool, engine.Fields, error) {
	values, log := engine.Fields{}, engine.Fields{}
	manual := map[string]bool{}
	for _, key := range []string{"parameters", "settings"} {
		params, _ := obj[key].(engine.Fields)
		shown, _ := display[key].(engine.Fields)
		for name, x := range params {
			rule, known := binding.Parameters[name]
			if !known && binding.Parameters != nil {
				continue
			}
			actual, visible := x, shown[name]
			if field, ok := x.(engine.Fields); ok {
				public, _ := shown[name].(engine.Fields)
				actual, visible = field["value"], public["value"]
				if key == "parameters" {
					if field["auto"] != json.Number("0") && field["auto"] != int64(0) && field["auto"] != float64(0) {
						continue
					}
					arg, _ := actual.(engine.Fields)
					logArg, _ := visible.(engine.Fields)
					actual, visible = arg["value"], logArg["value"]
					if arg["type"] == "variable" {
						var err error
						actual, visible, err = agentValue(r, "variable", actual)
						if err != nil {
							return nil, nil, nil, err
						}
					}
				}
			}
			if actual == nil {
				continue
			}
			value, err := rule.cast(actual)
			if err != nil {
				return nil, nil, nil, err
			}
			if key == "parameters" {
				manual[name] = true
			}
			values[name], err = PluginParameter(value)
			if err != nil {
				return nil, nil, nil, err
			}
			if rule.Type == "secret-input" || key == "settings" {
				visible = "[REDACTED]"
			}
			log[name] = visible
		}
	}
	return values, manual, log, nil
}

// Reconstruct model-visible tools from the resolved declaration. The saved
// editor's schemas and any embedded credential material are untrusted.
func agentToolDeclaration(spec ToolSpec, binding ToolBinding, manual map[string]bool, extra engine.Fields) (engine.Fields, error) {
	decl := binding.Declaration
	id := spec.ID
	if spec.Provider == "builtin" || spec.Provider == "plugin" {
		p, err := provider.ToolID(spec.ID)
		if err != nil {
			return nil, err
		}
		id = p.String()
	}
	identity, _ := decl["identity"].(engine.Fields)
	identity = maps.Clone(identity)
	if identity == nil {
		identity = engine.Fields{"author": "Dify", "label": engine.Fields{"en_US": spec.Name}}
	}
	identity["provider"], identity["name"] = id, spec.Name
	description, _ := decl["description"].(engine.Fields)
	description = maps.Clone(description)
	if description == nil {
		description = engine.Fields{"human": engine.Fields{"en_US": spec.Name}, "llm": spec.Name}
	}
	if text, _ := extra["description"].(string); text != "" {
		description["llm"] = text
	}
	var params []any
	seen := map[string]bool{}
	add := func(p engine.Fields) {
		k, _ := p["name"].(string)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		param := maps.Clone(p)
		if manual[k] {
			param["form"] = "form"
		}
		params = append(params, param)
	}
	actual, _ := decl["parameters"].([]any)
	for _, f := range actual {
		p, _ := f.(engine.Fields)
		add(p)
	}
	for _, k := range slices.Sorted(maps.Keys(binding.Parameters)) {
		p := binding.Parameters[k]
		add(engine.Fields{"name": k, "type": p.Type, "required": p.Required, "default": p.Default, "form": "llm", "label": engine.Fields{"en_US": k}, "llm_description": k})
	}
	return engine.Fields{"identity": identity, "description": description, "parameters": append([]any{}, params...), "output_schema": decl["output_schema"]}, nil
}
