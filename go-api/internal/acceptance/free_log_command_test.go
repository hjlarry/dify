package acceptance_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestFreeLogCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const name = "clear-free-plan-tenant-expired-logs"
	tenant, app, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name,created_at) VALUES ($1,'one','2024-06-01'),($2,'two','2024-06-01')", tenant, other)
	pgtest.Exec(t, db, "INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site)VALUES ($1,$2,'Chat','chat',true,true)", app, tenant)
	pgtest.Exec(t, db, `WITH c AS(
 INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,updated_at)VALUES($1,'chat','Archive','{}','normal','api','2024-06-05') RETURNING id,app_id)
 INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at)
 SELECT app_id,id,'{}','private-question','[]',0,'answer',0,'USD','api','2024-06-04' FROM c,generate_series(1,2)`, app)
	pgtest.Exec(t, db, `INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 VALUES($1,gen_random_uuid(),gen_random_uuid(),'workflow','debugging','draft','succeeded','account',gen_random_uuid(),'2024-06-04')`, other)
	self := d.env
	var paid atomic.Bool
	paid.Store(true)
	d.env = append(d.env, "DEPLOYMENT_EDITION=CLOUD", "BILLING_API_URL="+archiveBilling(t, tenant, &paid), "BILLING_API_SECRET_KEY=test-billing")
	check := func(n int) {
		t.Helper()
		var got int
		if err := db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM messages)+(SELECT count(*) FROM conversations)+(SELECT count(*) FROM workflow_runs)").Scan(&got); err != nil || got != n {
			t.Fatal(got, n, err)
		}
	}
	args := []string{name, "--tenant_ids", tenant, "--batch", "1"}
	if out := d.run("worker", args...); !strings.Contains(out, `"skipped":1`) {
		t.Fatal(out)
	}
	check(4)
	paid.Store(false)
	if out := d.run("worker", append(args, "--dry-run")...); !strings.Contains(out, `"matched":3`) || !strings.Contains(out, `"files":0`) {
		t.Fatal(out)
	}
	check(4)
	out := d.run("worker", args...)
	if !strings.Contains(out, `"deleted":3`) || strings.Contains(out, "private-question") {
		t.Fatal(out)
	}
	check(1)
	paths, err := filepath.Glob(filepath.Join(d.dir, "storage", "free_plan_tenant_expired_logs", tenant, "messages", "*.json"))
	if err != nil || len(paths) != 2 {
		t.Fatal(paths, err)
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		var rows []object
		if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 || rows[0]["query"] != "private-question" {
			t.Fatal(path, err)
		}
	}
	d.env = self
	if out = d.run("worker", name, "--all-tenants"); !strings.Contains(out, `"deleted":1`) {
		t.Fatal(out)
	}
	check(0)
}
