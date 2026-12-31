package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestScheduledRetention(t *testing.T) {
	ctx := t.Context()
	c := consoletest.New(t, config.Config{})
	knowledgeService := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	defer knowledgeService.Close()
	pool := c.Storage.PG
	cutoff := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, pool, sql, args...) }
	exec(`INSERT INTO oauth_access_tokens(id,subject_email,client_id,device_label,prefix,expires_at,revoked_at)
 SELECT gen_random_uuid(),'viewer@test.dev','cli','old','old',$1::timestamptz-interval '2 days',NULL FROM generate_series(1,1003)`, cutoff)
	exec(`INSERT INTO oauth_access_tokens(id,subject_email,client_id,device_label,prefix,expires_at,revoked_at)
 VALUES(gen_random_uuid(),'a@test.dev','cli','revoked','old',$1::timestamptz+interval '1 day',$1::timestamptz-interval '1 second'),
 (gen_random_uuid(),'a@test.dev','cli','fresh revoke','keep',$1::timestamptz-interval '2 days',$1::timestamptz),
 (gen_random_uuid(),'a@test.dev','cli','live','keep',$1::timestamptz+interval '1 day',NULL),
 (gen_random_uuid(),'a@test.dev','cli','boundary','keep',$1::timestamptz,NULL)`, cutoff)
	exec(`INSERT INTO embeddings(id,hash,embedding,created_at) SELECT gen_random_uuid(),md5(i::text),'opaque'::bytea,
 $1::timestamp+i*interval '1 second' FROM generate_series(-220,1) i`, cutoff)
	var b backend.Backend
	b.Knowledge, b.Console.Auth = knowledgeService, c.Auth
	for range 2 {
		if err := b.Console.Auth.Accounts.PruneOAuthSessions(ctx, cutoff); err != nil {
			t.Fatal(err)
		}
		if err := b.Knowledge.Store.PruneLegacyEmbeddings(ctx, cutoff); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	err := pool.QueryRow(ctx, `SELECT (SELECT count(*)=3 AND bool_and(prefix='keep') FROM oauth_access_tokens)
 AND (SELECT count(*)=2 AND min(created_at)=$1::timestamp FROM embeddings)`, cutoff).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestActivityHandoff(t *testing.T) {
	t.Setenv("ENABLE_TRIGGER_PROVIDER_REFRESH_TASK", "false")
	t.Setenv("ENABLE_CONVERSATION_CLEANUP_TASK", "false")
	t.Setenv("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "false")
	t.Setenv("ENABLE_CLEAN_EMBEDDING_CACHE_TASK", "false")
	t.Setenv("ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "true")
	t.Setenv("API_TOKEN_LAST_USED_UPDATE_INTERVAL", "30")
	c := consoletest.New(t, config.Config{})
	cfg := c.Auth.Config
	cfg.RedisPrefix = "handoff"
	b := &backend.Backend{Storage: c.Storage}
	pgtest.Exec(t, b.Storage.PG, "INSERT INTO api_tokens(type,token) VALUES('app','sample')")
	key := "handoff:api_token_active:app:sample"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := b.Storage.Redis.Set(ctx, key, "2026-12-30T23:55:09", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runMaintenance(ctx, b, cfg, 1, slog.Default()) }()
	for {
		n, err := b.Storage.Redis.Exists(ctx, key).Result()
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatal("maintenance stopped before handoff", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var ok bool
	if err := b.Storage.PG.QueryRow(t.Context(), "SELECT last_used_at='2026-12-30T23:55:09' FROM api_tokens WHERE token='sample'").Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

type monitorMail struct {
	to   []string
	body string
}

func (m *monitorMail) Send(_ context.Context, id, to, subject, body string) error {
	if id == "" || !strings.Contains(subject, "Dataset Queue") {
		return errors.New("missing alert")
	}
	m.to = append(m.to, to)
	m.body = body
	if to == "first@example.org" {
		return errors.New("temporary mail failure")
	}
	return nil
}

func TestDatasetQueueAlert(t *testing.T) {
	c := consoletest.New(t, config.Config{})
	knowledgeService := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	defer knowledgeService.Close()
	b := &backend.Backend{Knowledge: knowledgeService, Console: c.Web}
	sender := &monitorMail{}
	b.Console.Auth.Mail = sender
	pool := c.Storage.PG
	ctx := t.Context()
	pgtest.Exec(t, pool, `INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind,available_at,completed_at,lease)
    SELECT gen_random_uuid(),gen_random_uuid(),'ingest',
        CASE WHEN n IN(4,5) THEN now()+interval '1 hour' ELSE now()-interval '1 minute' END,
        CASE WHEN n=3 THEN now() END,CASE WHEN n IN(2,5) THEN gen_random_uuid() END FROM generate_series(1,5) n`)
	m := config.QueueMonitor{Threshold: 3, Recipients: "first@example.org, second@example.org"}
	if err := checkDatasetQueue(ctx, b, m, slog.Default()); err != nil || len(sender.to) > 0 {
		t.Fatal("counted delayed or finished jobs", err)
	}
	m.Threshold = 2
	if err := checkDatasetQueue(ctx, b, m, slog.Default()); err == nil || len(sender.to) != 2 || sender.to[1] != "second@example.org" {
		t.Fatal("did not isolate mail failure", err)
	}
	if !strings.Contains(sender.body, "has 2 pending tasks (Threshold: 2)") || !strings.Contains(sender.body, "Alert triggered at:") || strings.Contains(sender.body, "{alert_time}") {
		t.Fatal("alert body")
	}
	b.Console.Auth.Mail = nil
	if err := checkDatasetQueue(ctx, b, m, slog.Default()); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledMessages(t *testing.T) {
	c := consoletest.New(t, config.Config{Edition: "COMMUNITY"})
	b := &backend.Backend{Storage: c.Storage, Console: c.Web}
	now := time.Date(2026, 11, 3, 13, 0, 0, 0, time.FixedZone("test", 8*3600))
	pool := c.Storage.PG
	pgtest.Exec(t, pool, `WITH app AS (
 INSERT INTO apps(tenant_id,name,mode,enable_site,enable_api) VALUES(gen_random_uuid(),'test','chat',true,true) RETURNING id
 )
 INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at)
 SELECT app.id,gen_random_uuid(),'{}','test','{}',0,'body',0,'USD','api',$1::timestamp-interval '30 days'+i*interval '1 microsecond'
 FROM app CROSS JOIN generate_series(-11,1) i`, now.UTC())
	ctx := t.Context()
	cfg := config.HistoryCleanup{Messages: true, Days: 30, GraceDays: 21, Batch: 3, MaxInterval: time.Millisecond}
	c.Auth.Config.Edition = "CLOUD"
	if err := cleanHistory(ctx, b, cfg, now, slog.Default(), commercial.MessageHistory); err == nil {
		t.Fatal("expected unavailable billing")
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM messages").Scan(&n); err != nil || n != 13 {
		t.Fatal(err, n)
	}
	c.Auth.Config.Edition = "COMMUNITY"
	if err := cleanHistory(ctx, b, cfg, now, slog.Default(), commercial.MessageHistory); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM messages").Scan(&n); err != nil || n != 2 {
		t.Fatal(err, n)
	}
}

func TestScheduledRuns(t *testing.T) {
	c := consoletest.New(t, config.Config{Edition: "ENTERPRISE"})
	b := &backend.Backend{Storage: c.Storage, Console: c.Web}
	now := time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC)
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),'workflow','app-run','draft',s,'account',gen_random_uuid(),$1::timestamp-i*interval '1 day'
 FROM generate_series(29,31) i,unnest(array['succeeded','running']) s`, now)
	cfg := config.HistoryCleanup{Runs: true, Days: 30, GraceDays: 21, Batch: 1, MaxInterval: time.Millisecond}
	if err := cleanHistory(t.Context(), b, cfg, now, slog.Default(), commercial.WorkflowHistory); err != nil {
		t.Fatal(err)
	}
	var n, r int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*),count(*) FILTER (WHERE status='running') FROM workflow_runs").Scan(&n, &r); err != nil || n != 5 || r != 3 {
		t.Fatal(err, n, r)
	}
}

func TestScheduledPrecise(t *testing.T) {
	c := consoletest.New(t, config.Config{})
	b := &backend.Backend{Storage: c.Storage, Console: c.Web}
	now := time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC)
	const target = "11111111-1111-4111-8111-111111111111"
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT gen_random_uuid(),gen_random_uuid(),w,'workflow','app-run','1','succeeded','account',gen_random_uuid(),$1::timestamp-i*interval '1 day'
 FROM generate_series(29,31) i,unnest(array[$2::uuid,gen_random_uuid()]) w`, now, target)
	cfg := config.RunLogCleanup{Enabled: true, Days: 30, Batch: 1, Workflows: []string{target}}
	if err := cleanRunLogs(t.Context(), b, cfg, now, slog.Default()); err != nil {
		t.Fatal(err)
	}
	var n, r int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*),count(*) FILTER (WHERE workflow_id=$1) FROM workflow_runs", target).Scan(&n, &r); err != nil || n != 5 || r != 2 {
		t.Fatal(err, n, r)
	}
}
