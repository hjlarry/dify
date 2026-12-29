package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const (
	MCPLatest         = "2025-06-18"
	MCPDefault        = "2025-03-26"
	MCPInvalidRequest = -32600
	MCPUnknownMethod  = -32601
	MCPInvalidParams  = -32602
	MCPInternal       = -32603
)

func SupportedProtocol(version string) bool {
	return version == "2024-11-05" || version == MCPDefault || version == MCPLatest
}

type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  map[string]any  `json:"params"`
}

func (r RPCRequest) Error(code int, message string) View {
	return View{"jsonrpc": "2.0", "id": r.ID, "error": View{"code": code, "message": message}}
}

func (r RPCRequest) Result(result any) View {
	return View{"jsonrpc": "2.0", "id": r.ID, "result": result}
}

func (r RPCRequest) Notification() bool { return strings.HasPrefix(r.Method, "notifications/") }

func (r RPCRequest) Check() View {
	valid := r.JSONRPC == "2.0"
	switch r.Method {
	case "initialize":
		_, str := r.Params["protocolVersion"].(string)
		_, num := r.Params["protocolVersion"].(json.Number)
		_, caps := r.Params["capabilities"].(map[string]any)
		client, _ := r.Params["clientInfo"].(map[string]any)
		_, name := client["name"].(string)
		_, version := client["version"].(string)
		valid = valid && (str || num) && caps && name && version
	case "tools/call":
		_, name := r.Params["name"].(string)
		args, ok := r.Params["arguments"]
		_, obj := args.(map[string]any)
		valid = valid && name && (!ok || args == nil || obj)
	case "tools/list", "ping", "notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed":
	default:
		if r.Unsupported() == "" {
			return r.Error(MCPUnknownMethod, "Method not found")
		}
	}
	if !valid {
		return r.Error(MCPInvalidParams, "Invalid MCP request parameters")
	}
	return nil
}

// These valid MCP requests have no operation on a published Dify app.
func (r RPCRequest) Unsupported() string {
	return map[string]string{
		"completion/complete": "CompleteRequest", "logging/setLevel": "SetLevelRequest", "prompts/get": "GetPromptRequest",
		"prompts/list": "ListPromptsRequest", "resources/list": "ListResourcesRequest", "resources/templates/list": "ListResourceTemplatesRequest",
		"resources/read": "ReadResourceRequest", "resources/subscribe": "SubscribeRequest", "resources/unsubscribe": "UnsubscribeRequest",
	}[r.Method]
}

func (r RPCRequest) Initialize(description string) View {
	version, _ := r.Params["protocolVersion"].(string)
	if !SupportedProtocol(version) {
		version = MCPLatest
	}
	return r.Result(View{"protocolVersion": version, "capabilities": View{"tools": View{"listChanged": false}},
		"serverInfo": View{"name": "Dify", "version": "1.21.1"}, "instructions": description})
}

func (p Publication) Ready() bool {
	switch p.Mode {
	case "workflow", "advanced-chat":
		return p.Workflow != "" && p.Graph != ""
	case "chat", "agent-chat":
		return p.ModelConfig != ""
	}
	return false
}

type inputField struct {
	Type, Variable string
	Required       bool
	Options        []string
	Schema         map[string]any `json:"json_schema"`
}

func (p Publication) fields() ([]inputField, error) {
	if p.Mode == "workflow" || p.Mode == "advanced-chat" {
		var graph struct {
			Nodes []struct {
				Data struct {
					Type      string
					Variables json.RawMessage
				}
			}
		}
		if err := json.Unmarshal([]byte(p.Graph), &graph); err != nil {
			return nil, err
		}
		for _, node := range graph.Nodes {
			if node.Data.Type == "start" && len(node.Data.Variables) > 0 {
				var fields []inputField
				dec := json.NewDecoder(bytes.NewReader(node.Data.Variables))
				dec.UseNumber()
				err := dec.Decode(&fields)
				return fields, err
			}
		}
		return nil, nil
	}
	var form []map[string]json.RawMessage
	if p.Form == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(p.Form), &form); err != nil {
		return nil, err
	}
	out := make([]inputField, 0, len(form))
	for _, item := range form {
		var field inputField
		var typ string
		if v, ok := item["type"]; ok {
			if err := json.Unmarshal(v, &typ); err != nil {
				return nil, err
			}
		} else if len(item) == 1 {
			for name := range item {
				typ = name
			}
		}
		if err := json.Unmarshal(item[typ], &field); err != nil {
			return nil, err
		}
		field.Type = typ
		out = append(out, field)
	}
	return out, nil
}

func (p Publication) Tools(version string) (View, error) {
	fields, err := p.fields()
	if err != nil {
		return nil, errors.New("Invalid user_input_form")
	}
	descriptions := map[string]any{}
	if err = json.Unmarshal([]byte(p.Parameters), &descriptions); err != nil {
		return nil, errors.New("Invalid server parameters")
	}
	props := View{}
	required := []string{}
	if p.Mode != "workflow" {
		props["query"] = View{"type": "string", "description": "User Input/Question content"}
		required = append(required, "query")
	}
	for _, f := range fields {
		name := f.Variable
		desc, _ := descriptions[name].(string)
		item := View{"description": desc}
		switch f.Type {
		case "file", "file-list", "external_data_tool":
			continue
		case "text-input", "paragraph":
			item["type"] = "string"
		case "select":
			if f.Options == nil {
				f.Options = []string{}
			}
			item["type"], item["enum"] = "string", f.Options
		case "number":
			item["type"] = "number"
		case "checkbox":
			item["type"] = "boolean"
		case "json_object":
			item["type"] = "object"
			for _, k := range []string{"properties", "required", "additionalProperties"} {
				if v, ok := f.Schema[k]; ok {
					item[k] = v
				}
			}
		default:
			return nil, errors.New("Invalid user_input_form variable type: " + f.Type)
		}
		if name == "" {
			return nil, errors.New("Invalid user_input_form")
		}
		if f.Required {
			required = append(required, name)
		}
		props[name] = item
	}
	tool := View{"name": p.Name, "description": p.Description, "inputSchema": View{"type": "object", "properties": props, "required": required}}
	if version >= MCPLatest {
		tool["title"], tool["outputSchema"] = p.Name, View{"type": "object"}
	}
	return View{"tools": []View{tool}}, nil
}
