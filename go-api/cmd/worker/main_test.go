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
