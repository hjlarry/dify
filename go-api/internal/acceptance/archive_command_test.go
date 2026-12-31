package acceptance_test

import (
	"fmt"
	"github.com/google/uuid"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) archiveCommand(args ...string) string {
	d.T.Helper()
	cmd := exec.CommandContext(d.T.Context(), filepath.Join(d.dir, "worker"), args...)
	cmd.Dir, cmd.Env = d.dir, d.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		d.T.Fatalf("archive %v: %s %v", args, out, err)
	}
	return string(out)
}

func TestWorkflowArchiveCommands(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	pgtest.Exec(t, db, `WITH runs AS(
 INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at,inputs)
 SELECT $1,gen_random_uuid(),gen_random_uuid(),'workflow','debugging','draft',case when i=3 then 'paused' else 'succeeded' end,
 'account',gen_random_uuid(),'2025-01-01','{"hidden":"unlogged"}' FROM generate_series(1,3) i RETURNING *
 )
 INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'service-api','account',created_by FROM runs`, tenant)
	var paid atomic.Bool
	paid.Store(true)
	d.env = append(d.env, "DEPLOYMENT_EDITION=CLOUD", "BILLING_API_URL="+archiveBilling(t, tenant, &paid), "BILLING_API_SECRET_KEY=test-billing")
	window := []string{"--start-from", "2025-01-01", "--end-before", "2025-02-01"}
	plan := d.archiveCommand(append([]string{"archive-workflow-runs-plan"}, window...)...)
	if !strings.Contains(plan, fmt.Sprintf("\n%s,1,2,0,1,0\n", tenant[:1])) || strings.Count(plan, "\n") != 18 {
		t.Fatal(plan)
	}
	command := append([]string{"archive-workflow-runs", "--tenant-ids", tenant}, window...)
	count := func(want int) {
		t.Helper()
		var n, r int
		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM workflow_run_archive_bundles),(SELECT count(*) FROM workflow_runs)`).Scan(&n, &r); err != nil || n != want || r != 3 {
			t.Fatal(n, r, err)
		}
	}
	dry := d.archiveCommand(append(command, "--dry-run")...)
	if !strings.Contains(dry, `"rows":4`) || strings.Contains(dry, "unlogged") {
		t.Fatal(dry)
	}
	count(0)
	d.env = append(d.env, "ARCHIVE_STORAGE_ENABLED=true", "ARCHIVE_STORAGE_ARCHIVE_BUCKET=archives", "ARCHIVE_STORAGE_ENDPOINT="+archiveObjects(t, map[string][]byte{}), "ARCHIVE_STORAGE_ACCESS_KEY=archive", "ARCHIVE_STORAGE_SECRET_KEY=local-only", "ARCHIVE_STORAGE_ADDRESS_STYLE=path", "AWS_EC2_METADATA_DISABLED=true")
	d.archiveCommand(append(command, "--batch-size", "1")...)
	count(2)
	again := d.archiveCommand(command...)
	if !strings.Contains(again, `"existing":2`) {
		t.Fatal(again)
	}
	count(2)
}
