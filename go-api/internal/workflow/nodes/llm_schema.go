package nodes

import (
	"encoding/json"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func llmError(message string) error {
	return &engine.NodeError{Type: "LLMNodeError", Message: message}
}

func (c *modelCall) outputSchema(output engine.Fields) (*jsonschema.Schema, error) {
	raw, ok := output["schema"].(engine.Fields)
	if !ok {
		return nil, llmError("Invalid structured output schema (stage=schema, path=$.schema): expected a JSON object")
	}
	schema, err := compileSchema(raw)
	if err != nil {
		return nil, llmError("Invalid structured output schema (stage=schema, path=$.schema)")
	}
	if c.schema.supports("structured-output") {
		form := raw
		switch {
		case strings.Contains(c.req.Name, "gemini"):
			form = geminiSchema(raw).(engine.Fields)
		case !strings.Contains(c.req.ID.String(), "ollama"):
			form = engine.Fields{"name": "llm_response", "schema": raw}
		}
		data, err := json.Marshal(form)
		if err != nil {
			return nil, err
		}
		c.req.Parameters["json_schema"] = string(data)
		if c.schema.allows("response_format", "json_schema") {
			c.req.Parameters["response_format"] = "json_schema"
		}
		return schema, nil
	}
	for _, format := range []string{"JSON", "json_object"} {
		if c.schema.allows("response_format", format) {
			c.req.Parameters["response_format"] = format
			break
		}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	base := "Return only a JSON object that conforms to this schema, without Markdown or commentary.\n" + string(data)
	content, logged := base, base
	filtered := []engine.Fields{nil}
	logs := []engine.Fields{nil}
	for i, m := range c.req.Messages {
		if m["role"] == "system" {
			if text, ok := m["content"].(string); ok && content == base {
				content += "\n\n" + text
				old, _ := c.prompts[i]["text"].(string)
				logged += "\n\n" + old
			}
		} else {
			filtered = append(filtered, m)
			logs = append(logs, c.prompts[i])
		}
	}
	filtered[0] = engine.Fields{"role": "system", "content": content}
	logs[0] = engine.Fields{"role": "system", "text": logged}
	c.req.Messages, c.prompts = filtered, logs
	return schema, nil
}

func geminiSchema(raw any) any {
	switch v := raw.(type) {
	case engine.Fields:
		out := engine.Fields{}
		for k, field := range v {
			if k != "additionalProperties" {
				out[k] = geminiSchema(field)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = geminiSchema(item)
		}
		return out
	}
	return raw
}

// Model plugins may return Markdown fences or a leading reasoning block.
// Never select an object from the reasoning prefix as the actual answer.
func answerObject(text string) engine.Fields {
	if strings.HasPrefix(strings.TrimSpace(text), "<") {
		stream := modelStream{separate: true}
		_ = stream.feed(text)
		text, _, _ = stream.finish()
	}
	begin := strings.IndexByte(text, '{')
	if begin < 0 {
		return nil
	}
	d := json.NewDecoder(strings.NewReader(text[begin:]))
	d.UseNumber()
	var data engine.Fields
	if d.Decode(&data) != nil {
		return nil
	}
	return data
}
