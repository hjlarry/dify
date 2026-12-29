package domain

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Suggestions use a single text-only completion. The token counter still
// sees the original multimodal history, before the image placeholders.
func SuggestionPrompt(history []provider.Object, config provider.Object) string {
	var lines []string
	for _, msg := range history {
		role := "Human"
		if msg["role"] == "assistant" {
			role = "Assistant"
		}
		content, _ := msg["content"].(string)
		if parts, ok := msg["content"].([]any); ok {
			var buf []string
			for _, raw := range parts {
				part, _ := raw.(provider.Object)
				switch part["type"] {
				case "image":
					buf = append(buf, "[image]")
				case "text":
					text, _ := part["data"].(string)
					buf = append(buf, text)
				}
			}
			content = strings.TrimSpace(strings.Join(buf, "\n"))
		}
		lines = append(lines, role+": "+content)
	}
	prompt, _ := config["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		prompt = suggestionInstruction
	} else {
		prompt += "\n" + `You must output a JSON array like ["question1", "question2", "question3"].`
	}
	return strings.Join(lines, "\n") + "\n" + prompt + "\nquestions:\n"
}

const suggestionInstruction = `Please help me predict the three most likely questions that human would ask, and keep each question under 20 characters.
MAKE SURE your output is the SAME language as the Assistant's latest response. The output must be an array in JSON format following the specified schema:
["question1","question2","question3"]
`

func SuggestionList(text string) []string {
	result := []string{}
	i := strings.IndexByte(text, '[')
	var values []any
	if i >= 0 && json.NewDecoder(strings.NewReader(text[i:])).Decode(&values) == nil {
		for _, v := range values {
			if q, ok := v.(string); ok {
				result = append(result, q)
			}
		}
	}
	return result
}

func SuggestionDefaults(schema provider.Object) provider.Object {
	p := provider.Object{"temperature": 0, "max_tokens": 256}
	rules, _ := schema["parameter_rules"].([]any)
	var efforts []any
	for _, raw := range rules {
		rule, _ := raw.(provider.Object)
		options, _ := rule["options"].([]any)
		switch rule["name"] {
		case "thinking":
			if rule["type"] == "boolean" {
				p["thinking"] = false
				return p
			}
			if slices.Contains(options, any("disabled")) {
				p["thinking"] = "disabled"
				return p
			}
		case "reasoning_effort":
			efforts = options
		}
	}
	for _, opt := range []string{"none", "minimal", "low"} {
		if slices.Contains(efforts, any(opt)) {
			p["reasoning_effort"] = opt
			break
		}
	}
	return p
}

func SuggestionParams(config provider.Object) (provider.Object, []string) {
	raw, _ := config["completion_params"].(provider.Object)
	params := maps.Clone(raw)
	if params == nil {
		params = provider.Object{}
	}
	for _, k := range []string{"max_tokens", "max_output_tokens"} {
		if n, ok := params[k].(float64); ok && n <= 0 {
			delete(params, k)
		}
	}
	values, _ := params["stop"].([]any)
	delete(params, "stop")
	var stop []string
	for _, v := range values {
		str, ok := v.(string)
		if !ok {
			return params, nil
		}
		stop = append(stop, str)
	}
	return params, stop
}
