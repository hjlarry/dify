package adapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type webModels struct {
	provider.ToolStore
	t                 *testing.T
	size              int
	reply             string
	texts             []string
	started, finished int
	fail, foreign     bool
}

func (w *webModels) Resolve(_ context.Context, scope provider.Scope, target provider.Target) (provider.Model, error) {
	if scope.Account != "" || scope.Tenant != "tenant" || target != (provider.Target{Type: "llm"}) {
		w.t.Fatal(scope, target)
	}
	if w.foreign {
		scope.Tenant = "other"
	}
	return provider.Model{Dispatch: provider.Dispatch{Tenant: scope.Tenant, ID: provider.ID{Plugin: "org/demo", Name: "demo"}}, Name: "chat", Type: "llm"}, nil
}
func (w *webModels) Schema(_ context.Context, m provider.Model) (provider.Object, error) {
	if m.App != "app" || m.User != "user" || m.CreatedBy != "tool" || m.Message != "message" || m.AppType != "workflow" {
		w.t.Fatal(m)
	}
	return provider.Object{"model_properties": provider.Object{"context_size": w.size}}, nil
}
func (w *webModels) LLMTokens(_ context.Context, _ provider.Model, msgs, tools []provider.Object) (int, error) {
	n := utf8.RuneCountInString(msgs[len(msgs)-1]["content"].(string))
	if len(msgs) > 1 {
		if msgs[0]["content"] != summaryPrompt || msgs[0]["role"] != "system" {
			w.t.Fatal(msgs)
		}
		n += 2
	}
	return n, nil
}
func (w *webModels) StartToolModel(_ context.Context, r provider.LLMRequest, kind, name string, tokens int) (string, error) {
	if kind != "builtin" || name != "webscraper" || tokens != utf8.RuneCountInString(r.Messages[1]["content"].(string))+2 || r.Stream || r.Parameters["temperature"] != 0.8 || r.Parameters["top_p"] != 0.8 {
		w.t.Fatal(r, tokens)
	}
	w.started++
	return "log", nil
}
func (w *webModels) FinishToolModel(_ context.Context, tenant, id string, result provider.ModelResult) error {
	if tenant != "tenant" || id != "log" || result.Text != w.reply || result.Usage["prompt_tokens"] != 3 {
		w.t.Fatal(tenant, id, result)
	}
	w.finished++
	return nil
}
func (w *webModels) InvokeLLM(_ context.Context, r provider.LLMRequest, emit func(provider.Chunk) error) error {
	if w.started != w.finished+1 {
		w.t.Fatal("missing prompt log")
	}
	w.texts = append(w.texts, r.Messages[1]["content"].(string))
	if w.fail {
		return errors.New("sensitive upstream error")
	}
	var chunk provider.Chunk
	chunk.Delta.Message = provider.Object{"content": w.reply}
	chunk.Delta.Usage = provider.Object{"prompt_tokens": 3, "completion_tokens": 2}
	return emit(chunk)
}

func (w *webModels) tools() ToolProviders {
	tools := localTools()
	tools.Builtin.Owner.Role = "end-user"
	tools.Builtin.Message = "message"
	tools.Models, tools.Resolver, tools.Store = w, w, w
	return tools
}

func TestBundledWebSummary(t *testing.T) {
	ctx := t.Context()
	w := &webModels{t: t, size: 20, reply: "摘"}
	article := strings.Repeat("文", 24)
	if text, u, err := w.tools().summarize(ctx, "short"); err != nil || text != "short" || u != (engine.Usage{}) || w.started != 0 {
		t.Fatal(text, u, err)
	}
	text, u, err := w.tools().summarize(ctx, article)
	if err != nil || text != "摘\n摘\n摘" || u != (engine.Usage{Prompt: 9, Completion: 6, Total: 15}) || w.finished != 3 || !slices.Equal(w.texts, []string{strings.Repeat("文", 10), strings.Repeat("文", 10), "文文文文"}) {
		t.Fatal(text, u, err, w.texts)
	}
	w = &webModels{t: t, size: 20, reply: "12345"}
	text, u, err = w.tools().summarize(ctx, article)
	if err != nil || text != "12345\n12345" || u.Total != 25 || !slices.Equal(w.texts[3:], []string{"1234512345", "12345"}) {
		t.Fatal(text, u, err, w.texts)
	}
	w = &webModels{t: t, size: 20, reply: "ok"}
	text, _, err = w.tools().summarize(ctx, "abc\n  \ndefghijk")
	if err != nil || text != "ok" || !slices.Equal(w.texts, []string{"abcdefghijk"}) {
		t.Fatal(text, w.texts, err)
	}
	w = &webModels{t: t, size: 20, reply: article}
	if _, _, err := w.tools().summarize(ctx, article); !errors.Is(err, errSummaryLimit) || w.started != 3 {
		t.Fatal(w.started, err)
	}
	w = &webModels{t: t, size: 20}
	if _, _, err := w.tools().summarize(ctx, strings.Repeat("a", 650)); !errors.Is(err, errSummaryLimit) || w.started != 0 {
		t.Fatal(w.started, err)
	}
	w = &webModels{t: t, size: 20, foreign: true}
	if _, _, err := w.tools().summarize(ctx, article); !errors.Is(err, provider.ErrPluginIdentity) || w.started != 0 {
		t.Fatal(err)
	}
}

func TestBundledWebTool(t *testing.T) {
	ctx := t.Context()
	w := &webModels{t: t, size: 20, reply: "summary"}
	tools := w.tools()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/plain")
		_, _ = rw.Write([]byte("abcdefghijkl"))
	}))
	defer server.Close()
	var out []string
	emit := func(m provider.ToolMessage) error { out = append(out, m.Message["text"].(string)); return nil }
	binding, err := tools.Resolve(ctx, nodes.ToolSpec{Provider: "builtin", ID: "webscraper", Name: "webscraper"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = binding.Invoke(ctx, engine.Fields{"generate_summary": true}, emit); err != nil {
		t.Fatal(err)
	}
	for _, summary := range []any{"false", true} {
		_, err = tools.webTool(ctx, server.Client(), engine.Fields{"url": server.URL, "generate_summary": summary}, emit)
		if err != nil {
			t.Fatal(err)
		}
	}
	if w.finished != 1 || !slices.Equal(out, []string{"Please input url", "abcdefghijkl", "summary"}) {
		t.Fatal(w.finished, out)
	}
	w.fail = true
	_, err = tools.webTool(ctx, server.Client(), engine.Fields{"url": server.URL, "generate_summary": "true"}, emit)
	var node *engine.NodeError
	if !errors.As(err, &node) || node.Type != "ToolInvokeError" || strings.Contains(err.Error(), "sensitive") || w.started != 2 || w.finished != 1 || len(out) != 3 {
		t.Fatal(w.started, w.finished, err, out)
	}
}
