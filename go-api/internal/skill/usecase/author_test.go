package usecase

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

type authorFixture struct {
	assets
	draft                domain.Draft
	targets              []provider.Target
	calls                []provider.LLMRequest
	edits                []domain.Change
	reply                string
	empty, fail, partial bool
}

func (f *authorFixture) Draft(context.Context, domain.Scope, string) (domain.Draft, error) {
	return f.draft, nil
}
func (f *authorFixture) ApplyPlan(_ context.Context, _ domain.Scope, d domain.Draft, edits []domain.Change) (domain.Draft, error) {
	f.edits = edits
	return d, nil
}
func (f *authorFixture) Resolve(_ context.Context, scope provider.Scope, target provider.Target) (provider.Model, error) {
	f.targets = append(f.targets, target)
	model := provider.Model{Dispatch: provider.Dispatch{Tenant: scope.Tenant, User: scope.Account, ID: target.Provider}, Type: target.Type, Name: target.Model}
	if model.Name == "" {
		model.Name = "default"
	}
	return model, nil
}
func (f *authorFixture) Schema(context.Context, provider.Model) (provider.Object, error) {
	return provider.Object{"features": []any{"vision"}}, nil
}

func (f *authorFixture) InvokeLLM(ctx context.Context, req provider.LLMRequest, send func(provider.Chunk) error) error {
	f.calls = append(f.calls, req)
	var chunk provider.Chunk
	if req.Stream && f.empty {
		return nil
	}
	if f.fail {
		return errors.New("private provider message")
	}
	if strings.HasPrefix(req.Messages[0]["content"].(string), "You generate concise") {
		chunk.Delta.Message = provider.Object{"content": `{"suggested_replies":["Review name","Try a different input"]}`}
		return send(chunk)
	}
	chunk.Delta.Message = provider.Object{"content": f.reply, "reasoning_content": "event A"}
	if err := send(chunk); err != nil {
		return err
	}
	if f.partial {
		return provider.ErrProtocol
	}
	return nil
}

func TestSkillAuthor(t *testing.T) {
	d, err := domain.NewDraft(domain.Create{})
	if err != nil {
		t.Fatal(err)
	}
	f := &authorFixture{draft: d, empty: true, assets: assets{"a": "image"}, reply: `<think>event B</think>{"reply":"Got it","suggested_name":"test-draft","suggested_display_name":"Test Draft"}`}
	author := Author{Store: f, Models: f, Client: f}
	in := domain.Assist{Message: "help", Model: &domain.AssistModel{Provider: "openai", Model: "vision", Settings: map[string]any{"temperature": 0.2}}, Attachments: []domain.Attachment{{Tool: "a", Name: "i.png"}}}
	var events []string
	var mid string
	err = author.Stream(t.Context(), domain.Scope{Tenant: "t", Account: "a"}, d.ID, in, func(raw any) error {
		e := raw.(Event)
		if mid == "" {
			mid = e["id"].(string)
		}
		if e["id"] != mid {
			t.Fatal(e)
		}
		events = append(events, e["event"].(string))
		if e["stage"] != nil {
			events = append(events, e["stage"].(string))
		}
		if e["suggestions"] != nil && !slices.Equal(e["suggestions"].([]string), []string{"Try a different input"}) {
			t.Fatal(e)
		}
		return nil
	})
	want := []string{"skill_assistant_progress", "reading_draft", "skill_assistant_progress", "generating_plan", "skill_assistant_reasoning_chunk", "skill_assistant_reasoning_chunk", "skill_assistant_name_suggestion", "message", "skill_assistant_suggestions", "skill_assistant_progress", "applying_changes", "skill_assistant_progress", "updating_editor", "skill_detail_updated", "message_end"}
	if err != nil || !slices.Equal(events, want) || len(f.edits) != 1 || f.edits[0].Path != domain.Readme {
		t.Fatal(events, f.edits, err)
	}
	if len(f.calls) != 3 || !f.calls[0].Stream || f.calls[1].Stream || f.calls[2].Stream || f.calls[0].CreatedBy != "skill_builder" || f.calls[1].Parameters["temperature"] != 0.2 || f.targets[0].Provider.Plugin != "langgenius/openai" {
		t.Fatal(f.calls)
	}
	parts := f.calls[0].Messages[1]["content"].([]provider.Object)
	if len(parts) != 2 || parts[1]["type"] != "image" || !strings.Contains(parts[0]["data"].(string), "<authoring_stage>scenario") {
		t.Fatal(parts)
	}
}

func TestSkillAuthorFailure(t *testing.T) {
	for _, tc := range []struct {
		f     authorFixture
		calls int
		code  string
	}{
		{authorFixture{reply: `{"operations":[{"operation":"delete","path":"outside"}]}`}, 1, "invalid_skill_assistant_response"},
		{authorFixture{reply: `{"reply":"OK"}`, partial: true}, 1, "skill_assistant_failed"},
		{authorFixture{fail: true}, 2, "skill_assistant_failed"},
	} {
		f := &tc.f
		a := Author{Store: f, Models: f, Client: f}
		var last Event
		err := a.Stream(t.Context(), domain.Scope{}, "id", domain.Assist{Message: "hello"}, func(v any) error { last = v.(Event); return nil })
		if err != nil || len(f.calls) != tc.calls || last["code"] != tc.code || last["event"] != "error" || len(f.edits) != 0 || strings.Contains(last["message"].(string), "private") {
			t.Fatal(last, len(f.calls), err)
		}
	}
	f := &authorFixture{reply: `{"reply":"ok","suggestions":["try a"]}`}
	a := Author{Store: f, Models: f, Client: f}
	n := 0
	err := a.Stream(t.Context(), domain.Scope{}, "id", domain.Assist{}, func(any) error {
		n++
		if n == 3 {
			return context.Canceled
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || n != 3 || len(f.calls) != 1 || len(f.edits) != 0 {
		t.Fatal(err, n, len(f.calls))
	}
}
