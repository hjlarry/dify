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

type webSummary struct {
	model                provider.Model
	client               nodes.ModelClient
	logs                 provider.ToolStore
	limit, calls, probes int
	usage                engine.Usage
}

var errSummaryLimit = errors.New("web summary exceeded model budget")

func (t ToolProviders) summarize(ctx context.Context, content string) (string, engine.Usage, error) {
	s := webSummary{client: t.Models, logs: t.Store}
	if s.client == nil || s.logs == nil {
		return "", s.usage, provider.ErrMissing
	}
	m, err := usecase.DefaultToolModel(ctx, t.Builtin.Owner, t.Builtin.Message, "llm", t.Resolver)
	if err != nil {
		return "", s.usage, err
	}
	s.model = m
	schema, err := s.client.Schema(ctx, m)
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

func summaryMessages(text string, system bool) []provider.Object {
	user := provider.Object{"role": "user", "content": text, "name": nil}
	if !system {
		return []provider.Object{user}
	}
	return []provider.Object{{"role": "system", "content": summaryPrompt, "name": nil}, user}
}

func (s *webSummary) count(ctx context.Context, content string, system bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if s.probes >= 256 {
		return 0, errSummaryLimit
	}
	s.probes++
	n, err := s.client.LLMTokens(ctx, s.model, summaryMessages(content, system), nil)
	if n < 0 {
		return 0, errSummaryLimit
	}
	return n, err
}

// Match the original character thresholds and concatenate adjacent nonblank
// lines without separators. Token checks include the system message.
func (s *webSummary) split(ctx context.Context, content string) ([]string, error) {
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

func (s *webSummary) invoke(ctx context.Context, text string) (string, error) {
	tokens, err := s.count(ctx, text, true)
	if err != nil {
		return "", err
	}
	req := provider.LLMRequest{Model: s.model, Messages: summaryMessages(text, true),
		Parameters: provider.Object{"temperature": 0.8, "top_p": 0.8}, Tools: []provider.Object{}, Stop: []string{}}
	id, err := s.logs.StartToolModel(ctx, req, "builtin", "webscraper", tokens)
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
