package usecase

import (
	"context"
	"errors"
	"maps"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type BuiltinResolver interface {
	ResolveTool(context.Context, provider.Scope, provider.ID, string, string) (provider.ToolRequest, error)
}
type ToolClient interface {
	ToolParameters(context.Context, provider.ToolRequest) ([]provider.Object, error)
	InvokeTool(context.Context, provider.ToolRequest, func(provider.ToolMessage) error) error
}

type BuiltinTools struct {
	Owner    domain.RunOwner
	Message  string
	Resolver BuiltinResolver
	Client   ToolClient
	Source   func(context.Context, nodes.ToolSpec) (provider.ToolRequest, func(context.Context) error, error)
}

func (t BuiltinTools) Resolve(ctx context.Context, spec nodes.ToolSpec) (nodes.ToolBinding, error) {
	var binding nodes.ToolBinding
	if !t.Owner.CanInvokeTool(t.Message) || t.Resolver == nil || t.Client == nil || spec.Provider != "builtin" && spec.Provider != "plugin" {
		return binding, provider.ErrInvalid
	}
	id, err := provider.ToolID(spec.ID)
	if err != nil {
		return binding, err
	}
	var req provider.ToolRequest
	var permit func(context.Context) error
	switch spec.Source {
	case "", "workspace":
		req, err = t.Resolver.ResolveTool(ctx, ProviderScope(t.Owner), id, spec.Name, spec.Credential)
	case "reuse_node", "end_user":
		if t.Source == nil || spec.Node == "" {
			return binding, provider.ErrCredentialMissing
		}
		req, permit, err = t.Source(ctx, spec)
	default:
		return binding, provider.ErrInvalid
	}
	if err != nil {
		return binding, err
	}
	if req.Tenant != t.Owner.Tenant || req.ID != id || req.Tool != spec.Name || req.ID.Check(req.Identifier) != nil {
		return binding, provider.ErrPluginIdentity
	}
	req.User, req.App, req.Conversation, req.Message = t.Owner.User, t.Owner.App, t.Owner.Conversation, t.Message
	var dynamic []provider.Object
	if req.Declaration["has_runtime_parameters"] == true {
		dynamic, err = t.Client.ToolParameters(ctx, req)
		if err != nil {
			return binding, err
		}
	}
	binding, err = DeclaredTool(req.Declaration, dynamic)
	if err != nil {
		return binding, err
	}
	binding.Plugin = &req.Dispatch
	binding.Invoke = func(ctx context.Context, params engine.Fields, emit func(provider.ToolMessage) error) (engine.Usage, error) {
		call := req
		call.Parameters = engine.Fields{}
		for name, v := range params {
			value, err := nodes.PluginParameter(v)
			if err != nil {
				return engine.Usage{}, err
			}
			call.Parameters[name] = value
		}
		if permit != nil {
			if err := permit(ctx); err != nil {
				return engine.Usage{}, err
			}
		}
		received := false
		err := t.Client.InvokeTool(ctx, call, func(m provider.ToolMessage) error {
			received = true
			return emit(m)
		})
		if ctx.Err() != nil {
			return engine.Usage{}, ctx.Err()
		}
		if err != nil && (received || errors.Is(err, provider.ErrDaemon) || errors.Is(err, provider.ErrProtocol)) {
			return engine.Usage{}, &engine.NodeError{Type: "ToolNodeError", Message: "Tool invocation interrupted", Uncertain: true}
		}
		return engine.Usage{}, err
	}
	return binding, nil
}

// DeclaredTool uses the runtime schema for any parameters that override
// static fields and keeps declaration order for agent tool descriptions.
func DeclaredTool(declaration provider.Object, dynamic []provider.Object) (nodes.ToolBinding, error) {
	var binding nodes.ToolBinding
	declared, _ := declaration["parameters"].([]any)
	fields := map[string]nodes.ToolParameter{}
	positions := map[string]int{}
	var params []any
	add := func(p engine.Fields) error {
		name, _ := p["name"].(string)
		typ, _ := p["type"].(string)
		if name == "" || typ == "" {
			return provider.ErrProtocol
		}
		if i, exists := positions[name]; exists {
			params[i] = p
		} else {
			positions[name] = len(params)
			params = append(params, p)
		}
		fields[name] = nodes.ToolParameter{Type: typ, Multiple: p["multiple"] == true, Required: p["required"] == true, Default: p["default"]}
		return nil
	}
	for _, raw := range declared {
		param, _ := raw.(provider.Object)
		if err := add(param); err != nil {
			return binding, err
		}
	}
	for _, p := range dynamic {
		if err := add(p); err != nil {
			return binding, err
		}
	}
	binding.Parameters = fields
	binding.Declaration = maps.Clone(declaration)
	if binding.Declaration == nil {
		binding.Declaration = engine.Fields{}
	}
	binding.Declaration["parameters"] = params
	return binding, nil
}
