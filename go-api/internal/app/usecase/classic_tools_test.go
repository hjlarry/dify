package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type knownForm struct{ ClassicCatalog }

func (knownForm) ClassicToolForm(_ context.Context, sc provider.Scope, app string, ref provider.ToolRef, name, credential string) (map[string]provider.Field, error) {
	if sc.Tenant != "tenant" || sc.Account != "editor" || app != "chat" || ref.ID != "local" || name != "lookup" {
		return nil, provider.ErrMissing
	}
	return map[string]provider.Field{"url": {Key: "url"}, "key": {Key: "key", Secret: true}, "pin": {Key: "pin", Secret: true}}, nil
}

// A deterministic vault lets this test distinguish reuse from resealing.
type countingVault struct{ writes int }

func (v *countingVault) Encrypt(_ context.Context, tenant string, params provider.Credentials, secrets []string) (string, error) {
	out := maps.Clone(params)
	for _, k := range secrets {
		v.writes++
		out[k] = tenant + ":" + params[k].(string)
	}
	b, err := json.Marshal(out)
	return string(b), err
}
func (v *countingVault) Decrypt(_ context.Context, tenant, raw string, secrets []string) (provider.Credentials, error) {
	out, err := provider.ParseCredentials(raw)
	if err != nil {
		return nil, err
	}
	for _, k := range secrets {
		if t, ok := out[k].(string); ok {
			clear, ok := strings.CutPrefix(t, tenant+":")
			if !ok {
				return nil, provider.ErrCredentials
			}
			out[k] = clear
		}
	}
	return out, nil
}

func TestClassicParameterEdits(t *testing.T) {
	vault := &countingVault{}
	s := Service{Classic: knownForm{}, Vault: vault}
	ctx := t.Context()
	sc := domain.Scope{Tenant: "tenant", Account: "editor", App: "chat"}
	agent := func(id, key, pin string) map[string]any {
		return map[string]any{"tools": []any{map[string]any{
			"tool_name": "lookup", "provider_id": id, "provider_type": "builtin", "tool_parameters": map[string]any{"url": "a", "key": key, "pin": pin}}}}
	}
	params := func(mode map[string]any) map[string]any {
		return provider.ToolObjects(mode["tools"])[0]["tool_parameters"].(map[string]any)
	}
	original := agent("local", "密钥1234好啊", "密码")
	if err := s.SealClassicTools(ctx, sc, nil, original); err != nil || vault.writes != 2 {
		t.Fatal(err)
	}
	visible := func(mode map[string]any) map[string]any {
		raw, _ := json.Marshal(mode)
		cfg := domain.View{"agent_mode": json.RawMessage(raw)}
		s.maskClassicTools(ctx, sc, domain.View{"model_config": cfg})
		return params(cfg["agent_mode"].(map[string]any))
	}
	params(original)["removed"] = "hidden"
	safe := visible(original)
	if safe["key"] != "密钥****好啊" || safe["pin"] != "**" || safe["url"] != "a" || safe["removed"] != nil {
		t.Fatal(safe)
	}
	edit := agent("local", "密钥****好啊", "new")
	if err := s.SealClassicTools(ctx, sc, original, edit); err != nil || vault.writes != 3 || params(edit)["key"] != params(original)["key"] || visible(edit)["pin"] != "***" {
		t.Fatal(err)
	}
	stale := agent("local", "密钥****好啊", "**")
	if err := s.SealClassicTools(ctx, sc, edit, stale); !errors.Is(err, provider.ErrCredentialChanged) {
		t.Fatal(err)
	}
	missing := agent("gone", "private", "123")
	if len(visible(missing)) != 0 || len(visible(agent("local", "bad", "bad"))) != 0 {
		t.Fatal("unresolved parameters visible")
	}
	if err := s.SealClassicTools(ctx, sc, nil, missing); err == nil {
		t.Fatal("unavailable tool accepted")
	}
	if err := s.SealClassicTools(ctx, sc, nil, stale); !errors.Is(err, provider.ErrCredentialChanged) {
		t.Fatal(err)
	}
	params(stale)["unknown"] = "new"
	if err := s.SealClassicTools(ctx, sc, nil, stale); err == nil {
		t.Fatal("unknown parameter accepted")
	}
}
