package domain

import (
	"maps"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Keep the exact separators used by 1.21.1 common_chat and common_completion.
const contextTemplate = "Use the following context as your learned knowledge, inside <context></context> XML tags.\n\n<context>\n{{#context#}}\n</context>\n\nWhen answer to user:\n- If you don't know, just say that you don't know.\n- If you don't know when you are not sure, ask for clarification.\nAvoid mentioning that you obtained the information from the context.\nAnd answer according to the language of the user's question.\n\n"
const memoryTemplate = "Here is the chat histories between human and assistant, inside <histories></histories> XML tags.\n\n<histories>\n{{#histories#}}\n</histories>\n\n"
const chatQuery = "\n\nHuman: {{#query#}}\n\nAssistant: "

func historyText(history []provider.Object, user, assistant string) string {
	var lines []string
	for _, m := range history {
		prefix := user
		if m["role"] == "assistant" {
			prefix = assistant
		}
		text, _ := m["content"].(string)
		if parts, ok := m["content"].([]any); ok {
			var contents []string
			for _, part := range parts {
				p, _ := part.(engine.Fields)
				if p["type"] == "image" {
					contents = append(contents, "[image]")
				}
				if s, ok := p["data"].(string); ok && p["type"] == "text" {
					contents = append(contents, s)
				}
			}
			text = strings.TrimSpace(strings.Join(contents, "\n"))
		}
		lines = append(lines, prefix+": "+text)
	}
	return strings.Join(lines, "\n")
}

// Compose uses the model mode to choose the wire format. The application
// mode separately controls the history and the human/assistant prefixes.
func (d Direct) Compose(mode string, context *string, history []provider.Object) (provider.LLMRequest, error) {
	c := d.Config
	req := provider.LLMRequest{Parameters: maps.Clone(d.Parameters)}
	args := maps.Clone(d.Values)
	if args == nil {
		args = engine.Fields{}
	}
	add := func(role, text string) {
		req.Messages = append(req.Messages, provider.Object{"role": role, "content": text})
	}
	if context != nil {
		args["#context#"] = *context
	}
	if c.PromptType == "advanced" {
		if context == nil {
			args["#context#"] = ""
		}
		req.Stop = d.Stop
		if mode == "completion" {
			if c.Completion.Prompt.Text == "" {
				return req, ErrConfig
			}
			if d.Query != "" {
				args["#query#"] = d.Query
			}
			prefix := c.Completion.Prefix
			if history != nil && prefix.User != "" && prefix.Assistant != "" {
				args["#histories#"] = historyText(history, prefix.User, prefix.Assistant)
			}
			add("user", Prompt(c.Completion.Prompt.Text, args))
			return req, nil
		}
		if len(c.Chat.Prompt) == 0 {
			return req, ErrConfig
		}
		for _, m := range c.Chat.Prompt {
			text := Prompt(m.Text, args)
			switch m.Role {
			case "system":
				if text == "" {
					continue
				}
			case "assistant", "user":
			case "tool":
				continue
			default:
				return req, ErrConfig
			}
			add(m.Role, text)
		}
	} else {
		for k, v := range args {
			if v == nil {
				args[k] = "None"
			}
		}
		var template string
		if context != nil {
			template += contextTemplate
		}
		if c.Instructions != "" {
			template += c.Instructions + "\n"
		}
		if mode == "completion" {
			if d.Mode != "completion" {
				if history != nil {
					template += memoryTemplate
					args["#histories#"] = historyText(history, "Human", "Assistant")
				}
				template += chatQuery
				req.Stop = []string{"\nHuman:", "</histories>"}
			} else {
				template += "{{#query#}}"
			}
			args["#query#"] = d.Query
			add("user", Prompt(template, args))
			return req, nil
		}
		prompt := Prompt(template, args)
		if d.Query == "" {
			add("user", prompt)
			return req, nil
		}
		if prompt != "" {
			add("system", prompt)
		}
	}
	req.Messages = append(req.Messages, history...)
	if d.Query != "" {
		add("user", d.Query)
	}
	return req, nil
}
