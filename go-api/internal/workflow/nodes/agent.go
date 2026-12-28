package nodes

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type StrategyClient interface {
	AgentStrategy(context.Context, string, provider.ID, string) (provider.AgentStrategy, error)
	InvokeAgent(context.Context, provider.AgentRequest, func(provider.ToolMessage) error) error
}

type AgentRuntime struct {
	Owner  domain.RunOwner
	Models ModelRuntime
	Client StrategyClient
	Tools  ToolRuntime
}

type agentConfig struct {
	Provider string `json:"agent_strategy_provider_name"`
	Name     string `json:"agent_strategy_name"`
	Inputs   map[string]struct {
		Type  string
		Value any
	} `json:"agent_parameters"`
	Memory *memoryConfig
}

// Agent is the plugin strategy executor for both historical data versions.
// Only nodes explicitly resolved to the native strategy use NativeAgent.
func Agent(rt AgentRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		out := engine.Result{Inputs: engine.Fields{}, Metadata: engine.Fields{}}
		req, log, err := rt.request(ctx, in)
		if err != nil {
			return out, err
		}
		out.Inputs = log
		out.Metadata["tool_info"] = engine.Fields{"agent_strategy": req.Strategy.Name, "icon": req.Strategy.Icon}
		s := agentMessages{toolStream: newToolStream(ctx, in.Node.ID, rt.Tools, emit), invocation: in.ID}
		err = rt.Client.InvokeAgent(ctx, req, s.accept)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			out.Usage = s.usage
			return out, &engine.NodeError{Type: "AgentInvocationError", Message: "Failed to invoke agent", Uncertain: s.received || errors.Is(err, provider.ErrDaemon) || errors.Is(err, provider.ErrProtocol)}
		}
		return s.finish(out)
	}
}

func (rt AgentRuntime) request(ctx context.Context, in engine.Invocation) (provider.AgentRequest, engine.Fields, error) {
	var req provider.AgentRequest
	var cfg agentConfig
	if !rt.Owner.Valid() || rt.Client == nil || in.Node.Decode(&cfg) != nil || cfg.Name == "" {
		return req, nil, provider.ErrInvalid
	}
	id, err := provider.ParseID(cfg.Provider)
	if err != nil {
		return req, nil, err
	}
	strategy, err := rt.Client.AgentStrategy(ctx, rt.Owner.Tenant, id, cfg.Name)
	if err != nil {
		return req, nil, err
	}
	if strategy.Tenant != rt.Owner.Tenant || strategy.ID != id || strategy.Name != cfg.Name || id.Check(strategy.Identifier) != nil {
		return req, nil, provider.ErrPluginIdentity
	}
	req = provider.AgentRequest{Strategy: strategy, User: rt.Owner.User, App: rt.Owner.App, Conversation: rt.Owner.Conversation, ToolCredentials: map[string]string{}, Parameters: engine.Fields{}}
	if v, ok := in.Variables.Get(engine.Selector{"sys", "conversation_id"}); ok && v.Kind() == engine.String {
		req.Conversation = v.Text()
	}
	log := engine.Fields{}
	for k := range cfg.Inputs {
		req.Parameters[k], log[k] = nil, nil
	}
	for _, rule := range strategy.Parameters {
		input, present := cfg.Inputs[rule.Name]
		var raw, shown any
		if present {
			raw, shown, err = agentValue(in.Variables, input.Type, input.Value)
			if err != nil {
				return req, nil, err
			}
			log[rule.Name] = shown
		}
		if missingAgentValue(raw, rule.Type) {
			raw = rule.Default
			if rule.Required && missingAgentValue(raw, rule.Type) {
				return req, nil, toolError("AgentInputTypeError", "Missing required parameter "+rule.Name)
			}
		}
		switch rule.Type {
		case "array[tools]":
			if raw == nil {
				raw = []any{}
			}
			raw, err = rt.agentTools(ctx, in, raw, &req, log, rule.Name)
		case "model-selector":
			if raw != nil {
				raw, err = rt.agentModel(ctx, in, raw, cfg.Memory)
			}
			if obj, ok := shown.(engine.Fields); ok {
				delete(obj, "credentials")
				delete(obj, "entity")
				delete(obj, "history_prompt_messages")
			}
		default:
			if raw == nil {
				switch rule.Type {
				case "string", "secret-input", "select":
					raw = ""
				case "boolean":
					raw = false
				}
			}
			if rule.Type == "select" && raw != "" {
				found := false
				for _, o := range rule.Options {
					if reflect.DeepEqual(o.Value, raw) {
						found = true
						break
					}
				}
				if !found {
					return req, nil, toolError("AgentInputTypeError", "Invalid option for "+rule.Name)
				}
			}
			if rule.Type == "secret-input" && present {
				log[rule.Name] = "[REDACTED]"
			}
			raw, err = (ToolParameter{Type: rule.Type}).cast(raw)
		}
		if err != nil {
			return req, nil, err
		}
		req.Parameters[rule.Name], err = PluginParameter(raw)
		if err != nil {
			return req, nil, err
		}
	}
	return req, log, nil
}

