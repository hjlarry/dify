package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"strings"
	"testing"
)

type testGenerator struct {
	reply string
	last  provider.LLMRequest
}

func (g *testGenerator) Resolve(ctx context.Context, s provider.Scope, t provider.Target) (provider.Model, error) {
	if s.Tenant != "tenant" || s.Account != "account" || t.Type != "llm" {
		return provider.Model{}, provider.ErrInvalid
	}
	model := provider.Model{Dispatch: provider.Dispatch{Tenant: s.Tenant, ID: t.Provider}, Type: t.Type, Name: t.Model}
	if model.Name == "" {
		model.Name = "default"
	}
	return model, nil
}
func (g *testGenerator) InvokeLLM(ctx context.Context, r provider.LLMRequest, emit func(provider.Chunk) error) error {
	g.last = r
	for _, text := range strings.Split(g.reply, "|") {
		var chunk provider.Chunk
		chunk.Delta.Message = provider.Object{"content": text}
		if err := emit(chunk); err != nil {
			return err
		}
	}
	return nil
}

func TestIndexGenerationRequests(t *testing.T) {
	g := &testGenerator{reply: "préface\nQ1: 你好 \n A1: 回|答\n    更多\nQ2: 测试\nA2: 内容 "}
	s := &Service{Models: g, Generator: g}
	a := domain.Scope{Tenant: "tenant", Account: "account"}
	pairs, err := s.questions(t.Context(), a, "文档", "中文")
	r := g.last
	if err != nil || len(pairs) != 2 || pairs[0].Question != "你好" || pairs[0].Answer != "回答\n更多" || pairs[1].Answer != "内容" || r.Name != "default" || r.Stream || r.Parameters["max_tokens"] != 2000 || r.Messages[1]["content"] != "文档" || !strings.Contains(domain.Text(r.Messages[0]["content"]), "中文") {
		t.Fatal(pairs, err)
	}
	g.reply = " <think>internal</THINK>  可见\n\n\n结果 <think foo=\"true\">unfinished"
	config := domain.Object{"enable": true, "model_provider_name": "test", "model_name": "small", "summary_prompt": "custom {language}"}
	text, err := s.summarize(t.Context(), a, "words", "中文", config)
	if err != nil || text != "可见\n\n结果" || g.last.Name != "small" || g.last.Messages[0]["content"] != "custom {language}\nwords" {
		t.Fatal(text, err)
	}
	delete(config, "summary_prompt")
	g.reply = "<think>nothing</think>"
	text, err = s.summarize(t.Context(), a, "words", "中文", config)
	if err != nil || text != "" || !strings.Contains(domain.Text(g.last.Messages[0]["content"]), "中文") {
		t.Fatal(text, err)
	}
}
func (*testGenerator) Schema(context.Context, provider.Model) (domain.Object, error) {
	return domain.Object{}, nil
}
