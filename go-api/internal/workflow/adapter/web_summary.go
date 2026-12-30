package adapter

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

const maxSummaryCalls = 64

const summaryPrompt = `You are a professional language researcher, you are interested in the language
and you can quickly aimed at the main point of an webpage and reproduce it in your own words but
retain the original meaning and keep the key points.
however, the text you got is too long, what you got is possible a part of the text.
Please summarize the text you got.
`

func (t ToolProviders) webTool(ctx context.Context, client *http.Client, args engine.Fields, emit func(provider.ToolMessage) error) (engine.Usage, error) {
	var usage engine.Usage
	url, _ := args["url"].(string)
	agent, _ := args["user_agent"].(string)
	content, err := readWebPage(ctx, client, url, agent)
	if err != nil {
		var node *engine.NodeError
		if ctx.Err() != nil {
			return usage, ctx.Err()
		}
		if errors.As(err, &node) {
			return usage, node
		}
		return usage, &engine.NodeError{Type: "ToolInvokeError", Message: "Cannot read web page"}
	}
	if url != "" && (args["generate_summary"] == true || args["generate_summary"] == "true") {
		content, usage, err = t.summarize(ctx, content)
		if err != nil {
			if ctx.Err() != nil {
				return usage, ctx.Err()
			}
			return usage, &engine.NodeError{Type: "ToolInvokeError", Message: "Cannot summarize web page"}
		}
	}
	return usage, emit(toolText(content))
}

type toolSummary struct {
	kind, name, prompt   string
	model                provider.Model
	client               nodes.ModelClient
	logs                 provider.ToolStore
	limit, calls, probes int
	usage                engine.Usage
}

var errSummaryLimit = errors.New("summary exceeded model budget")

func (t ToolProviders) summarize(ctx context.Context, content string) (string, engine.Usage, error) {
	s := toolSummary{client: t.Models, logs: t.Store, kind: "builtin", name: "webscraper", prompt: summaryPrompt}
	if s.client == nil || s.logs == nil {
		return "", s.usage, provider.ErrMissing
	}
	m, err := usecase.DefaultToolModel(ctx, t.Builtin.Owner, t.Builtin.Message, "llm", t.Resolver)
	if err != nil {
		return "", s.usage, err
	}
	s.model = m
	return s.summarize(ctx, content)
}

func (t ToolProviders) PluginSummary(ctx context.Context, scope provider.Scope, content, instruction string) (string, error) {
	m, err := t.Resolver.Resolve(ctx, scope, provider.Target{Type: "llm"})
	if err != nil {
		return "", err
	}
	if m.Tenant != scope.Tenant || m.User != scope.Account || m.Name == "" || m.Type != "llm" || m.ID.Check(m.Identifier) != nil {
		return "", provider.ErrPluginIdentity
	}
	m.AppType, m.CreatedBy = "unknown", "tool"
	prompt := summaryPrompt + "\nHere is the extra instruction you need to follow:\n<extra_instruction>\n" + instruction + "\n</extra_instruction>\n"
	s := toolSummary{model: m, client: t.Models, logs: t.Store, kind: "plugin", name: "plugin", prompt: prompt}
	result, _, err := s.summarize(ctx, content)
	return result, err
}

func (s *toolSummary) summarize(ctx context.Context, content string) (string, engine.Usage, error) {
	schema, err := s.client.Schema(ctx, s.model)
	if err != nil {
		return "", s.usage, err
	}
	if len(schema) == 0 {
		return "", s.usage, provider.ErrMissing
	}
	s.limit = provider.ContextSize(schema)
	if s.limit == 0 {
		s.limit = 2048
	}
	if s.limit < 2 {
		return "", s.usage, errSummaryLimit
	}
	tokens, err := s.count(ctx, content, false)
	if err != nil {
		return "", s.usage, err
	}
	if tokens*10 < s.limit*6 {
		return content, s.usage, nil
	}
	for {
		if s.calls >= maxSummaryCalls {
			return "", s.usage, errSummaryLimit
		}
		parts, err := s.split(ctx, content)
		if err != nil {
			return "", s.usage, err
		}
		var result strings.Builder
		for i, part := range parts {
			text, err := s.invoke(ctx, part)
			if err != nil {
				return "", s.usage, err
			}
			if i > 0 {
				result.WriteByte('\n')
			}
			result.WriteString(text)
		}
		content = result.String()
		remaining, err := s.count(ctx, content, false)
		if err != nil {
			return "", s.usage, err
		}
		if remaining*10 <= s.limit*7 {
			return content, s.usage, nil
		}
		// A model that echoes the article must not trigger unbounded paid calls.
		if remaining >= tokens {
			return "", s.usage, errSummaryLimit
		}
		tokens = remaining
	}
}

