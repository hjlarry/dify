package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type ToolSpec struct {
	Node       string        `json:"-"`
	Source     string        `json:"credential_source"`
	Provider   string        `json:"provider_type"`
	ID         string        `json:"provider_id"`
	Name       string        `json:"tool_name"`
	Credential string        `json:"credential_id"`
	Identifier string        `json:"plugin_unique_identifier"`
	Params     engine.Fields `json:"tool_parameters"`
	Config     engine.Fields `json:"tool_configurations"`
}

type ToolParameter struct {
	Type     string
	Multiple bool
	Required bool
	Default  any
}

type ToolBinding struct {
	Plugin      *provider.Dispatch `json:"-"`
	Declaration engine.Fields      `json:"-"`
	// A nil schema denotes a provider with dynamic parameters.
	Parameters map[string]ToolParameter
	Invoke     func(context.Context, engine.Fields, func(provider.ToolMessage) error) (engine.Usage, error)
}

type ToolRuntime struct {
	Resolve     func(context.Context, ToolSpec) (ToolBinding, error)
	Workflow    func(context.Context, engine.Invocation, ToolSpec, engine.Fields) (WorkflowSource, error)
	Depth       int
	Files       FileAccess
	ResolveFile func(context.Context, engine.Fields) (engine.File, error)
}

func toolSpec(in engine.Invocation) (ToolSpec, error) {
	var spec ToolSpec
	if err := in.Node.Decode(&spec); err != nil {
		return spec, err
	}
	spec.Node = in.Node.ID
	if spec.Source != "" && spec.Source != "workspace" && spec.Provider != "builtin" && spec.Provider != "plugin" {
		return spec, toolError("ToolParameterError", "Invalid tool credential source")
	}
	if spec.ID == "" || spec.Name == "" {
		return spec, toolError("ToolParameterError", "Tool provider and name are required")
	}
	return spec, nil
}

func toolError(kind, message string) error { return &engine.NodeError{Type: kind, Message: message} }

func Tool(rt ToolRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		spec, err := toolSpec(in)
		if err != nil {
			return engine.Result{}, err
		}
		if spec.Provider == "workflow" {
			return WorkflowTool(rt.Depth, rt.source)(ctx, in, emit)
		}
		info := engine.Fields{"provider_type": spec.Provider, "provider_id": spec.ID, "plugin_unique_identifier": spec.Identifier}
		out := engine.Result{Inputs: engine.Fields{}, Metadata: engine.Fields{"tool_info": info}}
		if rt.Resolve == nil {
			return out, toolError("ToolNodeError", "Tool provider unavailable")
		}
		binding, err := rt.Resolve(ctx, spec)
		if err != nil {
			return out, err
		}
		if binding.Invoke == nil {
			return out, toolError("ToolNodeError", "Tool runtime unavailable")
		}
		args, log, err := spec.values(in.Variables, binding.Parameters)
		if err != nil {
			return out, err
		}
		out.Inputs = log
		stream := newToolStream(ctx, in.Node.ID, rt, emit)
		usage, err := binding.Invoke(ctx, args, stream.accept)
		out.Usage = usage
		if err != nil {
			return out, err
		}
		return stream.finish(out)
	}
}

func (rt ToolRuntime) source(ctx context.Context, in engine.Invocation) (WorkflowSource, error) {
	spec, err := toolSpec(in)
	if err != nil {
		return WorkflowSource{}, err
	}
	if spec.Provider != "workflow" || rt.Workflow == nil {
		return WorkflowSource{}, errors.New("workflow tool unavailable")
	}
	args, logged, err := spec.values(in.Variables, nil)
	if err != nil {
		return WorkflowSource{}, err
	}
	src, err := rt.Workflow(ctx, in, spec, args)
	if err != nil {
		return WorkflowSource{}, err
	}
	src.LogInputs = logged
	return src, nil
}

func (rt ToolRuntime) Resume(ctx context.Context, in engine.Invocation, sourceID string) (engine.Subworkflow, error) {
	if in.Depth >= rt.Depth {
		return engine.Subworkflow{}, engine.ErrCheckpoint
	}
	src, err := rt.source(ctx, in)
	if err != nil {
		return engine.Subworkflow{}, err
	}
	if src.ID != sourceID {
		return engine.Subworkflow{}, engine.ErrCheckpoint
	}
	return WorkflowRequest(rt.Depth, in, src), nil
}

func (s ToolSpec) values(r engine.Reader, schema map[string]ToolParameter) (engine.Fields, engine.Fields, error) {
	config := engine.Fields{}
	maps.Copy(config, s.Config)
	maps.Copy(config, s.Params)
	params, log := engine.Fields{}, engine.Fields{}
	for _, k := range slices.Sorted(maps.Keys(config)) {
		raw := config[k]
		if raw == nil {
			continue
		}
		rule, known := schema[k]
		if schema != nil && !known {
			// Older saved nodes may retain a field removed from a new tool.
			params[k], log[k] = nil, nil
			continue
		}
		var actual, shown any
		obj, object := raw.(engine.Fields)
		kind, _ := obj["type"].(string)
		if object && kind != "" {
			raw = obj["value"]
			if raw == nil {
				continue
			}
		}
		switch kind {
		case "variable":
			path, ok := toolSelector(raw)
			if !ok {
				return nil, nil, toolError("ToolParameterError", "Variable tool input value must be a list of strings.")
			}
			v, found := r.Get(path)
			if !found {
				if !rule.Required {
					continue
				}
				return nil, nil, toolError("ToolParameterError", fmt.Sprintf("Variable ['%s'] does not exist", strings.Join(path, "', '")))
			}
			actual, shown = v.Raw(), v.Raw()
			if v.Sensitive() {
				shown = v.Log()
			}
		case "", "mixed", "constant":
			if text, ok := raw.(string); ok {
				parts := r.Render(text)
				actual, shown = parts.Text(), parts.Log()
			} else if kind == "mixed" {
				return nil, nil, toolError("ToolParameterError", "Mixed tool input must be a string")
			} else {
				actual, shown = raw, raw
			}
		default:
			return nil, nil, toolError("ToolParameterError", "Unknown tool input type")
		}
		if rule.Type == "secret-input" {
			shown = "********************"
		}
		actual, err := rule.cast(actual)
		if err != nil {
			return nil, nil, toolError("ToolParameterError", "Invalid value for parameter "+k)
		}
		params[k], log[k] = actual, shown
	}
	for _, name := range slices.Sorted(maps.Keys(schema)) {
		rule := schema[name]
		if v, exists := params[name]; exists && v != nil {
			continue
		}
		if rule.Default != nil {
			params[name] = rule.Default
			continue
		}
		if rule.Required {
			return nil, nil, toolError("ToolParameterError", "Missing required parameter "+name)
		}
	}
	return params, log, nil
}

func toolSelector(raw any) (engine.Selector, bool) {
	list, ok := raw.([]any)
	if !ok || len(list) < 2 {
		return nil, false
	}
	var path engine.Selector
	for _, item := range list {
		s, ok := item.(string)
		if !ok || s == "" {
			return nil, false
		}
		path = append(path, s)
	}
	return path, true
}

func toolJSON(text string) (any, error) {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var value any
	if !json.Valid([]byte(text)) || d.Decode(&value) != nil {
		return nil, toolError("ToolParameterError", "Invalid JSON tool parameter")
	}
	return value, nil
}
