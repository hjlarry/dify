package nodes

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// NativeTool binds the presentation sent to dify-agent to the same
// operation and fixed arguments used by API-routed calls.
type NativeTool struct {
	Config  engine.Fields `json:"-"`
	Labels  engine.Fields
	Plugin  bool
	binding ToolBinding
	fixed   engine.Fields
	visible map[string]ToolParameter
}

func NativeSpec(t domain.AgentTool) ToolSpec {
	return ToolSpec{Provider: t.Provider, ID: t.ID, Name: t.Name, Credential: t.Credential, Params: t.Parameters}
}

func PrepareNativeTool(ctx context.Context, t domain.AgentTool, binding ToolBinding, decrypt func(context.Context, string) (string, error)) (NativeTool, error) {
	var out NativeTool
	if t.ID == "" || t.Name == "" || binding.Invoke == nil {
		return out, provider.ErrMissing
	}
	out.Plugin = t.Provider == "plugin" || t.Provider == "builtin" && strings.Count(t.ID, "/") == 2
	out.binding = binding
	out.fixed = engine.Fields{}
	out.visible = map[string]ToolParameter{}
	manual := map[string]bool{}
	for k := range t.Parameters {
		if _, ok := binding.Parameters[k]; !ok {
			return out, provider.ErrInvalid
		}
		manual[k] = true
	}
	decl, err := agentToolDeclaration(NativeSpec(t), binding, manual, nil)
	if err != nil {
		return out, err
	}
	identity, _ := decl["identity"].(engine.Fields)
	out.Labels, _ = identity["label"].(engine.Fields)
	description := t.Description
	if description == "" {
		m, _ := decl["description"].(engine.Fields)
		description, _ = m["llm"].(string)
	}
	properties, runtime := engine.Fields{}, engine.Fields{}
	required := []string{}
	parameters := []engine.Fields{}
	for _, raw := range decl["parameters"].([]any) {
		source := raw.(engine.Fields)
		parameter := engine.Fields{}
		for _, key := range []string{"name", "form", "default", "options", "llm_description", "input_schema"} {
			if v, ok := source[key]; ok {
				parameter[key] = v
			}
		}
		name := parameter["name"].(string)
		rule := binding.Parameters[name]
		parameter["type"], parameter["required"], parameter["multiple"] = rule.Type, rule.Required, rule.Multiple
		switch rule.Type {
		case "integer", "float":
			parameter["type"] = "number"
		case "system_files":
			parameter["type"] = "system-files"
		case "":
			parameter["type"] = "any"
		}
		if parameter["options"] == nil {
			delete(parameter, "options")
		}
		switch parameter["form"] {
		case "form", "schema":
			v := t.Parameters[name]
			if v == nil {
				v = rule.Default
			}
			if v == nil {
				if rule.Required {
					return out, provider.ErrInvalid
				}
			} else {
				if rule.Type == "secret-input" && v != "" {
					text, ok := v.(string)
					if !ok || decrypt == nil {
						return out, provider.ErrCredentials
					}
					v, err = decrypt(ctx, text)
					if err != nil {
						return out, err
					}
				}
				v, err = rule.cast(v)
				if err != nil {
					return out, provider.ErrInvalid
				}
				out.fixed[name] = v
				if !out.Plugin && rule.Type == "secret-input" {
					continue
				}
				runtime[name] = v
			}
		case "llm":
			if rule.Type == "secret-input" {
				return out, provider.ErrInvalid
			}
			out.visible[name] = rule
			properties[name] = nativeSchema(parameter, rule)
			if rule.Required {
				required = append(required, name)
			}
		default:
			return out, provider.ErrInvalid
		}
		if rule.Type == "secret-input" {
			delete(parameter, "default")
		}
		parameters = append(parameters, parameter)
	}
	config := engine.Fields{"tool_name": t.Name, "name": t.Name, "description": description, "parameters": parameters, "runtime_parameters": runtime,
		"parameters_json_schema": engine.Fields{"type": "object", "properties": properties, "required": required}}
	if t.Maximum != nil {
		config["max_calls_per_run"] = *t.Maximum
	}
	if out.Plugin {
		p := binding.Plugin
		id, err := provider.ToolID(t.ID)
		if p == nil || err != nil || p.ID != id || p.Identifier == "" || id.Check(p.Identifier) != nil || p.CredentialType != t.Kind {
			return out, provider.ErrCredentials
		}
		values := engine.Fields{}
		for k, v := range p.Credentials {
			switch v.(type) {
			case string, int, int64, float64, bool, json.Number, nil:
				values[k] = v
			default:
				return out, provider.ErrCredentials
			}
		}
		maps.Copy(config, engine.Fields{"plugin_id": id.Plugin, "plugin_unique_identifier": p.Identifier, "provider": id.Name, "credentials": values, "credential_type": p.CredentialType})
	} else {
		config["provider_id"], config["provider_type"], config["credential_id"] = t.ID, t.Provider, optionalAgentString(t.Credential)
	}
	out.Config = config
	return out, nil
}