func (s *toolSummary) messages(text string, system bool) []provider.Object {
	user := provider.Object{"role": "user", "content": text, "name": nil}
	if !system {
		return []provider.Object{user}
	}
	return []provider.Object{{"role": "system", "content": s.prompt, "name": nil}, user}
}

func (s *toolSummary) count(ctx context.Context, content string, system bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if s.probes >= 256 {
		return 0, errSummaryLimit
	}
	s.probes++
	n, err := s.client.LLMTokens(ctx, s.model, s.messages(content, system), nil)
	if n < 0 {
		return 0, errSummaryLimit
	}
	return n, err
}

// Match the original character thresholds and concatenate adjacent nonblank
// lines without separators. Token checks include the system message.
func (s *toolSummary) split(ctx context.Context, content string) ([]string, error) {
	var parts []string
	var part strings.Builder
	chars := 0
	add := func(line string, n int) error {
		if chars > 0 && (chars+n)*2 >= s.limit {
			tokens, err := s.count(ctx, part.String()+line, true)
			if err != nil {
				return err
			}
			if tokens*10 > s.limit*7 {
				parts = append(parts, part.String())
				if len(parts)+s.calls >= maxSummaryCalls {
					return errSummaryLimit
				}
				part.Reset()
				chars = 0
			}
		}
		part.WriteString(line)
		chars += n
		return nil
	}
	for line := range strings.SplitSeq(content, "\n") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		n := utf8.RuneCountInString(line)
		if n*2 >= s.limit {
			for len(line) > 0 {
				tokens, err := s.count(ctx, line, true)
				if err != nil {
					return nil, err
				}
				if tokens*10 <= s.limit*7 {
					break
				}
				cut := min(n, s.limit/2)
				offset := 0
				for range cut {
					_, width := utf8.DecodeRuneInString(line[offset:])
					offset += width
				}
				if err := add(line[:offset], cut); err != nil {
					return nil, err
				}
				line, n = line[offset:], n-cut
			}
		}
		if n > 0 {
			if err := add(line, n); err != nil {
				return nil, err
			}
		}
	}
	if chars > 0 {
		parts = append(parts, part.String())
	}
	return parts, nil
}

func (s *toolSummary) invoke(ctx context.Context, text string) (string, error) {
	tokens, err := s.count(ctx, text, true)
	if err != nil {
		return "", err
	}
	req := provider.LLMRequest{Model: s.model, Messages: s.messages(text, true),
		Parameters: provider.Object{"temperature": 0.8, "top_p": 0.8}, Tools: []provider.Object{}, Stop: []string{}}
	id, err := s.logs.StartToolModel(ctx, req, s.kind, s.name, tokens)
	if err != nil {
		return "", err
	}
	s.calls++
	result, err := provider.Complete(ctx, s.client, req, nil)
	if err != nil {
		return "", err
	}
	u := mcpUsage(result.Usage, 0)
	s.usage.Prompt += u.Prompt
	s.usage.Completion += u.Completion
	if u.Total == 0 {
		u.Total = u.Prompt + u.Completion
	}
	s.usage.Total += u.Total
	if err := s.logs.FinishToolModel(ctx, s.model.Tenant, id, result); err != nil {
		return "", err
	}
	return result.Text, nil
}
