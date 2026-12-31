package interop

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestAgentMigrationPort(t *testing.T) {
	e, tenant, actor := localRBAC(t)
	ctx := t.Context()
	for _, apply := range []bool{false, true, true} {
		if _, err := e.MigrateAgentRoles(ctx, tenant, apply); err != nil {
			t.Fatal("roles", err)
		}
	}
	first, second := uuid.NewString(), uuid.NewString()
	ids := []string{first, second}
	if v, err := e.ConfiguredAgents(ctx, tenant, ids); err != nil || len(v) != 0 {
		t.Fatal("unexpected existing agents", v, err)
	}
	automatic := true
	if _, err := e.ResourceWhitelist(ctx, commercial.AccessTarget{Tenant: tenant, Actor: actor, Kind: "agent", Resource: second}, &automatic); err != nil {
		t.Fatal(err)
	}
	if v, err := e.ConfiguredAgents(ctx, tenant, ids); err != nil || len(v) != 1 || !v[second] {
		t.Fatal("missing state", v, err)
	}
	if v, err := e.ConfiguredAgents(ctx, uuid.NewString(), ids); err != nil || len(v) != 0 {
		t.Fatal("scope", v, err)
	}
}
