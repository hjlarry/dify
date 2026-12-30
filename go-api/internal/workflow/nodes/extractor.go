package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const extractFunction = "extract_parameters"

type parameter struct {
	Name        string      `json:"name"`
	Type        engine.Kind `json:"type"`
	Options     []string    `json:"options"`
	Description string      `json:"description"`
	Required    bool        `json:"required"`
}

func parameterSchema(params []parameter) (engine.Fields, error) {
	properties := engine.Fields{}
	required := []string{}
	for i, p := range params {
		if p.Name == "" || p.Name == "__is_success" || p.Name == "__reason" || properties[p.Name] != nil {
			return nil, errors.New("invalid parameter name")
		}
		switch p.Type {
		case "bool":
			p.Type = engine.Boolean
		case "select":
			p.Type = engine.String
		case engine.Number, engine.Boolean, engine.String, engine.ArrayString, engine.ArrayObject, engine.ArrayBoolean, engine.ArrayNumber:
		default:
			return nil, errors.New("invalid parameter type")
		}
		params[i] = p
		rule := engine.Fields{"type": string(p.Type), "description": p.Description}
		if p.Type.Array() {
			rule["type"] = "array"
			rule["items"] = engine.Fields{"type": string(p.element())}
		}
		if len(p.Options) > 0 {
			rule["enum"] = p.Options
		}
		if p.Required {
			required = append(required, p.Name)
		}
		properties[p.Name] = rule
	}
	return engine.Fields{"type": "object", "properties": properties, "required": required}, nil
}

func (p parameter) element() engine.Kind {
	return engine.Kind(strings.TrimSuffix(strings.TrimPrefix(string(p.Type), "array["), "]"))
}

func ParameterExtractor(rt ModelRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg struct {
			specialConfig
			Query      engine.Selector
			Parameters []parameter
			Reasoning  string `json:"reasoning_mode"`
		}
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		if cfg.Reasoning != "" && cfg.Reasoning != "function_call" && cfg.Reasoning != "prompt" {
			return engine.Result{}, errors.New("invalid reasoning mode")
		}
		schema, err := parameterSchema(cfg.Parameters)
		if err != nil {
			return engine.Result{}, err
		}
		encoded, err := parameterPrompt(cfg.Parameters, schema)
		if err != nil {
			return engine.Result{}, err
		}
		call, err := rt.prepare(ctx, in, cfg.Model)
		if err != nil {
			return engine.Result{}, err
		}
		query, _ := in.Variables.Get(cfg.Query)
		call.inputs["query"] = query.Text()
		if query.Sensitive() {
			call.inputs["query"] = query.Log()
		}
		call.inputs["parameters"] = cfg.Parameters
		call.inputs["instruction"] = in.Node.Data()["instruction"]
		call.req.Stream = false
		out := engine.Result{Inputs: call.inputs}
		fn := engine.Fields{}
		p := prompts.Extractor
		if cfg.Reasoning != "prompt" && (call.schema.supports("tool-call") || call.schema.supports("multi-tool-call")) {
			p = prompts.Function
			fn = engine.Fields{"name": extractFunction, "description": "Extract parameters from the natural language text", "parameters": schema}
			call.req.Tools = []engine.Fields{fn}
		}
		if err := call.special(ctx, in, cfg.specialConfig, p, query, encoded, false); err != nil {
			return out, err
		}
		result, err := call.invoke(ctx, &out, nil)
		if out.Process != nil {
			out.Process["function"] = fn
			out.Process["tool_call"] = nil
		}
		if err != nil {
			out.Outputs = engine.Fields{"__is_success": 0, "__reason": "Failed to invoke model", "__error": err.Error()}
			return out, err
		}
		out.Process["llm_text"] = result.Text
		var data engine.Fields
		var reason any
		if len(result.ToolCalls) > 0 {
			out.Process["tool_call"] = result.ToolCalls[0]
			function, _ := result.ToolCalls[0]["function"].(engine.Fields)
			args, _ := function["arguments"].(string)
			data = answerObject(args)
		} else {
			data = answerObject(result.Text)
			if len(data) == 0 {
				reason = "Failed to extract result from function call or text response, using empty result."
				data = engine.Fields{}
				for _, p := range cfg.Parameters {
					if !p.Type.Array() {
						data[p.Name] = zero(p.Type)
					}
				}
			}
		}
		if problem := checkParameters(cfg.Parameters, data); problem != "" {
			reason = problem
		}
		success := 1
		if reason != nil {
			success = 0
		}
		out.Order = []string{"__is_success", "__reason", "__usage"}
		out.Outputs = engine.Fields{"__is_success": success, "__reason": reason, "__usage": result.Usage}
		for _, p := range cfg.Parameters {
			val, err := p.transform(data[p.Name])
			if err != nil {
				return out, err
			}
			if !slices.Contains(out.Order, p.Name) {
				out.Order = append(out.Order, p.Name)
			}
			out.Outputs[p.Name] = val
		}
		return out, nil
	}
}

// The example prompt lists properties in declaration order. Encoding the
// schema map directly alphabetizes both the fields and their descriptions.
func parameterPrompt(params []parameter, schema engine.Fields) (string, error) {
	var out strings.Builder
	out.WriteString(`{"type": "object", "properties": {`)
	properties := schema["properties"].(engine.Fields)
	for i, p := range params {
		if i != 0 {
			out.WriteString(", ")
		}
		pyjson.Quote(&out, p.Name)
		out.WriteString(": {")
		rule := properties[p.Name].(engine.Fields)
		for _, key := range []string{"description", "type", "items", "enum"} {
			if value, ok := rule[key]; ok {
				if key != "description" {
					out.WriteString(", ")
				}
				pyjson.Quote(&out, key)
				out.WriteString(": ")
				b, err := json.Marshal(value)
				if err != nil {
					return "", err
				}
				out.WriteString(pyjson.Format(b, true))
			}
		}
		out.WriteByte('}')
	}
	out.WriteString(`}, "required": `)
	b, err := json.Marshal(schema["required"])
	if err != nil {
		return "", err
	}
	out.WriteString(pyjson.Format(b, true))
	out.WriteByte('}')
	return out.String(), nil
}
