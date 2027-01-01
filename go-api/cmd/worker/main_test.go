package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestWorkerRestart(t *testing.T) {
	t.Setenv("CELERY_WORKER_CONCURRENCY", "2")
	t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "database")
	t.Setenv("STORAGE_TYPE", "local")
	c := consoletest.New(t, config.Config{PluginDaemonURL: "http://127.0.0.1:5002", PluginDaemonTimeout: time.Second})
	svc := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	defer svc.Close()
	c.Start()
	c.Login()
	cfg := c.Auth.Config
	cfg.DatabaseURL = c.Storage.PG.Config().ConnString()
	cfg.RedisURL = "redis://" + c.Storage.Redis.Options().Addr
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ds := c.JSON("POST", "datasets", map[string]any{"name": "worker", "indexing_technique": "economy"}, 201)["id"].(string)
	key := c.JSON("POST", "datasets/api-keys", map[string]any{}, 200)["token"].(string)
	t.Setenv("STORAGE_LOCAL_PATH", cfg.StoragePath)
	for _, word := range []string{"first", "second"} {
		req, e := http.NewRequestWithContext(t.Context(), "POST", c.URL+"/v1/datasets/"+ds+"/document/create-by-text", strings.NewReader(fmt.Sprintf(`{"name":%q,"text":%q}`, word, word)))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		response, e := c.Client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		_ = response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatal(response.Status)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		done := make(chan error, 1)
		go func() { done <- run(ctx, cfg, logger) }()
		for {
			var n int
			e = c.Storage.PG.QueryRow(ctx, `SELECT count(*) FROM documents WHERE dataset_id=$1 AND name=$2 AND indexing_status='completed'`, ds, word).Scan(&n)
			if e != nil {
				cancel()
				<-done
				t.Fatal(e)
			}
			if n == 1 {
				break
			}
			select {
			case err := <-done:
				cancel()
				t.Fatal("worker stopped", err)
			case <-time.After(25 * time.Millisecond):
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		hits := c.JSON("POST", "datasets/"+ds+"/hit-testing", map[string]any{"query": word}, 200)
		rows := hits["records"].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["segment"].(map[string]any)["content"] != word {
			t.Fatal(hits)
		}
	}
}

// spec: workspace-engine-selection/switching-does-not-restart-work
func TestDualWorkerLeavesSchedulesToBeat(t *testing.T) {
	t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "database")
	t.Setenv("STORAGE_TYPE", "local")
	t.Setenv("ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "true")
	c, workflows := workflowtest.Host(t, "http://127.0.0.1:1", "local-test")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := c.Storage.PG
	cfg := c.Auth.Config
	pgtest.Exec(t, db, "CREATE TABLE human_input_contact_identities(id uuid PRIMARY KEY)")
	cfg.EngineRouteKey = "local-gateway"
	cfg.DatabaseURL = db.Config().ConnString()
	cfg.RedisURL = "redis://" + c.Storage.Redis.Options().Addr
	cfg.SchedulePoller, cfg.SchedulePollInterval = true, 10*time.Millisecond
	cfg.RedisPrefix = "dual"
	t.Setenv("STORAGE_LOCAL_PATH", cfg.StoragePath)
	app := workflowtest.Request(t, c, `{"nodes":[{"id":"tick","data":{"type":"trigger-schedule","mode":"cron","cron_expression":"*/5 * * * *"}},{"id":"end","data":{"type":"end","outputs":[]}}],"edges":[{"source":"tick","target":"end"}]}`).Target.App
	pgtest.Exec(t, db, `INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at) VALUES ($1,$2,'tick','trigger-schedule','tick','enabled',now())`, c.Tenant, app)
	pgtest.Exec(t, db, `INSERT INTO workflow_schedule_plans(tenant_id,app_id,node_id,cron_expression,timezone,next_run_at) VALUES ($1,$2,'tick','*/5 * * * *','UTC',now()-interval '1 hour')`, c.Tenant, app)
	pgtest.Exec(t, db, "INSERT INTO api_tokens(type,token) VALUES('app','sample')")
	key := "dual:api_token_active:app:sample"
	if err := c.Storage.Redis.Set(ctx, key, "2026-12-30T23:55:09", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	job, err := workflows.Submit(ctx, workflowtest.Request(t, c, `{"nodes":[{"id":"start","data":{"type":"start","variables":[]}},{"id":"end","data":{"type":"end","outputs":[]}}],"edges":[{"source":"start","target":"end"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.Default()) }()
	for {
		var status string
		if err := db.QueryRow(ctx, "SELECT status FROM workflow_runs WHERE id=$1", job.Owner.Run).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == "succeeded" {
			break
		}
		select {
		case err := <-done:
			t.Fatal("worker stopped before job completed", status, err)
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var untouched bool
	if err := db.QueryRow(t.Context(), `SELECT next_run_at<now() AND NOT EXISTS(SELECT FROM workflow_trigger_logs)
FROM workflow_schedule_plans WHERE app_id=$1`, app).Scan(&untouched); err != nil || !untouched {
		t.Fatal("Go picked up a shared schedule", err)
	}
	if n, err := c.Storage.Redis.Exists(t.Context(), key).Result(); err != nil || n != 1 {
		t.Fatal("shared activity handoff ran", n, err)
	}
}
