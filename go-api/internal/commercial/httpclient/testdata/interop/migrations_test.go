package interop

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestAgentMigrationPort(t *testing.T) {
	e, _, actor := localRBAC(t)
	const tenant = "8864849c-6155-483b-8501-331e791eb906"
	ctx := t.Context()
	for i, apply := range []bool{false, true, true} {
		report, err := e.MigrateAgentRoles(ctx, tenant, apply)
		if err != nil {
			t.Fatal("roles", err)
		}
		if i == 2 {
			if len(report.Roles) != 0 || len(report.Templates) != 0 {
				t.Fatal("not idempotent", report)
			}
			continue
		}
		if len(report.Roles) == 0 || len(report.Templates) != 1 {
			t.Fatal("missing legacy rows", report)
		}
		if apply {
			for _, r := range report.Roles {
				if r.Skipped != "" || !slices.Contains(r.Removed, "agent.manage") || !slices.Contains(r.Added, "agent.create") || !slices.Contains(r.Policies, "agent.full_access") {
					t.Fatal("incomplete migration", r)
				}
				role, err := e.WorkspaceRole(ctx, tenant, actor, r.ID, "en", true)
				if err != nil || !slices.Contains(role.Keys, "skill.view") || slices.Contains(role.Keys, "agent.manage") {
					t.Fatal("unexpected keys", role, err)
				}
			}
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
