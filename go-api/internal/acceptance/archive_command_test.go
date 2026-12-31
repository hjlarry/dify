package acceptance_test

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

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
	pgtest.Exec(t, db, "DELETE FROM workflow_run_archive_bundles")
	backfill := []string{"backfill-workflow-run-archive-bundles", "--year", "2025", "--month", "1"}
	previewCatalog := d.archiveCommand(append(backfill, "--tenant-prefixes", tenant[:1], "--dry-run")...)
	if !strings.Contains(previewCatalog, `"bundles_processed":2`) || !strings.Contains(previewCatalog, `"bundles_upserted":0`) {
		t.Fatal(previewCatalog)
	}
	count(0)
	d.archiveCommand(append(backfill, "--tenant-ids", tenant, "--limit", "1")...)
	count(1)
	catalog := d.archiveCommand(backfill...)
	if !strings.Contains(catalog, `"bundles_upserted":2`) {
		t.Fatal(catalog)
	}
	count(2)
	var first, last string
	if err := db.QueryRow(t.Context(), "SELECT min(id::text),max(id::text) FROM workflow_run_archive_bundles").Scan(&first, &last); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		var n, l, p int
		if err := db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM workflow_runs),(SELECT count(*) FROM workflow_app_logs),(SELECT count(*) FROM workflow_runs WHERE status='paused')").Scan(&n, &l, &p); err != nil || n != want || l != want || p != 1 {
			t.Fatal(n, l, p, err)
		}
	}
	remove := []string{"delete-archived-workflow-runs", "--tenant-ids", tenant, "--target-month", "2025-01", "--limit", "1", "--run-shard-index", "0", "--run-shard-total", "1"}
	preview := d.archiveCommand(append(remove, "--dry-run", "--all-pages")...)
	if !strings.Contains(preview, `"preview_next_catalog_id":"`+last+`"`) || !strings.Contains(preview, `"next_catalog_id":""`) || !strings.Contains(preview, `"pages":2`) {
		t.Fatal(preview)
	}
	check(3)
	page := d.archiveCommand(remove...)
	if !strings.Contains(page, `"next_catalog_id":"`+first+`"`) {
		t.Fatal(page)
	}
	check(2)
	d.archiveCommand(append(remove, "--after-catalog-id", first, "--all-pages")...)
	check(1)
	if out := d.archiveCommand(append(remove, "--all-pages")...); !strings.Contains(out, `"unchanged":2`) {
		t.Fatal(out)
	}
	restore := []string{"restore-workflow-runs", "--target-month", "2025-01"}
	d.archiveCommand(append(restore, "--dry-run")...)
	check(1)
	if out := d.archiveCommand(restore...); !strings.Contains(out, `"rows":4`) || strings.Contains(out, "unlogged") {
		t.Fatal(out)
	}
	check(3)
	if out := d.archiveCommand(restore...); !strings.Contains(out, `"unchanged":2`) {
		t.Fatal(out)
	}
	count(2)
}

func TestWorkflowArchiveLegacyCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	run, tenant, app, flow := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `WITH r AS (
 INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at,inputs)
 VALUES ($1,$2,$3,$4,'workflow','debugging','draft','succeeded','account',gen_random_uuid(),'2025-02-01','{"value":"雪"}') RETURNING *)
 INSERT INTO workflow_archive_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_by_role,created_by,run_version,run_status,run_triggered_from,run_created_at)
 SELECT tenant_id,app_id,workflow_id,id,created_by_role,created_by,version,status,triggered_from,created_at FROM r`, run, tenant, app, flow)
	var line []byte
	if err := db.QueryRow(t.Context(), `SELECT (to_jsonb(r)-'task_id'-'stop_requested_at'-'agent_calls_closed_at'-'connection_context')::text FROM workflow_runs r`).Scan(&line); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	member := func(name string, data []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	tables := object{}
	for _, table := range []string{"workflow_runs", "workflow_app_logs", "workflow_node_executions", "workflow_node_execution_offload", "workflow_pauses", "workflow_pause_reasons", "workflow_trigger_logs"} {
		var body []byte
		n := 0
		if table == "workflow_runs" {
			body = append(line, 10)
			n = 1
		}
		member(table+".jsonl", body)
		tables[table] = object{"row_count": n, "checksum": fmt.Sprintf("%x", md5.Sum(body)), "size_bytes": len(body)}
	}
	meta, err := json.Marshal(object{"tables": tables, "schema_version": "1.0", "tenant_id": tenant, "app_id": app, "workflow_id": flow, "workflow_run_id": run})
	if err != nil {
		t.Fatal(err)
	}
	member("manifest.json", meta)
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	key := "/archives/" + tenant + "/app_id=" + app + "/year=2025/month=02/workflow_run_id=" + run + "/archive.v1.0.zip"
	d.env = append(d.env, "ARCHIVE_STORAGE_ENABLED=true", "ARCHIVE_STORAGE_ARCHIVE_BUCKET=archives", "ARCHIVE_STORAGE_ENDPOINT="+archiveObjects(t, map[string][]byte{key: buf.Bytes()}), "ARCHIVE_STORAGE_ACCESS_KEY=archive", "ARCHIVE_STORAGE_SECRET_KEY=local-only", "ARCHIVE_STORAGE_ADDRESS_STYLE=path", "AWS_EC2_METADATA_DISABLED=true")
	check := func(want, logs int) {
		t.Helper()
		var n, m int
		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM workflow_runs WHERE id=$1 AND inputs='{"value":"雪"}'),(SELECT count(*) FROM workflow_archive_logs WHERE workflow_run_id=$1)`, run).Scan(&n, &m); err != nil || n != want || m != logs {
			t.Fatal(n, m, err)
		}
	}
	args := []string{"delete-archived-workflow-runs", "--run-id", run, "--tenant-ids", tenant}
	d.archiveCommand(append(args, "--dry-run")...)
	check(1, 1)
	out := d.archiveCommand(append(args, "--restore-sample-interval", "1")...)
	if !strings.Contains(out, "legacy workflow restore sample") || strings.Contains(out, "雪") {
		t.Fatal(out)
	}
	check(0, 1)
	args[0] = "restore-workflow-runs"
	d.archiveCommand(append(args, "--dry-run")...)
	check(0, 1)
	d.archiveCommand(args...)
	check(1, 0)
}
