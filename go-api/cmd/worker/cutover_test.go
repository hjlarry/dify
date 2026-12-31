package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func TestCutoverDatabase(t *testing.T) {
	pool := pgtest.Open(t)
	audit := func(block bool, want sqlc.CutoverWorkRow) {
		t.Helper()
		var buf bytes.Buffer
		err := checkDatabase(t.Context(), pool.Config().ConnString(), slog.New(slog.NewJSONHandler(&buf, nil)))
		var log struct {
			Work sqlc.CutoverWorkRow `json:"work"`
		}
		if (err != nil) != block || json.Unmarshal(buf.Bytes(), &log) != nil || log.Work != want {
			t.Fatalf("expected blocked=%v %+v, got %v %s", block, want, err, buf.String())
		}
	}
	exec := func(s string) { t.Helper(); pgtest.Exec(t, pool, s) }
	audit(false, sqlc.CutoverWorkRow{})
	exec(`INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,task_id,type,triggered_from,version,status,created_by_role,created_by)
 SELECT gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),'workflow','app-run','v1',s,'account',gen_random_uuid()
 FROM unnest(ARRAY['scheduled','running','succeeded']) AS s;
 INSERT INTO workflow_pauses(id,workflow_run_id,workflow_id,state_object_key)
 SELECT gen_random_uuid(),id,workflow_id,'unused' FROM workflow_runs WHERE status='succeeded';
 INSERT INTO workflow_trigger_logs(tenant_id,app_id,workflow_id,workflow_run_id,trigger_metadata,trigger_type,trigger_data,inputs,status,queue_name,retry_count,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'{}','trigger-schedule','{}','{}','queued','workflow',0,'account',created_by::text FROM workflow_runs WHERE status='scheduled';
 INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at)
 SELECT gen_random_uuid(),tenant_id,id,id,'dify',app_id,'test','test','running','[]',now() FROM workflow_runs WHERE status='running';
 INSERT INTO datasets(tenant_id,name,created_by,provider) VALUES(gen_random_uuid(),'before',gen_random_uuid(),'vendor');
 INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,indexing_status)
 SELECT tenant_id,id,1,'upload_file','batch','test','web',created_by,'parsing' FROM datasets;`)
	pending := sqlc.CutoverWorkRow{LegacyScheduled: 1, LegacyRunning: 1, DetachedPauses: 1, UnownedTriggers: 1, ActiveCalls: 1, UnownedDocuments: 1}
	audit(true, pending)
	audit(true, pending)
	exec(`UPDATE agent_calls SET terminal_at=now(),status='succeeded';
 UPDATE workflow_runs SET status='succeeded' WHERE status='running';
 UPDATE workflow_pauses SET resumed_at=now();
 INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state,admitted_at)
 SELECT id,gen_random_uuid(),app_id,task_id,'x','ready',now() FROM workflow_runs WHERE status='scheduled';
 INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind)
 SELECT gen_random_uuid(),dataset_id,id,'ingest' FROM documents;`)
	audit(true, sqlc.CutoverWorkRow{LegacyScheduled: 1, GoReady: 1, InvalidJobs: 1, UnownedTriggers: 1, UnownedDocuments: 1, KnowledgeJobs: 1})
	exec(`UPDATE go_workflow_jobs j SET tenant_id=r.tenant_id FROM workflow_runs r WHERE r.id=j.run_id;
 UPDATE go_knowledge_jobs j SET tenant_id=d.tenant_id FROM documents d WHERE d.id=j.document_id;`)
	audit(false, sqlc.CutoverWorkRow{GoReady: 1, KnowledgeJobs: 1})
	exec(`UPDATE go_workflow_jobs SET state='running',effect_pending=true`)
	audit(true, sqlc.CutoverWorkRow{GoRunning: 1, UncertainEffects: 1, KnowledgeJobs: 1})
}

func TestCutoverConfigUsesOnlyRequiredConnection(t *testing.T) {
	for _, key := range []string{"DATABASE_URL", "REDIS_URL", "DB_TYPE", "DB_PORT", "DB_EXTRAS"} {
		t.Setenv(key, "")
	}
	t.Setenv("REDIS_HOST", "cache")
	t.Setenv("REDIS_DB", "not-a-database")
	t.Setenv("DB_HOST", "db_postgres")
	cfg, err := workerConfig("database")
	if err != nil || cfg.DatabaseURL == "" {
		t.Fatal("database inventory depends on Redis", err)
	}
	if _, err = workerConfig(""); err == nil {
		t.Fatal("worker startup accepted invalid Redis settings")
	}
	t.Setenv("DB_PORT", "invalid")
	if _, err = workerConfig("redis"); err != nil {
		t.Fatal("broker inventory depends on database configuration", err)
	}
	if _, err = workerConfig("database"); err == nil {
		t.Fatal("database inventory accepted invalid database port")
	}
}
