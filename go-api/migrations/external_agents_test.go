package migrations_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/migrations"
)

func TestExternalAgentSchema(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	// Simulate upgrading a full 1.21.1 database. Existing workspace rows survive
	// and no index or constraint is created twice.
	pgtest.Exec(t, pool, `INSERT INTO external_agent_heads(agent_id,tenant_id,enabled,tracing_enabled,metadata_revision,row_version,test_display_generation,overrides,created_at,updated_at)
 VALUES(gen_random_uuid(),gen_random_uuid(),true,false,1,1,1,'{}',now(),now())`)
	pgtest.Exec(t, pool, "DELETE FROM go_schema_migrations WHERE name >= '024_external_agents.sql'")
	if err := migrations.Apply(ctx, pool, migrations.Upgrade); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM external_agent_heads WHERE enabled").Scan(&count); err != nil || count != 1 {
		t.Fatalf("preserved %d agents: %v", count, err)
	}
	pgtest.Exec(t, pool, "DELETE FROM go_schema_migrations WHERE name >= '024_external_agents.sql'")
	pgtest.Exec(t, pool, "DROP TABLE external_agent_verifications")
	if err := migrations.Apply(ctx, pool, migrations.Upgrade); err == nil || !strings.Contains(err.Error(), "incomplete External Agents schema") {
		t.Fatalf("partial schema was not rejected: %v", err)
	}
}
