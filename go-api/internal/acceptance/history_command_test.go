package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestHistoryCommands(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	d.env = append(d.env, "REDIS_KEY_PREFIX=history", "SANDBOX_EXPIRED_RECORDS_CLEAN_BATCH_MAX_INTERVAL=1")
	tenant, app := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'test','advanced-chat',true,true)", app, tenant)
	pgtest.Exec(t, pg, `WITH runs AS (
 INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT $1,$2,gen_random_uuid(),'chatflow','app-run','1','succeeded','account',gen_random_uuid(),'2024-01-01'::timestamp+i*interval '1 day'
 FROM generate_series(0,4) i RETURNING id,app_id,created_at
 )
 INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,workflow_run_id)
 SELECT app_id,gen_random_uuid(),'{}','question','{}',0,'ok',0,'USD','api',created_at,id FROM runs`, tenant, app)
	pgtest.Exec(t, pg, `INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'api','account',created_by FROM workflow_runs`)
	count := func(runs, messages int) {
		t.Helper()
		var r, m, l int
		if err := pg.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM workflow_runs),(SELECT count(*) FROM messages),(SELECT count(*) FROM workflow_app_logs)").Scan(&r, &m, &l); err != nil || r != runs || l != runs || m != messages {
			t.Fatal(r, m, l, err)
		}
	}
	invoke := func(command string, dry bool, eligible int, busy bool) {
		t.Helper()
		args := []string{command, "--batch-size", "2", "--start-from", "2024-01-02", "--end-before", "2024-01-05T00:00:00"}
		if dry {
			args = append(args, "--dry-run")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(d.dir, "worker"), args...)
		cmd.Dir, cmd.Env = d.dir, d.env
		out, err := cmd.CombinedOutput()
		if busy {
			if err == nil || !bytes.Contains(out, []byte("another cleanup is running")) {
				t.Fatalf("contended %s: %v %s", command, err, out)
			}
			return
		}
		var receipt struct {
			Command           string
			Complete          bool
			Dry               bool `json:"dry_run"`
			Eligible, Deleted int
			Counts            struct {
				Logs int `json:"app_logs"`
			} `json:"workflow_counts"`
		}
		want := eligible
		if dry {
			want = 0
		}
		if err != nil || json.Unmarshal(out, &receipt) != nil || !receipt.Complete || receipt.Command != command || receipt.Dry != dry || receipt.Eligible != eligible || receipt.Deleted != want || command == "clean-workflow-runs" && receipt.Counts.Logs != eligible {
			t.Fatalf("cleanup %s: %v %s", command, err, out)
		}
	}
	for _, tc := range []struct {
		command, key string
		runs         int
	}{
		{"clean-workflow-runs", "clean_workflow_runs_task", 5},
		{"clean-expired-messages", "clean_messages", 2},
	} {
		key := "history:retention:" + tc.key
		if err := d.cache.Set(key, "scheduled"); err != nil {
			t.Fatal(err)
		}
		invoke(tc.command, false, 0, true)
		invoke(tc.command, true, 3, false)
		count(tc.runs, 5)
		if token, _ := d.cache.Get(key); token != "scheduled" {
			t.Fatal("operator cleared foreign lease")
		}
		d.cache.Del(key)
		invoke(tc.command, false, 3, false)
		invoke(tc.command, false, 0, false)
	}
	count(2, 2)
}
