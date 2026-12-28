package nodes

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// The file union and instructions are the contract presented to the model
// by the Dify 1.21.1 WorkflowAgentRuntimeRequestBuilder.
//
//go:embed prompts/agent_file.json
var nativeFilePrompt []byte

var outputName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,254}$`)

type NativeOutput struct {
	Name, Type, Description string
	Required                *bool
	Item                    *NativeOutput `json:"array_item"`
	Children                []NativeOutput
	Failure                 struct {
		Retry struct {
			Enabled  bool
			Max      int `json:"max_retries"`
			Interval int `json:"retry_interval_ms"`
		}
		OnFailure string `json:"on_failure"`
		Default   any    `json:"default_value"`
	} `json:"failure_strategy"`
}

func (o NativeOutput) required() bool { return o.Required == nil || *o.Required }

func (o NativeOutput) schema(file engine.Fields, depth int) (engine.Fields, error) {
	retry := o.Failure.Retry
	if depth > 32 || len(o.Children) > 0 && o.Type != "object" || o.Item != nil && o.Type != "array" || retry.Max < 0 || retry.Max > 10 || retry.Interval < 0 || retry.Interval > 60000 {
		return nil, domain.ErrAgentRequest
	}
	switch o.Failure.OnFailure {
	case "", "stop", "fail_branch":
	case "default_value":
		if o.Failure.Default == nil {
			return nil, domain.ErrAgentRequest
		}
	default:
		return nil, domain.ErrAgentRequest
	}
	schema := engine.Fields{"type": o.Type}
	switch o.Type {
	case "string", "number", "boolean":
	case "object":
		if len(o.Children) > 0 {
			props := engine.Fields{}
			var required []string
			for _, child := range o.Children {
				if !outputName.MatchString(child.Name) || props[child.Name] != nil {
					return nil, domain.ErrAgentRequest
				}
				sub, err := child.schema(file, depth+1)
				if err != nil {
					return nil, err
				}
				props[child.Name] = sub
				if child.required() {
					required = append(required, child.Name)
				}
			}
			schema["properties"] = props
			if len(required) > 0 {
				schema["required"] = required
			}
		}
	case "array":
		item := o.Item
		if item == nil {
			item = &NativeOutput{Type: "object"}
		}
		if item.Type == "array" {
			return nil, domain.ErrAgentRequest
		}
		sub, err := item.schema(file, depth+1)
		if err != nil {
			return nil, err
		}
		schema["items"] = sub
	case "file":
		schema = engine.Fields{}
		for k, v := range file {
			schema[k] = v
		}
	default:
		return nil, domain.ErrAgentRequest
	}
	if o.Description != "" {
		schema["description"] = o.Description
	}
	return schema, nil
}

func (j NativeJob) OutputLayer(pool engine.Reader) (engine.Fields, error) {
	if len(j.Outputs) == 0 && !j.Routes.Enabled {
		return nil, nil
	}
	props := engine.Fields{"text": engine.Fields{"type": "string"}}
	var required, description []string
	if j.Routes.Enabled {
		if len(j.Routes.Routes) < 2 {
			return nil, domain.ErrAgentRequest
		}
		var ids, lines []string
		seen := map[string]bool{"source": true, "target": true, "fail-branch": true}
		for _, route := range j.Routes.Routes {
			if seen[route.ID] || strings.TrimSpace(route.ID) == "" || strings.TrimSpace(route.Name) == "" {
				return nil, domain.ErrAgentRequest
			}
			seen[route.ID] = true
			label := route.Label
			if label == "" {
				label = route.ID
			}
			ids = append(ids, route.ID)
			lines = append(lines, fmt.Sprintf("%s (%s): %s", route.ID, label, pool.Render(route.Name).Text()))
		}
		props["switch"] = engine.Fields{"type": "string", "enum": ids, "description": "Select exactly one route ID based on the task result:\n" + strings.Join(lines, "\n")}
		required = append(required, "switch")
	}
	var file struct {
		Schema                    engine.Fields
		Instructions, File, Array string
	}
	if err := json.Unmarshal(nativeFilePrompt, &file); err != nil {
		return nil, err
	}
	for _, o := range j.Outputs {
		if !outputName.MatchString(o.Name) || props[o.Name] != nil || o.Name == "switch" || o.Name == "_session" {
			return nil, domain.ErrAgentRequest
		}
		schema, err := o.schema(file.Schema, 0)
		if err != nil {
			return nil, err
		}
		props[o.Name] = schema
		if o.required() {
			required = append(required, o.Name)
		}
		if o.Type == "file" {
			description = append(description, fmt.Sprintf(file.File, o.Name))
		}
		if o.Type == "array" && o.Item != nil && o.Item.Type == "file" {
			description = append(description, fmt.Sprintf(file.Array, o.Name))
		}
	}
	schema := engine.Fields{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	cfg := engine.Fields{"json_schema": schema, "description": nil, "strict": nil}
	if len(description) > 0 {
		cfg["description"] = file.Instructions + "\n" + strings.Join(description, "\n")
	}
	return cfg, nil
}