func nativeSchema(p engine.Fields, rule ToolParameter) engine.Fields {
	switch rule.Type {
	case "file", "files", "system-files", "system_files":
		file := engine.Fields{"anyOf": []engine.Fields{
			{"type": "string", "minLength": 1},
			{"type": "object", "additionalProperties": false, "required": []string{"transfer_method", "url"}, "properties": engine.Fields{"transfer_method": engine.Fields{"type": "string", "enum": []string{"remote_url"}}, "url": engine.Fields{"type": "string", "minLength": 1}}},
			{"type": "object", "additionalProperties": false, "required": []string{"transfer_method", "reference"}, "properties": engine.Fields{"transfer_method": engine.Fields{"type": "string", "enum": []string{"local_file", "tool_file", "datasource_file"}}, "reference": engine.Fields{"type": "string", "minLength": 1}}},
		}}
		if rule.Type == "file" {
			return file
		}
		return engine.Fields{"type": "array", "items": file}
	default:
		return agentParameterSchema(p, rule.Type)
	}
}

// Function reconstructs arguments from admitted inputs. The model cannot
// insert or override hidden values, including through the runtime payload.
func (t NativeTool) Function(rt ToolRuntime) AgentFunction {
	return AgentFunction{Labels: t.Labels, Invoke: func(ctx context.Context, raw any, send func(provider.ToolMessage) error) (engine.Usage, error) {
		var empty engine.Usage
		args, ok := raw.(engine.Fields)
		if !ok || t.binding.Invoke == nil || send == nil {
			return empty, provider.ErrInvalid
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		for k := range args {
			if _, ok := t.visible[k]; !ok {
				return empty, provider.ErrInvalid
			}
		}
		values := maps.Clone(t.fixed)
		for k, p := range t.visible {
			val, present := args[k]
			if !present {
				val = p.Default
			}
			if val == nil {
				if p.Required {
					return empty, provider.ErrInvalid
				}
				if present {
					values[k] = nil
				}
				continue
			}
			val, err := rt.toolArgument(ctx, p, val)
			if err != nil {
				return empty, provider.ErrInvalid
			}
			values[k] = val
		}
		return t.binding.Invoke(ctx, values, send)
	}}
}

func (rt ToolRuntime) toolArgument(ctx context.Context, p ToolParameter, value any) (any, error) {
	switch p.Type {
	case "file", "files", "system-files", "system_files":
		return resolveToolFiles(ctx, rt, p.Type, value)
	default:
		return p.cast(value)
	}
}

func resolveToolFiles(ctx context.Context, rt ToolRuntime, kind string, value any) (any, error) {
	if rt.ResolveFile == nil {
		return nil, provider.ErrInvalid
	}
	args, ok := value.([]any)
	if !ok {
		args = []any{value}
	}
	if kind == "file" && len(args) != 1 || len(args) > 100 {
		return nil, provider.ErrInvalid
	}
	files := make([]any, 0, len(args))
	for _, raw := range args {
		item, _ := raw.(engine.Fields)
		if link, ok := raw.(string); ok {
			item = engine.Fields{"transfer_method": "remote_url", "url": link}
		}
		method, _ := item["transfer_method"].(string)
		ref := engine.Fields{"transfer_method": method}
		switch method {
		case "remote_url":
			link, _ := item["url"].(string)
			if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
				return nil, provider.ErrInvalid
			}
			ref["url"] = link
		case "tool_file", "local_file", "datasource_file":
			reference, _ := item["reference"].(string)
			id := (engine.File{Reference: reference}).RelatedID()
			if reference == "" || reference != engine.FileReference(id) {
				return nil, provider.ErrInvalid
			}
			ref["reference"] = reference
		default:
			return nil, provider.ErrInvalid
		}
		f, err := rt.ResolveFile(ctx, ref)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	if kind == "file" {
		return files[0], nil
	}
	return files, nil
}
