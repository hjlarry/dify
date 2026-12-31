package usecase

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestInitialModels(t *testing.T) {
	want := []domain.InitialModel{{Type: "llm", Provider: "openai", Model: "chat:latest"}, {Type: "text-embedding", Provider: "acme/example/embed", Model: "embedding"}}
	got, auto, err := initialModels(" , llm : openai : chat:latest, text-embedding:acme/example/embed:embedding ,")
	if err != nil || auto || !reflect.DeepEqual(got, want) {
		t.Fatal(got, auto, err)
	}
	for _, bad := range []string{"llm:o", "llm::test", ":p:m", "llm:p: ", "llm:o:a, llm:x:b"} {
		if models, auto, err := initialModels(bad); err == nil || auto || len(models) > 0 {
			t.Fatal(bad, models, auto, err)
		}
	}
	for _, bad := range []string{"unknown:p:m", "tts:p:" + strings.Repeat("字", 256)} {
		models, automatic, err := initialModels(bad + ", text-embedding:acme/example/embed:embedding")
		if !errors.Is(err, domain.ErrInvalid) || !automatic || !reflect.DeepEqual(models, want[1:]) {
			t.Fatal(models, automatic, err)
		}
	}
	if models, automatic, err := initialModels(" , "); err != nil || !automatic || len(models) > 0 {
		t.Fatal(models, automatic, err)
	}
	// Explicit model configuration does not need credentials or a daemon call.
	s := Service{Auth: &accounts.Console{}}
	s.Auth.Config.DefaultModels = "llm:openai:chat:latest"
	if models, err := s.workspaceDefaults(context.Background(), "workspace"); err != nil || !reflect.DeepEqual(models, want[:1]) {
		t.Fatal(models, err)
	}
}

type availableModels struct {
	domain.Store
	config domain.Configuration
	saved  bool
}

func (a availableModels) Read(context.Context, domain.Scope) (domain.Configuration, error) {
	return a.config, nil
}
func (a availableModels) HasDefaultLLM(context.Context, string) (bool, error) { return a.saved, nil }

type initialCatalog struct {
	Daemon
	p domain.Provider
}

func (a initialCatalog) Providers(context.Context, string) ([]domain.Provider, error) {
	return []domain.Provider{a.p}, nil
}

func TestInitialAvailableLLM(t *testing.T) {
	p := domain.Provider{ID: domain.ID{Plugin: "acme/llm", Name: "text"}, Declaration: domain.Object{"models": []any{
		domain.Object{"model": "legacy", "model_type": "llm", "deprecated": true},
		domain.Object{"model": "disabled", "model_type": "llm"},
		domain.Object{"model": "first", "model_type": "llm"},
		domain.Object{"model": "second", "model_type": "llm"},
	}}}
	ctx := t.Context()
	a := &availableModels{config: domain.NewConfiguration()}
	s := Service{Store: a, Daemon: initialCatalog{p: p}, Auth: &accounts.Console{}}
	if models, err := s.workspaceDefaults(ctx, "w"); err != nil || len(models) != 0 {
		t.Fatal(models, err)
	}
	target := domain.Target{Provider: p.ID}
	a.config.Enabled[domain.Target{Provider: p.ID, Type: "llm", Model: "disabled"}] = false
	a.config.Saved[target] = []domain.Credential{{ID: "credential"}}
	a.config.Custom[target] = domain.Binding{Valid: true, CredentialID: "credential"}
	models, err := s.workspaceDefaults(ctx, "w")
	if err != nil || len(models) != 1 || !models[0].Automatic || models[0].Model != "first" {
		t.Fatal(models, err)
	}
	a.saved = true
	s.Daemon = nil
	if models, err := s.workspaceDefaults(ctx, "w"); err != nil || len(models) != 0 {
		t.Fatal(models, err)
	}
}
