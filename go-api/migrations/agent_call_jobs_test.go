package migrations_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/migrations"
)

func TestAgentCallRecoveryUpgrade(t *testing.T) {
	for _, mode := range []string{migrations.Upgrade, migrations.Coexist} {
		t.Run(mode, func(t *testing.T) {
			db := pgtest.Open(t)
			ctx := t.Context()
			pgtest.Exec(t, db, `DELETE FROM go_schema_migrations WHERE name >= '025_agent_call_jobs.sql';
 DROP TABLE go_agent_call_jobs;
 INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,material_ids,status,created_at,event_cursor)
 SELECT gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),'dify',gen_random_uuid(),'demo','fp','[]','running',now(),'3-2'`)
			if mode == migrations.Coexist {
				pgtest.Exec(t, db, `CREATE TABLE human_input_contact_identities(id uuid PRIMARY KEY);
UPDATE go_schema_migrations SET name='002_resume_knowledge.sql.deferred' WHERE name='002_resume_knowledge.sql'`)
			}
			if err := migrations.Apply(ctx, db, mode); err != nil {
				t.Fatal(err)
			}
			var adopted bool
			if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM go_agent_call_jobs WHERE event_cursor='3-2')`).Scan(&adopted); err != nil || adopted != (mode == migrations.Upgrade) {
				t.Fatalf("adopted prior call %t: %v", adopted, err)
			}
		})
	}
}