func missingAgentValue(v any, kind string) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0 && kind != "array[tools]"
	case engine.Fields:
		return len(x) == 0
	}
	return false
}

func agentValue(r engine.Reader, kind string, raw any) (any, any, error) {
	switch kind {
	case "variable":
		if raw == nil {
			return nil, nil, nil
		}
		path, ok := toolSelector(raw)
		if !ok {
			return nil, nil, engine.ErrSelector
		}
		value, ok := r.Get(path)
		if !ok {
			return nil, nil, toolError("AgentVariableNotFoundError", "Variable "+strings.Join(path, ".")+" not found")
		}
		if value.Sensitive() {
			return value.Raw(), value.Log(), nil
		}
		return value.Raw(), value.Raw(), nil
	case "mixed", "constant":
		if s, ok := raw.(string); ok {
			parts := r.Render(s)
			return parts.Text(), parts.Log(), nil
		}
		real, log := nestedAgentValue(r, raw)
		return real, log, nil
	}
	return nil, nil, toolError("AgentInputTypeError", "Invalid agent input type")
}

// Nested selector documents contain literal values such as "sys.query".
// Expand explicit markers only, without a text round-trip through JSON.
func nestedAgentValue(r engine.Reader, raw any) (any, any) {
	switch x := raw.(type) {
	case engine.Fields:
		a, b := engine.Fields{}, engine.Fields{}
		for k, v := range x {
			a[k], b[k] = nestedAgentValue(r, v)
		}
		return a, b
	case []any:
		a, b := make([]any, len(x)), make([]any, len(x))
		for i, v := range x {
			a[i], b[i] = nestedAgentValue(r, v)
		}
		return a, b
	case string:
		var a, b strings.Builder
		for _, part := range engine.ParseTemplate(x) {
			if len(part.Selector) > 0 {
				if v, ok := r.Get(part.Selector); ok {
					a.WriteString(v.Text())
					b.WriteString(v.Log())
					continue
				}
				part.Text = strings.Join(part.Selector, ".")
			}
			a.WriteString(part.Text)
			b.WriteString(part.Text)
		}
		return a.String(), b.String()
	default:
		return raw, raw
	}
}

func (rt AgentRuntime) agentModel(ctx context.Context, in engine.Invocation, raw any, memory *memoryConfig) (any, error) {
	config, ok := raw.(engine.Fields)
	if !ok {
		return nil, engine.ErrType
	}
	name, _ := config["model"].(string)
	source, _ := config["provider"].(string)
	mode, _ := config["mode"].(string)
	if mode == "" {
		mode = "chat"
	}
	call, err := rt.Models.prepare(ctx, in, modelConfig{Name: name, Provider: source, Mode: mode})
	if err != nil {
		return nil, err
	}
	if call.req.Tenant != rt.Owner.Tenant {
		return nil, provider.ErrPluginIdentity
	}
	schema := maps.Clone(call.declaration)
	delete(schema, "credentials")
	if call.schema.Features != nil {
		features := slices.DeleteFunc(slices.Clone(call.schema.Features), func(name string) bool {
			switch name {
			case "tool-call", "multi-tool-call", "agent-thought", "vision", "stream-tool-call", "document", "video", "audio":
				return false
			}
			return true
		})
		schema["features"] = features
	}
	delete(config, "credentials")
	config["entity"] = schema
	if _, ok := config["completion_params"]; !ok {
		params := engine.Fields{}
		rules, _ := schema["parameter_rules"].([]any)
		for _, raw := range rules {
			rule, _ := raw.(engine.Fields)
			if k, _ := rule["name"].(string); k != "" && rule["default"] != nil {
				params[k] = rule["default"]
			}
		}
		config["completion_params"] = params
	}
	if memory != nil && memory.Window.Size > 0 {
		memory.Window.Enabled = true
	}
	turns, err := call.history(ctx, memory)
	if err != nil {
		return nil, err
	}
	if err = call.chatHistory(ctx, turns, visionConfig{}); err != nil {
		return nil, err
	}
	config["history_prompt_messages"] = append([]provider.Object{}, call.req.Messages...)
	return config, nil
}
