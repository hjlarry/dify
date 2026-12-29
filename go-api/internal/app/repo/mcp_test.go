package repo_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestMCPIdentityAndPublishedGraph(t *testing.T) {
	ctx := t.Context()
	s, sc := fixture(t)
	var err error
	sc.App, err = s.Create(ctx, sc, domain.Metadata{Name: "workflow", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	server, err := s.SaveMCP(ctx, sc, domain.ServerUpdate{Description: "scope", Parameters: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.ResolveMCP(ctx, server.Code)
	if err != nil || id.Tenant != sc.Tenant || id.App != sc.App || id.Server != server.ID {
		t.Fatal(id, err)
	}
	draft, err := s.SaveDraft(ctx, sc, domain.Draft{Graph: json.RawMessage(`{"nodes":[{"id":"s","data":{"type":"start"}}],"edges":[]}`), Features: json.RawMessage("{}")})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.MCPPublication(ctx, id); err != nil || p.Ready() || p.Graph != "" {
		t.Fatal("exposed draft", p, err)
	}
	published, err := s.Publish(ctx, sc, domain.Mark{}, domain.PublishPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.MCPPublication(ctx, id); err != nil || !p.Ready() || p.Workflow != published.ID || p.Workflow == draft.ID || p.Description != "scope" {
		t.Fatal(p, err)
	}
	other := id
	other.Tenant = uuid.NewString()
	if _, err = s.MCPPublication(ctx, other); !errors.Is(err, domain.ErrServerMissing) {
		t.Fatal("cross-tenant", err)
	}
	if _, err = s.RefreshMCP(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if _, err = s.MCPPublication(ctx, id); !errors.Is(err, domain.ErrServerMissing) {
		t.Fatal("stale", err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE app_mcp_servers SET server_code=$1,id=gen_random_uuid() WHERE app_id=$2", id.Code, sc.App)
	if _, err = s.MCPPublication(ctx, id); !errors.Is(err, domain.ErrServerMissing) {
		t.Fatal("replacement", err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE app_mcp_servers SET tenant_id=$1 WHERE app_id=$2", other.Tenant, sc.App)
	if _, err = s.ResolveMCP(ctx, server.Code); !errors.Is(err, domain.ErrServerMissing) {
		t.Fatal("wrong tenant", err)
	}
}
