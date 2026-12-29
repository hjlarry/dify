package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestMCPConfiguration(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	other := domain.Scope{Tenant: uuid.NewString(), Account: sc.Account}
	row := domain.StoredProvider{Name: "Inventory", Icon: "{}", MCP: domain.MCPTool{Server: "inventory", URL: "encrypted", URLHash: "digest", Headers: "sealed", Tools: "[]", Timeout: 30, ReadTimeout: 300, Mode: "off"}}
	key, err := s.SaveMCPConfiguration(ctx, sc, row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveMCPConfiguration(ctx, sc, row); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err = s.SaveMCPConfiguration(ctx, other, row); err != nil {
		t.Fatal(err)
	}
	if _, err = s.MCPConfiguration(ctx, other.Tenant, key); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if err = s.RemoveMCPConfiguration(ctx, other, key); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	original, err := s.MCPConfiguration(ctx, sc.Tenant, key)
	if err != nil || original.MCP.Server != row.MCP.Server || original.MCP.Revision <= 0 || original.MCP.Headers != "sealed" {
		t.Fatal(err)
	}
	byID := domain.ToolRef{Kind: "mcp", ID: key}
	alias := domain.ToolRef{Kind: "mcp", ID: "inventory"}
	refs := []domain.ToolRef{byID, alias, {Kind: "api", ID: key}}
	icons, err := s.LogToolIcons(ctx, sc.Tenant, refs)
	if err != nil || len(icons) != 2 || icons[byID].Value != "{}" || icons[alias] != icons[byID] {
		t.Fatal(err, icons)
	}
	if icons, err = s.LogToolIcons(ctx, other.Tenant, []domain.ToolRef{byID}); err != nil || len(icons) != 0 {
		t.Fatal(err, icons)
	}
	next := original
	next.Name = "Updated"
	next.MCP.Authed = true
	next.MCP.Tools = `[{"name":"read"}]`
	if _, err = s.SaveMCPConfiguration(ctx, sc, next); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveMCPConfiguration(ctx, sc, original); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal(err)
	}
	runtime, err := s.MCPTool(ctx, sc.Tenant, "inventory")
	if err != nil || runtime.ID != key || !runtime.Authed || runtime.Name != "Updated" || runtime.Tools != next.MCP.Tools {
		t.Fatal("runtime missed update", err)
	}
	after, err := s.MCPConfiguration(ctx, sc.Tenant, key)
	if err != nil || after.MCP.Revision <= original.MCP.Revision {
		t.Fatal(err)
	}
	after.MCP.Credentials = "sealed-token"
	rev, err := s.SaveMCPAuthorization(ctx, sc.Tenant, after.MCP)
	if err != nil || rev <= after.MCP.Revision {
		t.Fatal("save token", err)
	}
	if _, err = s.SaveMCPAuthorization(ctx, sc.Tenant, after.MCP); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal("stale authorization", err)
	}
	after.MCP.Revision = rev
	if _, err = s.SaveMCPAuthorization(ctx, other.Tenant, after.MCP); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal("foreign authorization", err)
	}
	after.UploadedIcon, after.Icon = true, uuid.NewString()
	if _, err = s.SaveMCPConfiguration(ctx, sc, after); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	if err = s.RemoveMCPConfiguration(ctx, sc, key); err != nil {
		t.Fatal(err)
	}
	if _, err = s.MCPTool(ctx, sc.Tenant, "inventory"); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}
