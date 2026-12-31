package conversation

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Titles are best-effort. The admission transaction and model invocation
// never overlap. A concurrent manual edit wins over a late model response.
func (s *Service) AutoName(t domain.Turn) {
	if s.ctx == nil {
		return
	}
	s.titles.TryGo(func() error {
		select {
		case <-s.ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		c, err := s.Store.Conversation(ctx, t.Caller, t.Conversation)
		if err != nil || c.Name != t.Name() {
			return nil
		}
		if name, err := s.title(ctx, &t); err == nil {
			_, _ = s.Store.Rename(ctx, t.Caller, t.Conversation, name, true, t.Name())
		}
		return nil
	})
}

func (s *Service) Rename(ctx context.Context, c domain.Caller, id, name string, automatic bool) (domain.Conversation, error) {
	if !automatic {
		return s.Store.Rename(ctx, c, id, name, false, "")
	}
	prev, err := s.Store.Conversation(ctx, c, id)
	if err != nil {
		return prev, err
	}
	query, err := s.Store.FirstQuery(ctx, c, id)
	if err != nil {
		return prev, err
	}
	name, err = s.title(ctx, &domain.Turn{Caller: c, Conversation: id, Query: query})
	if err != nil {
		return s.Store.Conversation(ctx, c, id)
	}
	return s.Store.Rename(ctx, c, id, name, true, prev.Name)
}

func (s *Service) title(ctx context.Context, t *domain.Turn) (string, error) {
	c, id, message, query := t.Caller, t.Conversation, t.Message, t.Query
	scope := provider.Scope{Tenant: c.Tenant}
	if c.Role == "account" {
		scope.Account = c.User
	}
	model, err := s.Workflows.Providers.Resolve(ctx, scope, provider.Target{Type: "llm"})
	if err != nil {
		return "", err
	}
	if model.Tenant != c.Tenant {
		return "", provider.ErrPluginIdentity
	}
	model.App, model.Conversation, model.Message, model.User = c.App, id, message, c.User
	model.CreatedBy, model.AppType = "app", c.Mode
	chars := []rune(query)
	if len(chars) > 2000 {
		query = string(chars[:300]) + "...[TRUNCATED]..." + string(chars[len(chars)-300:])
	}
	query = strings.ReplaceAll(query, "\n", " ")
	prompt := titlePrompt + query + "\n"
	start := time.Now()
	result, err := provider.Complete(ctx, s.Workflows.Client, provider.LLMRequest{Model: model,
		Messages: []provider.Object{{"role": "user", "content": prompt}}, Parameters: provider.Object{"max_tokens": 500, "temperature": 1}}, nil)
	if err != nil {
		return "", err
	}
	var generated struct {
		Output string `json:"Your Output"`
	}
	raw := strings.TrimSpace(result.Text)
	if start, end := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}'); start >= 0 && end >= start {
		_ = json.Unmarshal([]byte(raw[start:end+1]), &generated)
	}
	name := strings.TrimSpace(generated.Output)
	if name == "" {
		name = strings.TrimSpace(query)
	}
	if chars := []rune(name); len(chars) > 75 {
		name = string(chars[:75]) + "..."
	}
	s.Workflows.Telemetry.Activity(ctx, "generate_name", messageOperation(t, start))
	s.Store.Events.Title(ctx, messageScope(c), c.User, id, message, prompt, name, time.Since(start).Seconds())
	return name, nil
}

// Dify 1.21.1 CONVERSATION_TITLE_PROMPT.
const titlePrompt = `You are asked to generate a concise chat title by decomposing the user’s input into two parts: “Intention” and “Subject”.

1. Detect Input Language
Automatically identify the language of the user’s input (e.g. English, Chinese, Italian, Español, Arabic, Japanese, French, and etc.).

2. Generate Title
- Combine Intention + Subject into a single, as-short-as-possible phrase.
- The title must be natural, friendly, and in the same language as the input.
- If the input is a direct question to the model, you may add an emoji at the end.

3. Output Format
Return **only** a valid JSON object with these exact keys and no additional text:
{
  "Language Type": "<Detected language>",
  "Your Reasoning": "<Brief explanation in that language>",
  "Your Output": "<Intention + Subject>"
}

User Input:
`
