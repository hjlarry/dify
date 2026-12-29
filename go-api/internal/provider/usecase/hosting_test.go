package usecase

import (
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestFreeGrantRequiresVisibleBoundCredential(t *testing.T) {
	id, err := domain.ParseID("openai")
	if err != nil {
		t.Fatal(err)
	}
	target := domain.Target{Provider: id, Model: "chat", Type: "llm"}
	w := Workspace{Config: domain.NewConfiguration(), Providers: []domain.Provider{{ID: id, Declaration: domain.Object{
		"supported_model_types": []any{"llm"}, "models": []any{domain.Object{"model": "chat", "model_type": "llm"}},
	}}}}
	limit, used := int64(100), int64(0)
	w.Config.System[id] = []domain.Quota{{Binding: domain.Binding{ID: "grant", CredentialID: "linked", Valid: true}, Name: "free", Limit: &limit, Used: &used}}
	base := domain.Target{Provider: id}
	w.Config.Saved[base] = []domain.Credential{{ID: "different", Encrypted: "wrong"}}
	if _, err := w.pick(target); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal(err)
	}
	w.Config.Saved[base] = append(w.Config.Saved[base], domain.Credential{ID: "linked", Encrypted: "key"})
	selected, err := w.pick(target)
	if err != nil || selected.credential.Encrypted != "key" || selected.cost == nil || selected.cost.ProviderRow != "grant" {
		t.Fatal(err, selected.cost)
	}
	used = limit
	if _, err = w.pick(target); !errors.Is(err, commercial.ErrQuotaExceeded) {
		t.Fatal(err)
	}
}
