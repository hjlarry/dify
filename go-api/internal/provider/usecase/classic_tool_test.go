package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type dynamicToolForms struct {
	Daemon
	runtime bool
	missing bool
	calls   int
}

func (d *dynamicToolForms) ToolProvider(_ context.Context, tenant string, id domain.ID) (domain.ToolProvider, error) {
	if tenant != "tenant" {
		return domain.ToolProvider{}, domain.ErrMissing
	}
	return domain.ToolProvider{ID: id, Identifier: "langgenius/demo:1.0.0@unit", Declaration: Object{"tools": []any{
		Object{"identity": Object{"name": "search"}, "has_runtime_parameters": d.runtime, "parameters": []any{
			Object{"form": "form", "type": "string", "name": "token"},
			Object{"form": "form", "type": "string", "name": "url"},
			Object{"form": "llm", "type": "string", "name": "query"},
		}},
	}}}, nil
}
func (d *dynamicToolForms) ToolParameters(_ context.Context, req domain.ToolRequest) ([]Object, error) {
	d.calls++
	if d.missing || req.Tenant != "tenant" || req.User != "editor" || req.App != "app" || req.Tool != "search" {
		return nil, domain.ErrProtocol
	}
	return []Object{{"name": "token", "form": "form", "type": "secret-input"}, {"name": "other", "form": "form", "type": "secret-input"}}, nil
}

func TestClassicToolForm(t *testing.T) {
	d := &dynamicToolForms{}
	svc := Service{Daemon: d}
	sc := domain.Scope{Tenant: "tenant", Account: "editor"}
	ref := domain.ToolRef{Kind: "builtin", ID: "demo"}
	form := func(name string) (map[string]domain.Field, error) {
		return svc.ClassicToolForm(t.Context(), sc, "app", ref, name, "")
	}
	fields, err := form("search")
	if err != nil || len(fields) != 2 || fields["token"].Secret || d.calls != 0 {
		t.Fatal(fields, err)
	}
	d.runtime = true
	fields, err = form("search")
	if err != nil || len(fields) != 3 || !fields["token"].Secret || !fields["other"].Secret || fields["url"].Key != "url" || d.calls != 1 {
		t.Fatal(fields, err)
	}
	d.missing = true
	if fields, err = form("search"); fields != nil || !errors.Is(err, domain.ErrProtocol) {
		t.Fatal(fields, err)
	}
	if fields, err = form("missing"); fields != nil || !errors.Is(err, domain.ErrMissing) {
		t.Fatal(fields, err)
	}
	ref.ID = "different-provider"
	if fields, err = form("search"); fields != nil || !errors.Is(err, domain.ErrPluginIdentity) {
		t.Fatal(fields, err)
	}
}
