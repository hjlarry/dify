package nodes

import (
	"encoding/json"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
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
	if err := c.prepareStructured(raw); err != nil {
		return nil, err
	}
	return schema, nil
}

// PrepareStructuredOutput uses the model's declared formats just as a
// workflow does. A plugin supplies a prompt constraint, while a workflow
// also compiles that constraint for validation of downstream variables.
func PrepareStructuredOutput(req *provider.LLMRequest, declaration, raw engine.Fields) error {
	data, err := json.Marshal(declaration)
	c := modelCall{req: *req}
	if c.req.Parameters == nil {
		c.req.Parameters = engine.Fields{}
	}
	if err != nil || declaration == nil || json.Unmarshal(data, &c.schema) != nil {
		return provider.ErrProtocol
	}
	if err = c.prepareStructured(raw); err != nil {
		return err
	}
	*req = c.req
	return nil
}

func (c *modelCall) prepareStructured(raw engine.Fields) error {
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
			return err
		}
		c.req.Parameters["json_schema"] = string(data)
		if c.schema.allows("response_format", "json_schema") {
			c.req.Parameters["response_format"] = "json_schema"
		}
		return nil
	}
	for _, format := range []string{"JSON", "json_object"} {
		if c.schema.allows("response_format", format) {
			c.req.Parameters["response_format"] = format
			break
		}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	base := strings.ReplaceAll(structuredPrompt, "{{schema}}", string(data))
	c.req.Messages = structuredMessages(c.req.Messages, "content", base)
	if c.prompts != nil {
		c.prompts = structuredMessages(c.prompts, "text", base)
	}
	return nil
}

func structuredMessages(messages []engine.Fields, key, base string) []engine.Fields {
	first := true
	out := []engine.Fields{nil}
	for _, m := range messages {
		if m["role"] != "system" {
			out = append(out, m)
			continue
		}
		if text, ok := m[key].(string); ok && first {
			base += "\n\n" + text
		}
		first = false
	}
	out[0] = engine.Fields{"role": "system", key: base}
	return out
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
func structuredText(text string) string {
	if strings.HasPrefix(strings.TrimSpace(text), "<") {
		stream := modelStream{separate: true}
		_ = stream.feed(text)
		text, _, _ = stream.finish()
	}
	return text
}

// StructuredAnswer strips reasoning before attempting any JSON recovery.
func StructuredAnswer(text string) engine.Fields {
	text = structuredText(text)
	if data := generation.ResultObject(text); data != nil {
		return data
	}
	return firstObject(text)
}

func answerObject(text string) engine.Fields { return firstObject(structuredText(text)) }

func firstObject(text string) engine.Fields {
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
