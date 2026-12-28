package nodes

import (
	"context"
	"maps"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// AgentFunction exposes a model declaration and a bound call. Configured
// form values and decrypted credentials never enter the model declaration.
type AgentFunction struct {
	Prompt, Labels engine.Fields
	Invoke         func(context.Context, any, func(provider.ToolMessage) error) (engine.Usage, error) `json:"-"`
}

func agentParameterSchema(p engine.Fields, kind string) engine.Fields {
	input, _ := p["input_schema"].(engine.Fields)
	schema := maps.Clone(input)
	if schema == nil {
		normal := kind
		switch kind {
		case "integer", "number", "boolean", "array", "object":
		default:
			normal = "string"
		}
		schema = engine.Fields{"type": normal}
	}
	if kind == "select" {
		options, _ := p["options"].([]any)
		var values []any
		for _, raw := range options {
			opt, _ := raw.(engine.Fields)
			if v, ok := opt["value"]; ok {
				values = append(values, v)
			}
		}
		if len(values) > 0 {
			schema["enum"] = values
		}
	}
	if p["multiple"] == true && (kind == "select" || kind == "dynamic-select") {
		schema = engine.Fields{"type": "array", "items": schema}
	}
	if _, ok := schema["description"]; !ok {
		schema["description"], _ = p["llm_description"].(string)
	}
	return schema
}

func BindAgentFunction(ctx context.Context, spec ToolSpec, binding ToolBinding, decrypt func(context.Context, string) (string, error)) (AgentFunction, error) {
	var f AgentFunction
	if binding.Invoke == nil || spec.ID == "" || spec.Name == "" {
		return f, provider.ErrInvalid
	}
	declaration, err := agentToolDeclaration(spec, binding, nil, nil)
	if err != nil {
		return f, err
	}
	identity, _ := declaration["identity"].(engine.Fields)
	f.Labels, _ = identity["label"].(engine.Fields)
	description, _ := declaration["description"].(engine.Fields)
	text, _ := description["llm"].(string)
	if text == "" {
		text = spec.Name
	}
	fixed, properties := engine.Fields{}, engine.Fields{}
	required := []string{}
	params, _ := declaration["parameters"].([]any)
	for _, raw := range params {
		p, _ := raw.(engine.Fields)
		name, _ := p["name"].(string)
		rule := binding.Parameters[name]
		switch rule.Type {
		case "file", "files", "system_files":
			if rule.Required {
				return f, provider.ErrInvalid
			}
			continue
		}
		switch p["form"] {
		case "form":
			value := spec.Params[name]
			if value == nil {
				value = rule.Default
			}
			if value == nil {
				if rule.Required {
					return f, provider.ErrInvalid
				}
				continue
			}
			if rule.Type == "secret-input" && value != "" {
				ciphertext, ok := value.(string)
				if !ok || decrypt == nil {
					return f, provider.ErrCredentials
				}
				value, err = decrypt(ctx, ciphertext)
				if err != nil {
					return f, err
				}
			}
			fixed[name], err = rule.cast(value)
			if err != nil {
				return f, provider.ErrInvalid
			}
		case "llm":
			if rule.Type == "secret-input" {
				return f, provider.ErrInvalid
			}
			properties[name] = agentParameterSchema(p, rule.Type)
			if rule.Required {
				required = append(required, name)
			}
		}
	}
	f.Prompt = engine.Fields{"name": spec.Name, "description": text, "parameters": engine.Fields{"type": "object", "properties": properties, "required": required}}
	f.Invoke = func(ctx context.Context, raw any, emit func(provider.ToolMessage) error) (engine.Usage, error) {
		if err := ctx.Err(); err != nil {
			return engine.Usage{}, err
		}
		args, ok := raw.(engine.Fields)
		if s, isString := raw.(string); isString && len(properties) == 1 {
			for k := range properties {
				args = engine.Fields{k: s}
			}
			ok = true
		}
		if !ok || emit == nil {
			return engine.Usage{}, provider.ErrInvalid
		}
		values := maps.Clone(fixed)
		for k, v := range args {
			if _, visible := properties[k]; !visible {
				return engine.Usage{}, provider.ErrInvalid
			}
			value, err := binding.Parameters[k].cast(v)
			if err != nil {
				return engine.Usage{}, provider.ErrInvalid
			}
			values[k] = value
		}
		for _, k := range required {
			if values[k] == nil {
				return engine.Usage{}, provider.ErrInvalid
			}
		}
		return binding.Invoke(ctx, values, emit)
	}
	return f, nil
}
