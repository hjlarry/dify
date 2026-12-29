package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestCustomAPIToolStorage(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	other := domain.Scope{Tenant: uuid.NewString(), Account: sc.Account}
	p := domain.StoredProvider{Name: "api", Icon: "{}", Labels: []string{"search"}, API: domain.APITool{Schema: "{}", SchemaType: "openapi", Tools: "[]", Credentials: "sealed"}}
	for _, scope := range []domain.Scope{sc, other} {
		if err := s.SaveAPI(ctx, scope, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveAPI(ctx, sc, p, nil); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	row, err := s.CustomAPI(ctx, sc.Tenant, p.Name)
	if err != nil || len(row.Labels) != 1 || row.API.Credentials != "sealed" {
		t.Fatal(err)
	}
	ref := domain.ToolRef{Kind: "api", ID: row.ID}
	for _, scope := range []domain.Scope{sc, other} {
		icons, err := s.LogToolIcons(ctx, scope.Tenant, []domain.ToolRef{ref})
		icon, ok := icons[ref]
		if err != nil || ok != (scope == sc) || ok && icon.Value != row.Icon {
			t.Fatal(err, icons)
		}
	}
	p.Name = "renamed"
	p.API.Credentials = "changed"
	p.Labels = []string{"query", "query"}
	if err := s.SaveAPI(ctx, other, p, &row); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal(err)
	}
	if err := s.SaveAPI(ctx, sc, p, &row); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAPI(ctx, sc, p, &row); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal(err)
	}
	read, err := s.APITool(ctx, sc.Tenant, row.ID)
	if err != nil || read.Credentials != "changed" || read.Name != "renamed" {
		t.Fatal("id changed during rename", err)
	}
	saved, err := s.CustomAPI(ctx, sc.Tenant, p.Name)
	if err != nil || len(saved.Labels) != 1 || saved.Labels[0] != "query" {
		t.Fatal(err)
	}
	old := saved
	p.API.Credentials = "new"
	if err = s.SaveAPI(ctx, sc, p, &saved); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveAPI(ctx, sc, p, &old); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal(err)
	}
	if err = s.RemoveAPI(ctx, sc, p.Name); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CustomAPI(ctx, sc.Tenant, p.Name); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err = s.CustomAPI(ctx, other.Tenant, "api"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM tool_label_bindings WHERE tool_id=$1", row.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal("dangling labels", err)
	}
}
