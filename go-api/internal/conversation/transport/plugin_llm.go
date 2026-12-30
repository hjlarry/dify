package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func pluginList(body fields, key string, required bool, valid func(fields) bool) ([]fields, bool) {
	raw, exists := body[key]
	if !exists {
		return []fields{}, true
	}
	if raw == nil && !required {
		return nil, true
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]fields, 0, len(values))
	for _, v := range values {
		o, ok := v.(fields)
		if !ok || !valid(o) {
			return nil, false
		}
		out = append(out, o)
	}
	return out, true
}

func pluginToolSchema(o fields) bool {
	_, name := o["name"].(string)
	_, description := o["description"].(string)
	_, params := o["parameters"].(fields)
	return name && description && params
}

func pluginPrompt(o fields) bool {
	if _, ok := o["name"].(string); !ok && o["name"] != nil {
		return false
	}
	switch o["role"] {
	case "assistant":
		_, ok := pluginList(o, "tool_calls", true, func(call fields) bool {
			fn, _ := call["function"].(fields)
			_, name := fn["name"].(string)
			_, args := fn["arguments"].(string)
			_, typ := call["type"].(string)
			_, id := call["id"]
			return id && typ && name && args
		})
		if !ok {
			return false
		}
	case "tool":
		if _, ok := o["tool_call_id"].(string); !ok {
			return false
		}
	case "user", "system":
	default:
		return false
	}
	switch content := o["content"].(type) {
	case string, nil:
	case []any:
		for _, v := range content {
			block, _ := v.(fields)
			switch block["type"] {
			case "text":
				if _, ok := block["data"].(string); !ok {
					return false
				}
			case "image", "audio", "video", "document":
				for _, key := range []string{"format", "mime_type", "filename", "base64_data", "url"} {
					value, set := block[key]
					if _, ok := value.(string); !ok && (set || key == "format" || key == "mime_type") {
						return false
					}
				}
				if detail, ok := block["detail"]; ok && block["type"] == "image" && detail != "high" && detail != "low" {
					return false
				}
			default:
				return false
			}
		}
	default:
		return false
	}
	return true
}

func pluginCompletion(b fields) (provider.LLMRequest, bool) {
	var req provider.LLMRequest
	if _, ok := b["mode"].(string); !ok {
		return req, false
	}
	var ok bool
	if _, set := b["stream"]; set {
		if req.Stream, ok = httpserver.InputBool(b["stream"]); !ok {
			return req, false
		}
	}
	req.Parameters = fields{}
	if raw, set := b["completion_params"]; set {
		if req.Parameters, ok = raw.(fields); !ok {
			return req, false
		}
	}
	if req.Messages, ok = pluginList(b, "prompt_messages", true, pluginPrompt); !ok {
		return req, false
	}
	if req.Tools, ok = pluginList(b, "tools", false, pluginToolSchema); !ok {
		return req, false
	}
	if b["stop"] != nil {
		if req.Stop, ok = pluginStrings(b["stop"]); !ok {
			return req, false
		}
	}
	return req, true
}

func pluginDelta(c provider.Chunk, stream bool) (fields, error) {
	data, err := agentChunk(c)
	if err != nil {
		return nil, err
	}
	data["prompt_messages"] = []fields{}
	delta := data["delta"].(fields)
	if !stream {
		delta["finish_reason"] = ""
		if delta["usage"] == nil {
			delta["usage"] = provider.EmptyUsage()
		}
	}
	m := c.Delta.Message
	calls := m["tool_calls"]
	if calls == nil {
		calls = []fields{}
	}
	delta["message"] = fields{"role": "assistant", "content": m["content"], "name": m["name"], "tool_calls": calls, "opaque_body": m["opaque_body"]}
	return data, nil
}

func (a API) pluginLLM(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	a.pluginCompletion(w, r, actor, b, nil)
}

func (a API) pluginStructured(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	schema := fields{}
	if raw, set := b["structured_output_schema"]; set {
		var ok bool
		if schema, ok = raw.(fields); !ok {
			pluginResult(w, nil, provider.ErrInvalid, false)
			return
		}
	}
	a.pluginCompletion(w, r, actor, b, schema)
}

func (a API) pluginCompletion(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b, schema fields) {
	req, ok := pluginCompletion(b)
	if !ok {
		pluginResult(w, nil, provider.ErrInvalid, false)
		return
	}
	ctx := r.Context()
	m, err := a.pluginModel(ctx, actor, b, "llm")
	if err == provider.ErrInvalid {
		pluginResult(w, nil, err, false)
		return
	}
	req.Model = m
	out := pluginStream{w}
	var writeErr error
	send := func(c provider.Chunk) error {
		data, err := pluginDelta(c, req.Stream)
		if err != nil {
			return err
		}
		if schema != nil {
			data["structured_output"] = c.Structured
		} else {
			delete(data, "structured_output")
		}
		writeErr = out.send(data)
		return writeErr
	}
	if err == nil {
		err = a.Service.Workflows.InvokePluginModel(ctx, req, schema, send)
	}
	if err != nil && writeErr == nil && ctx.Err() == nil {
		_ = out.frame(nil, "Model invocation failed.")
	}
}

func (a API) pluginSummary(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	text, ok := b["text"].(string)
	instruction, valid := b["instruction"].(string)
	if !ok || !valid {
		pluginResult(w, nil, provider.ErrInvalid, false)
		return
	}
	result, err := a.Service.Workflows.PluginSummary(r.Context(), provider.Scope{Tenant: actor.Tenant, Account: actor.User}, text, instruction)
	pluginResult(w, fields{"summary": result}, err, false)
}
